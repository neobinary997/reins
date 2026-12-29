// Package batch runs evaluations in order using an environment supplied by
// the application for each case. It has no model or storage dependencies.
package batch

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

// Suite describes the fixed tasks and evaluation rules for one suite revision.
type Suite struct {
	Revision string
	Cases    []Case
}

// Case binds a task to its checks. Every required name must identify a check.
// Additional checks are diagnostic and do not determine the task outcome.
type Case struct {
	Task     eval.Case
	Checks   []eval.Check
	Required []string
}

// Options identifies a batch and bounds each sample independently.
type Options struct {
	ID      string
	Variant string
	// Only one serial round is supported. Both fields accept 0 or 1.
	Repeats     int
	Parallelism int
	// Timeout covers preparation through evaluation. Zero uses the parent deadline.
	Timeout time.Duration
	// CleanupTimeout bounds the separate cleanup context. Zero selects ten seconds.
	CleanupTimeout time.Duration
}

// Sample is an isolated copy of the task assigned to one environment.
type Sample struct {
	BatchID string
	Variant string
	Round   int
	Task    eval.Case
}

// Prepare creates a fresh environment for a sample. A non-nil Close is called
// even if Prepare also returns an error. Prepare owns resources until it returns.
type Prepare func(context.Context, Sample) (Environment, error)

// Environment owns one sample's mutable state. Run must return the trace of
// the run it started, including on error. Return a zero trace.Run and an error
// if no run started. Collect optionally obtains independent evidence after Run
// returns without an error. A non-nil Close runs once before the next sample.
type Environment struct {
	Run     func(context.Context) (trace.Run, error)
	Collect func(ctx context.Context, runID string) ([]eval.Evidence, error)
	Close   func(context.Context) error
}

// ErrCallbackPanic replaces a synchronous environment panic without exposing its payload.
var ErrCallbackPanic = errors.New("batch: environment callback panicked")

// Run validates the entire suite before invoking any callbacks, then executes
// one serial round. Ordinary sample errors are recorded in Result.Samples.
// Cancellation, invalid data, environment panics and cleanup errors stop scheduling
// and return the available result. Callbacks must cooperate with cancellation.
func Run(ctx context.Context, suite Suite, opts Options, prepare Prepare) (Result, error) {
	cases, plan, err := freeze(suite, opts, prepare)
	if err != nil {
		return Result{}, err
	}
	if opts.CleanupTimeout == 0 {
		opts.CleanupTimeout = 10 * time.Second
	}
	result := Result{
		ID: opts.ID, Variant: opts.Variant, SuiteRevision: suite.Revision, Repeats: 1,
		Cases: plan, Samples: make([]SampleResult, len(cases)),
	}
	for i, c := range cases {
		result.Samples[i] = SampleResult{Round: 1, CaseID: c.Task.ID, Status: NotStarted, Outcome: eval.CaseUnknown}
	}
	runs := make(map[string]bool, len(cases))
	for i, c := range cases {
		if ctx.Err() != nil {
			break
		}
		err = result.Samples[i].execute(ctx, opts, c, prepare, runs)
		if err != nil {
			break
		}
	}
	exportErr := result.finish()
	return result, errors.Join(err, exportErr, ctx.Err())
}

// freeze gives the batch independent ownership before the first application
// callback, including callbacks with access to the caller's original suite.
func freeze(suite Suite, opts Options, prepare Prepare) ([]Case, []eval.CaseSpec, error) {
	if prepare == nil || opts.Timeout < 0 || opts.CleanupTimeout < 0 {
		return nil, nil, fmt.Errorf("%w: expected a prepare function and nonnegative timeouts", eval.ErrInvalidInput)
	}
	if opts.Repeats < 0 || opts.Repeats > 1 || opts.Parallelism < 0 || opts.Parallelism > 1 {
		return nil, nil, fmt.Errorf("%w: only one serial round is supported", eval.ErrInvalidInput)
	}
	cases := slices.Clone(suite.Cases)
	plan := make([]eval.CaseSpec, len(cases))
	for i := range cases {
		c := &cases[i]
		c.Task.Metadata = maps.Clone(c.Task.Metadata)
		c.Checks = slices.Clone(c.Checks)
		plan[i] = eval.CaseSpec{ID: c.Task.ID, Required: slices.Clone(c.Required)}
		names := make(map[string]bool, len(c.Checks))
		for _, check := range c.Checks {
			if strings.TrimSpace(check.Name) == "" || names[check.Name] || check.Evaluate == nil {
				return nil, nil, fmt.Errorf("%w: invalid or duplicate check in case %d", eval.ErrInvalidInput, i)
			}
			names[check.Name] = true
		}
		for _, name := range c.Required {
			if !names[name] {
				return nil, nil, fmt.Errorf("%w: undefined required check in case %d", eval.ErrInvalidInput, i)
			}
		}
	}
	// Reuse the offline contract for IDs, the revision and required check sets.
	e := eval.Experiment{ID: opts.ID, Variant: opts.Variant, SuiteRevision: suite.Revision, Cases: plan}
	if _, err := e.Outcomes(); err != nil {
		return nil, nil, err
	}
	return cases, plan, nil
}
