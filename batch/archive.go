package batch

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

// Archive stores the full sample plan and reports for offline comparison.
// Reports can contain sensitive verdict reasons. Inputs and raw errors are omitted.
type Archive struct {
	ID            string
	Variant       string
	SuiteRevision string
	Repeats       int
	Cases         []eval.CaseSpec
	Samples       []ArchivedSample
}

// ArchivedSample identifies one planned position, even when no report exists.
// RunID is retained independently of the report to detect reuse across batches.
type ArchivedSample struct {
	Round      int
	CaseID     string
	Status     Status
	RunID      string
	StopReason trace.StopReason
	Stages     []Stage
	Report     *eval.Report
}

// UnmarshalJSON distinguishes a known zero token count from a missing or null
// count. Ordinary decoding into int64 would conflate all three cases.
func (s *ArchivedSample) UnmarshalJSON(data []byte) error {
	type sample ArchivedSample
	var item sample
	if err := json.Unmarshal(data, &item); err != nil {
		return err
	}
	if item.Report != nil {
		u := item.Report.Summary.Usage
		if u.InputComplete && u.InputTokens == 0 || u.OutputComplete && u.OutputTokens == 0 {
			var fields struct {
				Report struct {
					Summary struct {
						Usage struct{ InputTokens, OutputTokens *int64 }
					}
				}
			}
			if err := json.Unmarshal(data, &fields); err != nil {
				return err
			}
			counts := fields.Report.Summary.Usage
			if u.InputComplete && counts.InputTokens == nil || u.OutputComplete && counts.OutputTokens == nil {
				return fmt.Errorf("%w: missing complete token count", eval.ErrInvalidInput)
			}
		}
	}
	*s = ArchivedSample(item)
	return nil
}

// Archive returns a detached copy of the original batch for explicit storage.
// Serializing Result directly still produces only a diagnostic index.
func (r Result) Archive() (Archive, error) {
	if r.archive == nil {
		return Archive{}, fmt.Errorf("%w: no valid batch to archive", eval.ErrInvalidInput)
	}
	a := *r.archive
	a.Cases = cloneCases(a.Cases)
	a.Samples = slices.Clone(a.Samples)
	for i, s := range a.Samples {
		a.Samples[i].Stages = slices.Clone(s.Stages)
		a.Samples[i].Report = archivedReport(s.Report)
	}
	return a, nil
}

// Restore validates the complete archive and reconstructs a result in plan
// order. It never runs checks, resolves references or loads original traces.
func (a Archive) Restore() (Result, error) {
	plan := eval.Experiment{ID: a.ID, Variant: a.Variant, SuiteRevision: a.SuiteRevision, Cases: a.Cases}
	if _, err := plan.Outcomes(); err != nil {
		return Result{}, err
	}
	n := len(a.Cases)
	if a.Repeats < 1 || len(a.Samples)%n != 0 || len(a.Samples)/n != a.Repeats {
		return Result{}, fmt.Errorf("%w: incomplete batch plan", eval.ErrInvalidInput)
	}
	positions := make(map[string]int, n)
	for i, c := range a.Cases {
		positions[c.ID] = i
	}
	r := Result{
		ID: a.ID, Variant: a.Variant, SuiteRevision: a.SuiteRevision, Repeats: a.Repeats,
		Cases: cloneCases(a.Cases), Samples: make([]SampleResult, len(a.Samples)),
	}
	runs := make(map[string]bool)
	for i, item := range a.Samples {
		j, ok := positions[item.CaseID]
		if !ok || item.Round < 1 || item.Round > a.Repeats {
			return Result{}, fmt.Errorf("%w: unplanned sample %d", eval.ErrInvalidInput, i)
		}
		slot := &r.Samples[(item.Round-1)*n+j]
		if slot.Round != 0 || !item.valid() || runs[item.RunID] {
			return Result{}, fmt.Errorf("%w: invalid or duplicate sample or run at %d", eval.ErrInvalidInput, i)
		}
		if item.RunID != "" {
			runs[item.RunID] = true
		}
		*slot = SampleResult{
			Round: item.Round, CaseID: item.CaseID, RunID: item.RunID,
			Status: item.Status, StopReason: item.StopReason, Outcome: eval.CaseUnknown,
			Report: archivedReport(item.Report),
		}
		for _, stage := range item.Stages {
			slot.Errors = append(slot.Errors, StageError{Stage: stage})
		}
	}
	if err := r.finish(); err != nil {
		return Result{}, err
	}
	return r, nil
}

func (s ArchivedSample) valid() bool {
	if s.RunID == "" {
		if s.StopReason != "" || s.Report != nil {
			return false
		}
	} else if strings.TrimSpace(s.RunID) == "" {
		return false
	}
	if s.Report != nil && (s.Report.CaseID != s.CaseID || s.Report.RunID != s.RunID) {
		return false
	}
	for _, stage := range s.Stages {
		switch stage {
		case StagePrepare:
			if s.RunID != "" {
				return false
			}
		case StageCollect, StageEvaluate:
			if s.RunID == "" {
				return false
			}
		case StageRun, StageClose:
		default:
			return false
		}
	}
	switch s.Status {
	case NotStarted:
		return s.RunID == "" && len(s.Stages) == 0
	case Completed:
		return s.Report != nil && len(s.Stages) == 0
	case Errored:
		// With only a cleanup failure the evaluation already completed.
		return len(s.Stages) > 0 && (s.Stages[0] != StageClose || s.Report != nil)
	case TimedOut, Canceled:
		return len(s.Stages) > 0
	default:
		return false
	}
}

// These helpers only read a canonical snapshot built by finish.
func (a *Archive) round(round int) []ArchivedSample {
	n := len(a.Cases)
	return a.Samples[(round-1)*n : round*n]
}

func (a *Archive) experiment(round int) eval.Experiment {
	e := eval.Experiment{
		ID: fmt.Sprintf("%s/%d", a.ID, round), Variant: a.Variant,
		SuiteRevision: a.SuiteRevision, Cases: a.Cases,
	}
	for _, item := range a.round(round) {
		if item.Report != nil {
			e.Reports = append(e.Reports, *item.Report)
		}
	}
	return e
}

func copyReport(r *eval.Report) *eval.Report {
	if r == nil {
		return nil
	}
	cloned := cloneReport(*r)
	return &cloned
}

func archivedReport(r *eval.Report) *eval.Report {
	report := copyReport(r)
	if report != nil {
		for i := range report.Errors {
			report.Errors[i].Err = nil
		}
	}
	return report
}
