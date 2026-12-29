package batch

import (
	"fmt"
	"slices"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

// Result contains the full plan, including samples that never started.
// JSON includes identifiers, states and error stages only, omitting the raw
// inputs and reports. Save those separately if offline reevaluation is needed.
type Result struct {
	ID            string
	Variant       string
	SuiteRevision string
	Repeats       int
	Cases         []eval.CaseSpec
	Samples       []SampleResult
	experiment    *eval.Experiment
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

// Experiment returns a detached snapshot for round 1, including the full plan
// and only the reports actually obtained. Invalid batches and other round
// numbers return an error wrapping eval.ErrInvalidInput.
func (r Result) Experiment(round int) (eval.Experiment, error) {
	if round != 1 || r.experiment == nil {
		return eval.Experiment{}, fmt.Errorf("%w: no valid experiment for round %d", eval.ErrInvalidInput, round)
	}
	return cloneExperiment(*r.experiment), nil
}

func (r *Result) finish() error {
	e := eval.Experiment{ID: r.ID + "/1", Variant: r.Variant, SuiteRevision: r.SuiteRevision, Cases: r.Cases}
	valid := true
	for _, s := range r.Samples {
		if s.invalidData {
			valid = false
		}
		if s.Report != nil {
			e.Reports = append(e.Reports, *s.Report)
		}
	}
	outcomes, err := e.Outcomes()
	if err != nil {
		return err
	}
	for i := range r.Samples {
		r.Samples[i].Outcome = outcomes[r.Samples[i].CaseID]
	}
	// A later conflict blocks export but does not erase earlier verdicts.
	if valid {
		frozen := cloneExperiment(e)
		r.experiment = &frozen
	}
	return nil
}

func cloneExperiment(e eval.Experiment) eval.Experiment {
	e.Cases = slices.Clone(e.Cases)
	for i, c := range e.Cases {
		e.Cases[i].Required = slices.Clone(c.Required)
	}
	e.Reports = slices.Clone(e.Reports)
	for i, r := range e.Reports {
		e.Reports[i].Results = slices.Clone(r.Results)
		e.Reports[i].Errors = slices.Clone(r.Errors)
	}
	return e
}
