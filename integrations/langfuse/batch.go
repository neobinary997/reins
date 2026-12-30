package langfuse

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/integrations/internal/otlp"
	"github.com/neobinary997/reins/integrations/otel"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
)

// BatchResult counts planned positions, accepted traces, missing traces and
// failed samples. A failed score can coexist with an accepted trace.
type BatchResult struct {
	Planned, Sent, Missing, Failed int
	Samples                        []SampleResult
}

// SampleResult retains local IDs for reconciliation. Missing means no trace
// was available. A nil Scores slice can also mean no report was recorded.
type SampleResult struct {
	Round                                           int
	CaseID, RunID                                   string
	ExperimentID, ExperimentName, DatasetID, ItemID string
	Trace                                           otel.Result
	Missing, MissingReport                          bool
	Scores                                          []ScoreResult
	Err                                             error
}

type position struct {
	round  int
	caseID string
}
type upload struct {
	sample  SampleResult
	request *collector.ExportTraceServiceRequest
	scores  []score
}

func stable(fields ...string) string { return hex.EncodeToString(otlp.Digest(16, fields...)) }

// ExportBatch validates the entire plan before any network access. It exports
// independent experiment traces first, then their scores using SuiteRevision.
func (c *Client) ExportBatch(ctx context.Context, r batch.Result) (BatchResult, error) {
	jobs, err := c.plan(r)
	if err != nil {
		return BatchResult{}, err
	}
	out := BatchResult{Planned: len(jobs)}
	var failures []error
	for _, job := range jobs {
		s := job.sample
		switch {
		case s.Missing:
			out.Missing++
		case ctx.Err() != nil:
			s.Err = ctx.Err()
		default:
			s.Trace, s.Err = c.sender.Send(ctx, job.request, s.Trace, c.headers(), jobAccepted)
			if s.Err == nil {
				out.Sent++
				s.Scores, s.Err = c.sendScores(ctx, job.scores)
			}
		}
		if s.Err != nil {
			out.Failed++
			failures = append(failures, s.Err)
		}
		out.Samples = append(out.Samples, s)
	}
	return out, errors.Join(failures...)
}

// Archive is the frozen source of truth even for positions without reports.
// The public samples supply trace data and can arrive in any order.
func (c *Client) plan(r batch.Result) ([]upload, error) {
	a, err := r.Archive()
	if err != nil || a.ID != r.ID || a.SuiteRevision != r.SuiteRevision || a.Variant != r.Variant || a.Repeats != r.Repeats || !reflect.DeepEqual(a.Cases, r.Cases) || len(a.Samples) != len(r.Samples) {
		return nil, otel.ErrInput
	}
	samples := map[position]batch.SampleResult{}
	for _, s := range r.Samples {
		key := position{s.Round, s.CaseID}
		if _, ok := samples[key]; ok {
			return nil, otel.ErrInput
		}
		samples[key] = s
	}
	dataset := stable("dataset", c.cfg.ProjectID, a.SuiteRevision)
	prefix := c.alias("variant", a.Variant) + "-" + stable("batch", a.ID)[:8]
	seen := map[string]bool{}
	checkNames := map[string]string{}
	var jobs []upload
	for round := 1; round <= a.Repeats; round++ {
		experiment, err := r.Experiment(round)
		if err != nil {
			return nil, otel.ErrInput
		}
		outcomes, err := experiment.Outcomes()
		if err != nil {
			return nil, otel.ErrInput
		}
		specs := map[string]eval.CaseSpec{}
		for _, spec := range experiment.Cases {
			specs[spec.ID] = spec
		}
		for _, item := range a.Samples[(round-1)*len(a.Cases) : round*len(a.Cases)] {
			s, ok := samples[position{round, item.CaseID}]
			if !ok || item.Round != round || s.RunID != item.RunID || s.Status != item.Status || s.StopReason != item.StopReason || s.Outcome != outcomes[item.CaseID] || !sameReport(s.Report, item.Report) {
				return nil, otel.ErrInput
			}
			result := SampleResult{Round: round, CaseID: s.CaseID, RunID: s.RunID, ExperimentID: stable("experiment", experiment.ID), ExperimentName: fmt.Sprintf("%s-r%d", prefix, round), DatasetID: dataset, ItemID: stable("item", dataset, s.CaseID), MissingReport: item.Report == nil}
			if s.RunID != "" {
				id := hex.EncodeToString(otlp.TraceID(s.RunID))
				if seen[id] {
					return nil, otel.ErrInput
				}
				seen[id] = true
				result.Trace.TraceID = id
			}
			job, err := c.prepareSample(result, s, specs[item.CaseID], a.SuiteRevision, checkNames)
			if err != nil {
				return nil, err
			}
			jobs = append(jobs, job)
		}
	}
	return jobs, nil
}

func sameReport(a, b *eval.Report) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.RunID == b.RunID && a.CaseID == b.CaseID && a.Summary == b.Summary && slices.Equal(a.Results, b.Results) && slices.EqualFunc(a.Errors, b.Errors, func(x, y eval.CheckError) bool { return x.Name == y.Name })
}

func (c *Client) prepareSample(result SampleResult, s batch.SampleResult, spec eval.CaseSpec, revision string, checkNames map[string]string) (upload, error) {
	if s.Input == nil {
		result.Missing = true
		return upload{sample: result}, nil
	}
	r := s.Input.Trace
	if s.Input.Case.ID != s.CaseID || r.ID != s.RunID || s.StopReason != r.StopReason {
		return upload{}, otel.ErrInput
	}
	req, receipt, err := c.prepare(r)
	if err != nil {
		return upload{}, err
	}
	result.Trace = receipt
	spans := req.ResourceSpans[0].ScopeSpans[0].Spans
	for _, span := range spans {
		span.Attributes = append(span.Attributes,
			otlp.String("langfuse.experiment.id", result.ExperimentID),
			otlp.String("langfuse.experiment.name", result.ExperimentName),
			otlp.String("langfuse.experiment.dataset.id", result.DatasetID),
			otlp.String("langfuse.experiment.item.id", result.ItemID),
			otlp.String("langfuse.experiment.item.root_observation_id", receipt.RootID))
	}
	root := spans[0]
	root.Attributes = append(root.Attributes,
		otlp.String("langfuse.observation.input", "case-"+result.ItemID),
		otlp.String("langfuse.observation.output", fmt.Sprintf("redacted: stop=%s task=%s", r.StopReason, s.Outcome)))
	job := upload{sample: result, request: req}
	if s.Report != nil {
		job.scores, err = c.scores(*s.Report, ReportOptions{Run: &r, Case: &spec, Version: revision}, checkNames)
	}
	return job, err
}
