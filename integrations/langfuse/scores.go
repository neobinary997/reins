package langfuse

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/integrations/internal/otlp"
	"github.com/neobinary997/reins/integrations/otel"
	"github.com/neobinary997/reins/trace"
)

// ReportOptions binds a report to an optional original run and case plan.
// Supply the original end time in Timestamp when only the report is available.
// Keep it unchanged for updates. Omit Case to export only check scores.
type ReportOptions struct {
	Version   string
	Timestamp time.Time
	Run       *trace.Run
	Case      *eval.CaseSpec
}

// ScoreResult describes one request. Accepted scores are queued asynchronously.
type ScoreResult struct {
	ID, Name string
	State    otel.State
	Err      error
}

type score struct {
	ID        string    `json:"id"`
	TraceID   string    `json:"traceId"`
	Name      string    `json:"name"`
	DataType  string    `json:"dataType"`
	Value     any       `json:"value"`
	Timestamp time.Time `json:"timestamp"`
}

func (c *Client) alias(kind, value string) string {
	if a := c.cfg.Aliases[value]; a != "" {
		return a
	}
	return hex.EncodeToString(otlp.Digest(12, kind, value))
}

// checkNames tracks the original check behind each exported name across a batch.
func (c *Client) scores(report eval.Report, opts ReportOptions, checkNames map[string]string) ([]score, error) {
	if strings.TrimSpace(opts.Version) == "" {
		return nil, otel.ErrInput
	}
	if r := opts.Run; r != nil {
		if err := (eval.Input{Trace: *r}).Validate(); err != nil {
			return nil, otel.ErrInput
		}
		// JSON drops the monotonic clock. A wall-clock duration can differ
		// from the duration captured by the evaluator before archival.
		summary := r.Summary()
		summary.Duration = report.Summary.Duration
		if summary != report.Summary || r.ID != report.RunID || !opts.Timestamp.IsZero() && !opts.Timestamp.Equal(r.EndedAt) {
			return nil, otel.ErrInput
		}
		opts.Timestamp = r.EndedAt
	}
	if opts.Timestamp.IsZero() || opts.Timestamp.Year() < 1970 || opts.Timestamp.Year() > 9999 {
		return nil, otel.ErrInput
	}
	// Use the SDK's validation and required-check semantics even for partial reports.
	spec := eval.CaseSpec{ID: report.CaseID, Required: []string{"unused"}}
	if opts.Case != nil {
		spec = *opts.Case
	}
	experiment := eval.Experiment{ID: "report", Variant: "report", SuiteRevision: opts.Version, Cases: []eval.CaseSpec{spec}, Reports: []eval.Report{report}}
	outcomes, err := experiment.Outcomes()
	if err != nil {
		return nil, otel.ErrInput
	}
	id := hex.EncodeToString(otlp.TraceID(report.RunID))
	var scores []score
	add := func(level, key, name, typ string, value any) {
		sid := hex.EncodeToString(otlp.Digest(16, "score", id, level, key, opts.Version))
		scores = append(scores, score{sid, id, name, typ, value, opts.Timestamp.UTC().Truncate(time.Millisecond)})
	}
	check := func(key, value string) bool {
		name := "reins.check." + c.alias("check", key)
		if previous, ok := checkNames[name]; ok && previous != key {
			return false
		}
		checkNames[name] = key
		add("check", key, name, "CATEGORICAL", value)
		return true
	}
	for _, r := range report.Results {
		if !check(r.Name, string(r.Status)) {
			return nil, otel.ErrInput
		}
	}
	for _, e := range report.Errors {
		if !check(e.Name, "check_error") {
			return nil, otel.ErrInput
		}
	}
	if outcome := outcomes[report.CaseID]; opts.Case != nil && outcome != eval.CaseUnknown {
		value := 0
		if outcome == eval.CasePassed {
			value = 1
		}
		add("task", "", "reins.task", "BOOLEAN", value)
	}
	return scores, nil
}

// ExportReport queues existing verdicts, never traces or evaluations. The same
// version, timestamp and check identity update the score. Omitted scores remain.
func (c *Client) ExportReport(ctx context.Context, report eval.Report, opts ReportOptions) ([]ScoreResult, error) {
	scores, err := c.scores(report, opts, map[string]string{})
	if err != nil {
		return nil, err
	}
	return c.sendScores(ctx, scores)
}

func (c *Client) sendScores(ctx context.Context, scores []score) ([]ScoreResult, error) {
	results := make([]ScoreResult, len(scores))
	var failures []error
	for i, s := range scores {
		result := ScoreResult{ID: s.ID, Name: s.Name}
		if err := ctx.Err(); err != nil {
			result.Err = err
		} else {
			result.State, result.Err = c.sendScore(ctx, s)
		}
		results[i] = result
		if result.Err != nil {
			failures = append(failures, result.Err)
		}
	}
	return results, errors.Join(failures...)
}

func (c *Client) sendScore(ctx context.Context, s score) (otel.State, error) {
	// v4's 207 errors carry messages but no item index. Use a singleton array
	// so even a partial response is attributable without parsing server prose.
	body, err := json.Marshal([]score{s})
	if err != nil {
		return otel.NotAttempted, otel.ErrInput
	}
	response, state, err := otlp.Post(ctx, c.cfg.Client, c.cfg.BaseURL+"/api/public/scores", "application/json", c.headers(), body, 202, 207)
	if err != nil {
		return state, err
	}
	var ack struct {
		Message            string
		Accepted, Rejected *int
	}
	if response.Media != "application/json" || json.Unmarshal(response.Body, &ack) != nil {
		return otel.Unknown, otel.ErrResponse
	}
	if response.Code == 202 && ack.Message == "Accepted" {
		return otel.Accepted, nil
	}
	if response.Code == 207 && ack.Accepted != nil && ack.Rejected != nil {
		if *ack.Accepted == 0 && *ack.Rejected == 1 {
			return otel.Rejected, otel.ErrPartial
		}
		if *ack.Accepted == 1 && *ack.Rejected == 0 {
			return otel.Warning, nil
		}
	}
	return otel.Unknown, otel.ErrResponse
}
