package batch_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

type parallelResult struct {
	result batch.Result
	err    error
}

// Cancel when the worker derives the sample deadline, after assignment but
// before Prepare. No application callbacks have started at this point.
type cancelOnDeadline struct {
	context.Context
	cancel context.CancelFunc
}

func (c cancelOnDeadline) Deadline() (time.Time, bool) {
	c.cancel()
	return c.Context.Deadline()
}

func TestCancelBeforeParallelPrepare(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := batch.Options{ID: "b", Variant: "v", Parallelism: 2, Timeout: time.Second}
	r, err := batch.Run(cancelOnDeadline{ctx, cancel}, lifecycleSuite(eval.OutputEquals("ok")), opts,
		func(context.Context, batch.Sample) (batch.Environment, error) {
			t.Error("started canceled sample")
			return batch.Environment{}, nil
		})
	if !errors.Is(err, context.Canceled) || len(r.Samples) != 2 {
		t.Fatalf("unexpected result: %+v, %v", r, err)
	}
	for _, s := range r.Samples {
		if s.Status != batch.NotStarted || len(s.Errors) != 0 {
			t.Fatalf("counted unstarted sample as a preparation failure: %+v", s)
		}
	}
}

func startParallelBatch(ctx context.Context, prepare batch.Prepare) <-chan parallelResult {
	suite := lifecycleSuite(eval.OutputEquals("ok"))
	third := suite.Cases[0]
	third.Task.ID = "third"
	suite.Cases = append(suite.Cases, third)
	done := make(chan parallelResult, 1)
	go func() {
		opts := batch.Options{ID: "batch", Variant: "v1", Repeats: 2, Parallelism: 2}
		result, err := batch.Run(ctx, suite, opts, prepare)
		done <- parallelResult{result, err}
	}()
	return done
}

func receiveParallel[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-ctx.Done():
		t.Fatalf("waiting for batch callback: %v", ctx.Err())
		var zero T
		return zero
	}
}

func TestParallelRoundOrderAndCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var active, closed atomic.Int32
	closing := make(chan string, 6)
	gates := map[string]chan struct{}{"1/first": make(chan struct{}), "1/next": make(chan struct{})}
	done := startParallelBatch(ctx, func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		id := fmt.Sprintf("%d/%s", s.Round, s.Task.ID)
		if n := active.Add(1); n > 2 {
			t.Errorf("%s started with %d active environments", id, n)
		}
		if s.Round == 2 && closed.Load() < 3 {
			t.Errorf("%s started before round 1 finished cleaning up", id)
		}
		return batch.Environment{
			Run: func(context.Context) (trace.Run, error) {
				run := lifecycleTrace(id)
				run.Output = trace.Content{State: trace.Complete, Text: "ok"}
				return run, nil
			},
			Close: func(context.Context) error {
				defer active.Add(-1)
				closing <- id
				if gate := gates[id]; gate != nil {
					select {
					case <-gate:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				closed.Add(1)
				return nil
			},
		}, nil
	})
	// Both slots remain occupied through Close. Release the second sample
	// first, then let the third reach Close while the first remains blocked.
	a, b := receiveParallel(t, ctx, closing), receiveParallel(t, ctx, closing)
	if a == b || gates[a] == nil || gates[b] == nil {
		t.Fatalf("first two cleanups: %s, %s", a, b)
	}
	close(gates["1/next"])
	if got := receiveParallel(t, ctx, closing); got != "1/third" {
		t.Fatalf("unexpected third cleanup: %s", got)
	}
	close(gates["1/first"])
	out := receiveParallel(t, ctx, done)
	if out.err != nil || active.Load() != 0 || closed.Load() != 6 || len(out.result.Samples) != 6 {
		t.Fatalf("active=%d closed=%d result=%+v err=%v", active.Load(), closed.Load(), out.result, out.err)
	}
	for i, id := range []string{"1/first", "1/next", "1/third", "2/first", "2/next", "2/third"} {
		s := out.result.Samples[i]
		if s.RunID != id || s.Status != batch.Completed || s.Outcome != eval.CasePassed {
			t.Fatalf("sample %d: %+v", i, s)
		}
	}
}

func TestParallelCancellationWaitsForCleanup(t *testing.T) {
	deadline, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	ctx, cancel := context.WithCancel(deadline)
	defer cancel()
	started, closing := make(chan string, 6), make(chan string, 6)
	release := make(chan struct{})
	var closed atomic.Int32
	done := startParallelBatch(ctx, func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		if ctx.Err() != nil {
			t.Errorf("prepared %s after cancellation", s.Task.ID)
		}
		return batch.Environment{
			Run: func(runCtx context.Context) (trace.Run, error) {
				started <- s.Task.ID
				<-runCtx.Done()
				run := lifecycleTrace(s.Task.ID)
				run.StopReason = trace.ContextCanceled
				return run, runCtx.Err()
			},
			Close: func(cleanupCtx context.Context) error {
				if cleanupCtx.Err() != nil {
					t.Errorf("cleanup for %s inherited cancellation", s.Task.ID)
				}
				closing <- s.Task.ID
				select {
				case <-release:
					closed.Add(1)
					return nil
				case <-deadline.Done():
					return deadline.Err()
				}
			},
		}, nil
	})
	for range 2 {
		receiveParallel(t, deadline, started)
	}
	cancel()
	for range 2 {
		receiveParallel(t, deadline, closing)
	}
	select {
	case <-done:
		t.Fatal("batch returned before cleanup")
	default:
	}
	close(release)
	out := receiveParallel(t, deadline, done)
	if !errors.Is(out.err, context.Canceled) || closed.Load() != 2 || len(out.result.Samples) != 6 {
		t.Fatalf("closed=%d result=%+v err=%v", closed.Load(), out.result, out.err)
	}
	for i, s := range out.result.Samples {
		if i < 2 {
			if s.Status != batch.Canceled || s.Input == nil || s.Report != nil || !hasStageError(s, batch.StageRun, context.Canceled) {
				t.Fatalf("lost canceled run: %+v", s)
			}
		} else if s.Status != batch.NotStarted || s.RunID != "" {
			t.Fatalf("unexpected queued sample: %+v", s)
		}
	}
}

