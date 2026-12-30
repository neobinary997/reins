package batch

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

// invoke confines panic recovery to synchronous application callbacks.
func invoke[T any](fn func() (T, error)) (value T, err error, panicked bool) {
	defer func() {
		if recover() != nil {
			err, panicked = ErrCallbackPanic, true
		}
	}()
	value, err = fn()
	return value, err, false
}

func (s *SampleResult) record(stage Stage, err error) {
	if err != nil {
		s.Errors = append(s.Errors, StageError{Stage: stage, Err: err})
	}
}

func (s *SampleResult) execute(parent context.Context, opts Options, c Case, prepare Prepare, sched *scheduler) (fatal error) {
	ctx := parent
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(parent, opts.Timeout)
		defer cancel()
	}
	task := c.Task
	task.Metadata = maps.Clone(task.Metadata)
	sample := Sample{BatchID: opts.ID, Variant: opts.Variant, Round: s.Round, Task: task}
	if parent.Err() != nil {
		return nil // Canceled before Prepare: leave the slot not started.
	}
	stage := StagePrepare
	var env Environment
	defer func() {
		// Block new assignments before a possibly slow cleanup. Other workers
		// finish their current samples under their original contexts.
		if fatal != nil {
			sched.stop()
		}
		// Freeze the sample's cancellation state before starting cleanup.
		done := ctx.Err()
		if done != nil && (len(s.Errors) == 0 || !errors.Is(s.Errors[len(s.Errors)-1].Err, done)) {
			s.record(stage, done)
		}
		if env.Close != nil {
			err := cleanup(ctx, opts.CleanupTimeout, env.Close)
			if err != nil {
				sched.stop()
			}
			s.record(StageClose, err)
			fatal = errors.Join(fatal, err)
		}
		switch {
		case done == context.Canceled:
			s.Status = Canceled
		case done == context.DeadlineExceeded:
			s.Status = TimedOut
		case len(s.Errors) > 0:
			s.Status = Errored
		default:
			s.Status = Completed
		}
	}()

	if ctx.Err() != nil {
		return nil
	}
	var err error
	var panicked bool
	env, err, panicked = invoke(func() (Environment, error) { return prepare(ctx, sample) })
	s.record(stage, err)
	if panicked {
		return err
	}
	if err != nil {
		return nil
	}
	if env.Run == nil {
		return s.invalid(stage, fmt.Errorf("%w: environment has no Run function", eval.ErrInvalidInput))
	}
	if ctx.Err() != nil {
		return nil
	}

	stage = StageRun
	run, runErr, panicked := invoke(func() (trace.Run, error) { return env.Run(ctx) })
	s.record(stage, runErr)
	if panicked {
		return runErr
	}
	if runErr != nil && reflect.ValueOf(run).IsZero() {
		return nil // Run never started.
	}
	s.RunID, s.StopReason = run.ID, run.StopReason
	s.Input = &eval.Input{Case: c.Task, Trace: run.Clone()}
	// The frozen case is reused across rounds, but each public input is mutable.
	s.Input.Case.Metadata = maps.Clone(c.Task.Metadata)
	if err := s.Input.Validate(); err != nil {
		return s.invalid(stage, err)
	}
	if !sched.reserve(run.ID) {
		return s.invalid(stage, fmt.Errorf("%w: duplicate run ID", eval.ErrInvalidInput))
	}
	// A snapshot can be evaluated offline, but the batch needs the final
	// trace before collecting evidence and releasing the environment.
	if run.Status == trace.Paused || run.StopReason == trace.AwaitingApproval || run.StopReason == trace.StepPaused {
		return s.invalid(stage, fmt.Errorf("%w: Environment.Run must resume a paused run before returning", eval.ErrInvalidInput))
	}

	if runErr == nil && env.Collect != nil && ctx.Err() == nil {
		stage = StageCollect
		evidence, err, panicked := invoke(func() ([]eval.Evidence, error) { return env.Collect(ctx, run.ID) })
		s.Input.Evidence = slices.Clone(evidence)
		s.record(stage, err)
		if panicked {
			return err
		}
	}
	if ctx.Err() != nil {
		// Even a canceled collector can return evidence for the wrong run.
		if err := s.Input.Validate(); err != nil {
			return s.invalid(stage, err)
		}
		return nil
	}

	stage = StageEvaluate
	report, err := eval.Evaluate(ctx, *s.Input, c.Checks...)
	if err != nil && report.RunID == "" {
		return s.invalid(stage, err)
	}
	s.Report = &report
	s.record(stage, err)
	return nil
}

func (s *SampleResult) invalid(stage Stage, err error) error {
	s.invalidData = true
	s.record(stage, err)
	return err
}

func cleanup(parent context.Context, timeout time.Duration, closeEnv func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), timeout)
	defer cancel()
	_, err, _ := invoke(func() (struct{}, error) { return struct{}{}, closeEnv(ctx) })
	if ctx.Err() != nil && !errors.Is(err, ctx.Err()) {
		return errors.Join(err, ctx.Err())
	}
	return err
}
