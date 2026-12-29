// Package eval evaluates recorded runs and compares experiments offline.
// Checks receive independent snapshots and supply their own acceptance criteria.
package eval

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neobinary997/reins/trace"
)

// Case describes a task and optional application-defined criteria.
type Case struct {
	ID       string
	Input    string
	Metadata map[string]string
}

// Input holds the data available for one offline evaluation.
type Input struct {
	Case     Case
	Trace    trace.Run
	Evidence []Evidence
}

func (in Input) clone() Input {
	in.Case.Metadata = maps.Clone(in.Case.Metadata)
	in.Trace = in.Trace.Clone()
	in.Evidence = slices.Clone(in.Evidence)
	return in
}

// Status is the conclusion of a check that ran successfully.
type Status string

const (
	Pass                 Status = "pass"
	Fail                 Status = "fail"
	InsufficientEvidence Status = "insufficient_evidence"
)

// Verdict describes a conclusion and the evidence supporting it.
type Verdict struct {
	Status Status
	Reason string
}

// Check evaluates one criterion. Return an error only when the check itself fails.
type Check struct {
	Name     string
	Evaluate func(context.Context, Input) (Verdict, error)
}

// Result associates a completed verdict with its check.
type Result struct {
	Name string
	Verdict
}

// CheckError records an evaluator failure separately from task verdicts.
// Raw errors may contain sensitive data and are excluded from JSON.
type CheckError struct {
	Name string
	Err  error `json:"-"`
}

// Report contains independent verdicts, evaluator errors and observed metrics.
// It deliberately leaves the overall task decision to the application.
type Report struct {
	RunID   string
	CaseID  string
	Summary trace.Summary
	Results []Result
	Errors  []CheckError
}

// ErrInvalidInput indicates invalid evaluation data or incompatible experiments.
var ErrInvalidInput = errors.New("eval: invalid input")

// ErrCheckPanic identifies a panic in a synchronous evaluator. The panic
// payload is not included because it can contain sensitive input.
var ErrCheckPanic = errors.New("eval: check panicked")

func (check Check) run(ctx context.Context, snapshot Input) (verdict Verdict, err error) {
	if err := ctx.Err(); err != nil {
		return Verdict{}, err
	}
	defer func() {
		if recover() != nil {
			verdict, err = Verdict{}, ErrCheckPanic
		}
	}()
	return check.Evaluate(ctx, snapshot)
}

func (v Verdict) validate() error {
	switch v.Status {
	case Pass, Fail, InsufficientEvidence:
		if strings.TrimSpace(v.Reason) == "" {
			return errors.New("eval: missing verdict reason")
		}
		return nil
	default:
		return errors.New("eval: invalid verdict status")
	}
}

// Evaluate runs checks in order. Check failures do not prevent later checks.
// Invalid input starts no checks. Cancellation returns the partial report.
func Evaluate(ctx context.Context, in Input, checks ...Check) (Report, error) {
	if err := validate(in, checks); err != nil {
		return Report{}, err
	}
	report := Report{RunID: in.Trace.ID, CaseID: in.Case.ID, Summary: in.Trace.Summary()}
	// A callback may also hold references to the caller's original buffers.
	// Freeze the baseline before any check can change what later checks see.
	if len(checks) > 1 && ctx.Err() == nil {
		in = in.clone()
	}
	for _, check := range slices.Clone(checks) {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		verdict, err := check.run(ctx, in.clone())
		if err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return report, err
		}
		if err == nil {
			err = verdict.validate()
		}
		if err != nil {
			report.Errors = append(report.Errors, CheckError{Name: check.Name, Err: err})
			continue
		}
		report.Results = append(report.Results, Result{Name: check.Name, Verdict: verdict})
	}
	return report, ctx.Err()
}

// Validate verifies the trace version, record ownership and evidence bindings
// without evaluating checks or resolving references.
func (in Input) Validate() error {
	if in.Trace.Version != 1 || strings.TrimSpace(in.Trace.ID) == "" {
		return fmt.Errorf("%w: expected Trace v1 with a run ID", ErrInvalidInput)
	}
	return in.validateEvidence()
}

func validate(in Input, checks []Check) error {
	if err := in.Validate(); err != nil {
		return err
	}
	seen := make(map[string]bool, len(checks))
	for i, check := range checks {
		if strings.TrimSpace(check.Name) == "" || check.Evaluate == nil || seen[check.Name] {
			return fmt.Errorf("%w: check %d needs a unique name and an evaluator", ErrInvalidInput, i)
		}
		seen[check.Name] = true
	}
	return nil
}
