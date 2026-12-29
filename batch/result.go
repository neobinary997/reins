package batch

import (
	"fmt"
	"slices"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

// Result contains all planned samples in round order, then suite order,
// including samples that never started. Cases lists the suite only once.
// JSON includes identifiers, states and error stages only, omitting the raw
// inputs and reports. Save those separately if offline reevaluation is needed.
type Result struct {
	ID            string
	Variant       string
	SuiteRevision string
	Repeats       int
	Cases         []eval.CaseSpec
	Samples       []SampleResult
	archive       *Archive
}

// SampleResult separates execution status from the required checks' outcome.
// Live runs retain Input once started. Restored results omit Input and raw
// errors. Report may be partial on cancellation.
type SampleResult struct {
	Round       int
	CaseID      string
	Status      Status
	Outcome     eval.Outcome
	RunID       string
	StopReason  trace.StopReason
	Input       *eval.Input  `json:"-"`
	Report      *eval.Report `json:"-"`
	Errors      []StageError
	invalidData bool
}

// Status describes the sample lifecycle. A completed sample can fail its task.
type Status string

const (
	NotStarted Status = "not_started"
	Completed  Status = "completed"
	Errored    Status = "error"
	TimedOut   Status = "timeout"
	Canceled   Status = "canceled"
)

// Stage identifies the operation that reported a sample error.
type Stage string

const (
	StagePrepare  Stage = "prepare"
	StageRun      Stage = "run"
	StageCollect  Stage = "collect"
	StageEvaluate Stage = "evaluate"
	StageClose    Stage = "close"
)

// StageError retains a callback or context error for errors.Is and errors.As.
// Individual evaluator errors remain in the evaluation report.
type StageError struct {
	Stage Stage
	Err   error `json:"-"`
}

// Experiment returns a detached snapshot for a one-based round, including the
// full plan and only the reports obtained in that round. Invalid batches and
// out-of-range rounds return an error wrapping eval.ErrInvalidInput.
func (r Result) Experiment(round int) (eval.Experiment, error) {
	if r.archive == nil || round < 1 || round > r.archive.Repeats {
		return eval.Experiment{}, fmt.Errorf("%w: no valid experiment for round %d", eval.ErrInvalidInput, round)
	}
	e := r.archive.experiment(round)
	e.Cases = cloneCases(e.Cases)
	for i := range e.Reports {
		e.Reports[i] = cloneReport(e.Reports[i])
	}
	return e, nil
}

func (r *Result) finish() error {
	// Keep a private snapshot, independent of the caller's mutable samples.
	a := Archive{
		ID: r.ID, Variant: r.Variant, SuiteRevision: r.SuiteRevision, Repeats: r.Repeats,
		Cases: cloneCases(r.Cases), Samples: make([]ArchivedSample, len(r.Samples)),
	}
	valid := true
	for i, s := range r.Samples {
		if s.invalidData {
			valid = false
		}
		item := ArchivedSample{
			Round: s.Round, CaseID: s.CaseID, Status: s.Status,
			RunID: s.RunID, StopReason: s.StopReason, Report: copyReport(s.Report),
		}
		for _, failure := range s.Errors {
			item.Stages = append(item.Stages, failure.Stage)
		}
		a.Samples[i] = item
	}
	for round := 1; round <= a.Repeats; round++ {
		e := a.experiment(round)
		if len(e.Reports) == 0 {
			continue // All outcomes are already unknown.
		}
		outcomes, err := e.Outcomes()
		if err != nil {
			return err
		}
		for i, item := range a.round(round) {
			r.Samples[(round-1)*len(a.Cases)+i].Outcome = outcomes[item.CaseID]
		}
	}
	// A later conflict blocks export but does not erase earlier verdicts.
	if valid {
		r.archive = &a
	}
	return nil
}

func cloneCases(cases []eval.CaseSpec) []eval.CaseSpec {
	cases = slices.Clone(cases)
	for i, c := range cases {
		cases[i].Required = slices.Clone(c.Required)
	}
	return cases
}

func cloneReport(r eval.Report) eval.Report {
	r.Results = slices.Clone(r.Results)
	r.Errors = slices.Clone(r.Errors)
	return r
}
