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
	experiments   []eval.Experiment
}

// SampleResult separates execution status from the required checks' outcome.
// Input is available once a run has started. Report may be partial on cancellation.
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
	if round < 1 || round > len(r.experiments) {
		return eval.Experiment{}, fmt.Errorf("%w: no valid experiment for round %d", eval.ErrInvalidInput, round)
	}
	e := r.experiments[round-1]
	e.Cases = cloneCases(e.Cases)
	e.Reports = slices.Clone(e.Reports)
	for i := range e.Reports {
		e.Reports[i] = cloneReport(e.Reports[i])
	}
	return e, nil
}

func (r *Result) finish() error {
	// All rounds share one private, immutable plan. Reports belong to one round.
	plan := cloneCases(r.Cases)
	rounds := make([]eval.Experiment, r.Repeats)
	valid := true
	for i := range rounds {
		e := eval.Experiment{
			ID: fmt.Sprintf("%s/%d", r.ID, i+1), Variant: r.Variant,
			SuiteRevision: r.SuiteRevision, Cases: plan,
		}
		samples := r.Samples[i*len(plan) : (i+1)*len(plan)]
		for _, s := range samples {
			if s.invalidData {
				valid = false
			}
			if s.Report != nil {
				e.Reports = append(e.Reports, cloneReport(*s.Report))
			}
		}
		rounds[i] = e
		if len(e.Reports) == 0 {
			continue // All outcomes are already unknown.
		}
		outcomes, err := e.Outcomes()
		if err != nil {
			return err
		}
		for j := range samples {
			samples[j].Outcome = outcomes[samples[j].CaseID]
		}
	}
	// A later conflict blocks export but does not erase earlier verdicts.
	if valid {
		r.experiments = rounds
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