func TestParallelPausedRunStopsScheduling(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	otherStarted := make(chan struct{})
	pausedClosing := make(chan struct{})
	var closed atomic.Int32
	done := startParallelBatch(ctx, func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		if s.Round != 1 || s.Task.ID == "third" {
			t.Errorf("prepared queued sample %d/%s", s.Round, s.Task.ID)
			return batch.Environment{}, errors.New("unexpected preparation")
		}
		return batch.Environment{
			Run: func(ctx context.Context) (trace.Run, error) {
				run := lifecycleTrace(s.Task.ID)
				if s.Task.ID == "first" {
					select {
					case <-otherStarted:
					case <-ctx.Done():
						return trace.Run{}, ctx.Err()
					}
					run.Status, run.StopReason = trace.Paused, trace.StepPaused
					return run, nil
				}
				close(otherStarted)
				// Free this worker only after the paused sample enters cleanup.
				select {
				case <-pausedClosing:
				case <-ctx.Done():
					return trace.Run{}, ctx.Err()
				}
				run.Status = trace.Succeeded
				run.Output = trace.Content{State: trace.Complete, Text: "ok"}
				return run, nil
			},
			Close: func(context.Context) error {
				closed.Add(1)
				if s.Task.ID == "first" {
					close(pausedClosing)
				}
				return nil
			},
		}, nil
	})
	out := receiveParallel(t, ctx, done)
	samples := out.result.Samples
	if !errors.Is(out.err, eval.ErrInvalidInput) || closed.Load() != 2 || len(samples) != 6 {
		t.Fatalf("closed=%d samples=%+v err=%v", closed.Load(), samples, out.err)
	}
	paused, other := samples[0], samples[1]
	if paused.Status != batch.Errored || paused.Report != nil || paused.Outcome != eval.CaseUnknown ||
		!hasStageError(paused, batch.StageRun, eval.ErrInvalidInput) {
		t.Fatalf("unexpected paused sample: %+v", paused)
	}
	if other.Status != batch.Completed || other.Outcome != eval.CasePassed || other.Report == nil {
		t.Fatalf("lost in-flight result: %+v", other)
	}
	for _, s := range samples[2:] {
		if s.Status != batch.NotStarted || s.RunID != "" {
			t.Fatalf("scheduled after pause: %+v", s)
		}
	}
}

func TestParallelDuplicateRunID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var closed atomic.Int32
	started := make(chan struct{}, 6)
	release := make(chan struct{})
	closing := make(chan struct{}, 6)
	done := startParallelBatch(ctx, func(_ context.Context, _ batch.Sample) (batch.Environment, error) {
		return batch.Environment{
			Run: func(context.Context) (trace.Run, error) {
				started <- struct{}{}
				select {
				case <-release:
					return lifecycleTrace("shared"), nil
				case <-ctx.Done():
					return trace.Run{}, ctx.Err()
				}
			},
			// Hold the accepted run until the conflicting run reaches cleanup.
			// This makes the third case eligible only after the conflict.
			Collect: func(context.Context, string) ([]eval.Evidence, error) {
				select {
				case <-closing:
					return nil, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			},
			Close: func(context.Context) error {
				closed.Add(1)
				closing <- struct{}{}
				return nil
			},
		}, nil
	})
	for range 2 {
		receiveParallel(t, ctx, started)
	}
	close(release)
	out := receiveParallel(t, ctx, done)
	if !errors.Is(out.err, eval.ErrInvalidInput) || len(out.result.Samples) != 6 || closed.Load() != 2 {
		t.Fatalf("closed=%d result=%+v err=%v", closed.Load(), out.result, out.err)
	}
	var conflicts, reports int
	for i, s := range out.result.Samples {
		if hasStageError(s, batch.StageRun, eval.ErrInvalidInput) {
			conflicts++
		}
		if s.Report != nil {
			reports++
		}
		if i >= 2 && s.Status != batch.NotStarted {
			t.Fatalf("started a queued case after ID conflict: %+v", s)
		}
	}
	if conflicts != 1 || reports != 1 {
		t.Fatalf("conflicts=%d reports=%d", conflicts, reports)
	}
	if _, err := out.result.Experiment(1); !errors.Is(err, eval.ErrInvalidInput) {
		t.Fatal("exported a batch with duplicate run IDs")
	}
}
