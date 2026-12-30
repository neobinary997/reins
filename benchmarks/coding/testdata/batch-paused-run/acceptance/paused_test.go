package batch_test

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestBenchmarkPausedRun(t *testing.T) {
	handoff := errors.New("lost handoff")
	for _, tc := range []struct {
		status trace.Status
		reason trace.StopReason
		runErr error
	}{
		{trace.Paused, trace.AwaitingApproval, nil},
		{trace.Paused, trace.StepPaused, handoff},
		{trace.Paused, "", nil},
		{"", trace.AwaitingApproval, nil},
		{"", trace.StepPaused, nil},
	} {
		var calls []string
		tokens := int64(3)
		step := trace.Step{
			Number: 1, Record: trace.Record{Status: trace.Succeeded},
			ModelCall: trace.ModelCall{FinishReason: "tool_calls", Attempts: []trace.Attempt{{InputTokens: &tokens}}},
			ToolCalls: []trace.ToolCall{{Record: trace.Record{Status: trace.Succeeded}}},
		}
		if tc.reason == trace.AwaitingApproval {
			step.Status, step.ToolCalls[0].Status = trace.Paused, trace.Pending
		}
		run := trace.Run{
			Version: 1, Record: trace.Record{ID: "pending", Status: tc.status}, StopReason: tc.reason,
			Steps: []trace.Step{step},
		}
		check := eval.InputTokenLimit(4)
		budget := check.Evaluate
		check.Evaluate = func(ctx context.Context, in eval.Input) (eval.Verdict, error) {
			calls = append(calls, "evaluate")
			return budget(ctx, in)
		}
		opts := batch.Options{ID: "probe", Variant: "test"}
		result, err := batch.Run(context.Background(), lifecycleSuite(check), opts, func(_ context.Context, s batch.Sample) (batch.Environment, error) {
			calls = append(calls, s.Task.ID)
			return batch.Environment{
				Run: func(context.Context) (trace.Run, error) {
					if s.Task.ID != "first" {
						return lifecycleTrace("next"), nil
					}
					return run, tc.runErr
				},
				Collect: func(context.Context, string) ([]eval.Evidence, error) {
					calls = append(calls, "collect")
					return nil, nil
				},
				Close: func(context.Context) error {
					calls = append(calls, "close")
					tokens = 99
					return nil
				},
			}, nil
		})
		if !errors.Is(err, eval.ErrInvalidInput) || !slices.Equal(calls, []string{"first", "close"}) {
			t.Errorf("paused run accepted: status=%q reason=%q calls=%v err=%v", tc.status, tc.reason, calls, err)
			continue
		}
		first := result.Samples[0]
		if first.Status != batch.Errored || first.Outcome != eval.CaseUnknown || first.Report != nil ||
			first.Input == nil || first.RunID != run.ID || first.StopReason != tc.reason ||
			!hasStageError(first, batch.StageRun, eval.ErrInvalidInput) ||
			tc.runErr != nil && !hasStageError(first, batch.StageRun, tc.runErr) ||
			result.Samples[1].Status != batch.NotStarted {
			t.Fatalf("lost run diagnostics or started queued work: %+v", result.Samples)
		}
		report, err := eval.Evaluate(context.Background(), *first.Input, eval.InputTokenLimit(4))
		if err != nil || report.Summary.Usage.InputTokens != 3 || len(report.Results) != 1 || report.Results[0].Status != eval.Pass {
			t.Fatalf("standalone evaluation lost original snapshot: %+v, %v", report, err)
		}
		_, archiveErr := result.Archive()
		_, summaryErr := result.Summary()
		_, experimentErr := result.Experiment(1)
		if !errors.Is(archiveErr, eval.ErrInvalidInput) || !errors.Is(summaryErr, eval.ErrInvalidInput) || !errors.Is(experimentErr, eval.ErrInvalidInput) {
			t.Fatal("invalid batch was exportable")
		}
	}
	t.Run("parallel", checkParallelPause)
}

func checkParallelPause(t *testing.T) {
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
