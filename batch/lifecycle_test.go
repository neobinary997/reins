package batch_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func lifecycleSuite(checks ...eval.Check) batch.Suite {
	suite := batch.Suite{Revision: "v1"}
	for _, id := range []string{"first", "next"} {
		suite.Cases = append(suite.Cases, batch.Case{
			Task: eval.Case{ID: id}, Checks: checks, Required: []string{checks[0].Name},
		})
	}
	return suite
}

func lifecycleTrace(id string) trace.Run {
	return trace.Run{Version: 1, Record: trace.Record{ID: id}, StopReason: trace.Completed}
}

func hasStageError(s batch.SampleResult, stage batch.Stage, cause error) bool {
	for _, failure := range s.Errors {
		if failure.Stage == stage && errors.Is(failure.Err, cause) {
			return true
		}
	}
	return false
}

func TestBatchRejectsPausedRun(t *testing.T) {
	runErr := errors.New("handoff failed")
	for _, tc := range []struct {
		name   string
		status trace.Status
		reason trace.StopReason
		err    error
	}{
		{"approval", trace.Paused, trace.AwaitingApproval, nil},
		{"step boundary", trace.Paused, trace.StepPaused, nil},
		{"status only", trace.Paused, "", nil},
		{"approval reason only", "", trace.AwaitingApproval, nil},
		{"step reason only", "", trace.StepPaused, nil},
		{"with run error", trace.Paused, trace.AwaitingApproval, runErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tokens := int64(3)
			step := trace.Step{
				Record: trace.Record{Status: trace.Succeeded}, Number: 1,
				ModelCall: trace.ModelCall{FinishReason: "tool_calls", Attempts: []trace.Attempt{{InputTokens: &tokens}}},
				ToolCalls: []trace.ToolCall{{Record: trace.Record{Status: trace.Succeeded}}},
			}
			if tc.reason == trace.AwaitingApproval {
				step.Status, step.ToolCalls[0].Status = trace.Paused, trace.Pending
			}
			run := trace.Run{
				Version: 1, Record: trace.Record{ID: "paused", Status: tc.status},
				StopReason: tc.reason, Steps: []trace.Step{step},
			}
			// The snapshot passes this budget, but the next model call could exceed it.
			budget := eval.InputTokenLimit(4)
			var order []string
			check := eval.Check{Name: budget.Name, Evaluate: func(ctx context.Context, input eval.Input) (eval.Verdict, error) {
				order = append(order, "evaluate")
				return budget.Evaluate(ctx, input)
			}}
			opts := batch.Options{ID: "b", Variant: "v"}
			r, err := batch.Run(ctx, lifecycleSuite(check), opts, func(_ context.Context, sample batch.Sample) (batch.Environment, error) {
				order = append(order, "prepare")
				if sample.Task.ID == "next" {
					return batch.Environment{Run: func(context.Context) (trace.Run, error) {
						return lifecycleTrace("next"), nil
					}}, nil
				}
				return batch.Environment{
					Run: func(context.Context) (trace.Run, error) {
						order = append(order, "run")
						return run, tc.err
					},
					Collect: func(context.Context, string) ([]eval.Evidence, error) {
						order = append(order, "collect")
						return nil, nil
					},
					Close: func(context.Context) error {
						order = append(order, "close")
						tokens = 99
						return nil
					},
				}, nil
			})
			if !errors.Is(err, eval.ErrInvalidInput) || !slices.Equal(order, []string{"prepare", "run", "close"}) {
				t.Fatalf("order=%v samples=%+v err=%v", order, r.Samples, err)
			}
			s := r.Samples[0]
			if s.Status != batch.Errored || s.Outcome != eval.CaseUnknown || s.Report != nil ||
				s.RunID != run.ID || s.StopReason != tc.reason || s.Input == nil || s.Input.Trace.Status != tc.status ||
				!hasStageError(s, batch.StageRun, eval.ErrInvalidInput) || tc.err != nil && !hasStageError(s, batch.StageRun, tc.err) ||
				r.Samples[1].Status != batch.NotStarted {
				t.Fatalf("unexpected samples: %+v", r.Samples)
			}
			report, err := eval.Evaluate(ctx, *s.Input, budget)
			if err != nil || report.Summary.Usage.InputTokens != 3 || len(report.Results) != 1 || report.Results[0].Status != eval.Pass {
				t.Fatalf("independent snapshot evaluation: %+v, %v", report, err)
			}
			_, experimentErr := r.Experiment(1)
			_, archiveErr := r.Archive()
			_, summaryErr := r.Summary()
			if !errors.Is(experimentErr, eval.ErrInvalidInput) || !errors.Is(archiveErr, eval.ErrInvalidInput) || !errors.Is(summaryErr, eval.ErrInvalidInput) {
				t.Fatalf("invalid batch exported: experiment=%v archive=%v summary=%v", experimentErr, archiveErr, summaryErr)
			}
		})
	}
}

func TestBatchLifecycleErrors(t *testing.T) {
	failure := errors.New("sample failed")
	for _, tc := range []struct {
		stage batch.Stage
		order []string
	}{
		{"prepare", []string{"prepare", "close"}},
		{"run", []string{"prepare", "run", "evaluate", "close"}},
		{"collect", []string{"prepare", "run", "collect", "evaluate", "close"}},
	} {
		t.Run(string(tc.stage), func(t *testing.T) {
			var order []string
			check := eval.Check{Name: "evidence", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
				order = append(order, "evaluate")
				if text, ok := in.EvidenceText("test", ""); ok && text == "passed" {
					return eval.Verdict{Status: eval.Pass, Reason: "test passed"}, nil
				}
				return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "no test"}, nil
			}}
			prepare := func(_ context.Context, s batch.Sample) (batch.Environment, error) {
				order = append(order, "prepare")
				first := s.Task.ID == "first"
				env := batch.Environment{
					Run: func(context.Context) (trace.Run, error) {
						order = append(order, "run")
						run := lifecycleTrace(s.Task.ID)
						if first && tc.stage == "run" {
							run.StopReason = trace.ModelError
							return run, failure
						}
						return run, nil
					},
					Collect: func(_ context.Context, id string) ([]eval.Evidence, error) {
						order = append(order, "collect")
						evidence := []eval.Evidence{{RunID: id, Name: "test", Content: trace.Content{State: trace.Complete, Text: "passed"}}}
						if first && tc.stage == "collect" {
							return evidence, failure
						}
						return evidence, nil
					},
					Close: func(context.Context) error {
						order = append(order, "close")
						return nil
					},
				}
				if first && tc.stage == "prepare" {
					return env, failure
				}
				return env, nil
			}
			result, err := batch.Run(context.Background(), lifecycleSuite(check), batch.Options{ID: "batch", Variant: "v1"}, prepare)
			want := append(tc.order, "prepare", "run", "collect", "evaluate", "close")
			if err != nil || !slices.Equal(order, want) || len(result.Samples) != 2 {
				t.Fatalf("order=%v samples=%+v err=%v", order, result.Samples, err)
			}
			first, next := result.Samples[0], result.Samples[1]
			if first.Status != "error" || !hasStageError(first, tc.stage, failure) || next.Status != "completed" {
				t.Fatalf("samples=%+v", result.Samples)
			}
			if tc.stage == "prepare" {
				if first.RunID != "" || first.Report != nil {
					t.Fatalf("unexpected run after preparation failure: %+v", first)
				}
				return
			}
			wantStatus := eval.Pass
			if tc.stage == "run" {
				wantStatus = eval.InsufficientEvidence
				if first.StopReason != trace.ModelError {
					t.Fatalf("lost stop reason: %+v", first)
				}
			}
			if first.Input == nil || first.Input.Trace.ID != "first" || first.Report == nil || first.Report.RunID != "first" ||
				len(first.Report.Results) != 1 || first.Report.Results[0].Status != wantStatus {
				t.Fatalf("unexpected evaluation: %+v", first)
			}
		})
	}
}

func TestBatchCancelAndCleanupFailure(t *testing.T) {
	type key struct{}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "retained"))
	defer cancel()
	cleanupErr := errors.New("cleanup failed")
	var order []string
	check := eval.Check{Name: "first", Evaluate: func(context.Context, eval.Input) (eval.Verdict, error) {
		order = append(order, "evaluate")
		cancel()
		return eval.Verdict{Status: eval.Pass, Reason: "observed"}, nil
	}}
	prepare := func(context.Context, batch.Sample) (batch.Environment, error) {
		order = append(order, "prepare")
		return batch.Environment{
			Run: func(context.Context) (trace.Run, error) { return lifecycleTrace("run"), nil },
			Close: func(ctx context.Context) error {
				order = append(order, "close")
				deadline, ok := ctx.Deadline()
				if ctx.Err() != nil || ctx.Value(key{}) != "retained" || !ok || time.Until(deadline) > time.Minute {
					t.Errorf("unexpected cleanup context: %v", ctx)
				}
				return cleanupErr
			},
		}, nil
	}
	opts := batch.Options{ID: "batch", Variant: "v1", CleanupTimeout: time.Minute}
	result, err := batch.Run(ctx, lifecycleSuite(check, eval.OutputEquals("other")), opts, prepare)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, cleanupErr) || len(result.Samples) != 2 ||
		!slices.Equal(order, []string{"prepare", "evaluate", "close"}) {
		t.Fatalf("order=%v samples=%+v err=%v", order, result.Samples, err)
	}
	first := result.Samples[0]
	if first.Status != "canceled" || !hasStageError(first, "close", cleanupErr) || first.Report == nil ||
		len(first.Report.Results) != 1 || first.Report.Results[0].Status != eval.Pass || result.Samples[1].Status != "not_started" {
		t.Fatalf("unexpected partial result: %+v", result.Samples)
	}
	exp, err := result.Experiment(1)
	if err != nil || len(exp.Cases) != 2 || len(exp.Reports) != 1 || len(exp.Reports[0].Results) != 1 ||
		first.Outcome != eval.CasePassed || result.Samples[1].Outcome != eval.CaseUnknown {
		t.Fatalf("lost partial experiment: %+v, %v", exp, err)
	}
}

func TestBatchCancellationBoundaries(t *testing.T) {
	for _, stage := range []batch.Stage{"before", batch.StagePrepare, batch.StageRun, batch.StageCollect} {
		t.Run(string(stage), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var reached batch.Stage
			closed := 0
			enter := func(current batch.Stage) {
				if ctx.Err() != nil {
					t.Fatalf("started %s after cancellation", current)
				}
				reached = current
				if current == stage {
					cancel()
				}
			}
			enter("before")
			prepare := func(context.Context, batch.Sample) (batch.Environment, error) {
				enter(batch.StagePrepare)
				return batch.Environment{
					Run: func(context.Context) (trace.Run, error) {
						enter(batch.StageRun)
						return lifecycleTrace("run"), nil
					},
					Collect: func(_ context.Context, id string) ([]eval.Evidence, error) {
						enter(batch.StageCollect)
						return []eval.Evidence{{RunID: id, Name: "test"}}, nil
					},
					Close: func(context.Context) error { closed++; return nil },
				}, nil
			}
			r, err := batch.Run(ctx, lifecycleSuite(eval.OutputEquals("ok")), batch.Options{ID: "b", Variant: "v"}, prepare)
			if !errors.Is(err, context.Canceled) || reached != stage || len(r.Samples) != 2 || r.Samples[1].Status != batch.NotStarted {
				t.Fatalf("reached=%s samples=%+v err=%v", reached, r.Samples, err)
			}
			first := r.Samples[0]
			if stage == "before" {
				if first.Status != batch.NotStarted || closed != 0 {
					t.Fatalf("started a canceled batch: %+v", first)
				}
			} else if first.Status != batch.Canceled || !hasStageError(first, stage, context.Canceled) || closed != 1 {
				t.Fatalf("unexpected cancellation: %+v, closed=%d", first, closed)
			}
			wantInput := stage == batch.StageRun || stage == batch.StageCollect
			if (first.Input != nil) != wantInput || stage == batch.StageCollect && len(first.Input.Evidence) != 1 {
				t.Fatalf("lost evidence: %+v", first)
			}
			e, err := r.Experiment(1)
			if err != nil || len(e.Cases) != 2 || len(e.Reports) != 0 {
				t.Fatalf("expected the full plan with no reports: %+v, %v", e, err)
			}
		})
	}
}

func TestBatchSampleTimeout(t *testing.T) {
	var order []string
	prepare := func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		order = append(order, s.Task.ID)
		return batch.Environment{
			Run: func(ctx context.Context) (trace.Run, error) {
				run := lifecycleTrace(s.Task.ID)
				if s.Task.ID == "first" {
					select {
					case <-ctx.Done():
						run.StopReason = trace.ContextCanceled
						return run, ctx.Err()
					case <-time.After(5 * time.Second):
						t.Fatal("sample deadline did not fire")
					}
				}
				return run, nil
			},
			Close: func(context.Context) error {
				order = append(order, "close")
				return nil
			},
		}, nil
	}
	opts := batch.Options{ID: "batch", Variant: "v1", Timeout: 100 * time.Millisecond}
	result, err := batch.Run(context.Background(), lifecycleSuite(eval.OutputEquals("ok")), opts, prepare)
	if err != nil || len(result.Samples) != 2 || !slices.Equal(order, []string{"first", "close", "next", "close"}) {
		t.Fatalf("order=%v samples=%+v err=%v", order, result.Samples, err)
	}
	first := result.Samples[0]
	if first.Status != "timeout" || first.RunID != "first" || first.Report != nil ||
		!hasStageError(first, "run", context.DeadlineExceeded) || result.Samples[1].Status != "completed" {
		t.Fatalf("unexpected timeout result: %+v", result.Samples)
	}
}

func TestBatchStepLimitAndCleanupTimeout(t *testing.T) {
	// Step exhaustion still permits independent acceptance. A later cleanup
	// timeout stops scheduling without invalidating the report.
	check := eval.Check{Name: "accepted", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
		if in.Trace.StopReason != trace.StepLimit || len(in.Evidence) != 1 {
			t.Fatal("did not collect evidence after a controlled stop")
		}
		return eval.Verdict{Status: eval.Pass, Reason: "accepted"}, nil
	}}
	opts := batch.Options{ID: "b", Variant: "v", CleanupTimeout: time.Millisecond}
	r, err := batch.Run(context.Background(), lifecycleSuite(check), opts, func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		return batch.Environment{
			Run: func(context.Context) (trace.Run, error) {
				run := lifecycleTrace(s.Task.ID)
				run.StopReason = trace.StepLimit
				return run, nil
			},
			Collect: func(_ context.Context, id string) ([]eval.Evidence, error) {
				return []eval.Evidence{{RunID: id, Name: "test"}}, nil
			},
			Close: func(ctx context.Context) error {
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(5 * time.Second):
					t.Fatal("cleanup deadline did not fire")
					return nil
				}
			},
		}, nil
	})
	first := r.Samples[0]
	if !errors.Is(err, context.DeadlineExceeded) || first.Status != batch.Errored || first.Outcome != eval.CasePassed ||
		!hasStageError(first, batch.StageClose, context.DeadlineExceeded) || r.Samples[1].Status != batch.NotStarted {
		t.Fatalf("unexpected result after cleanup: %+v, %v", r.Samples, err)
	}
	if e, err := r.Experiment(1); err != nil || len(e.Reports) != 1 || e.Reports[0].RunID != first.RunID {
		t.Fatalf("missing accepted run: %+v, %v", e, err)
	}
}

func TestBatchCallbackPanic(t *testing.T) {
	for _, stage := range []batch.Stage{"prepare", "run", "collect", "close"} {
		t.Run(string(stage), func(t *testing.T) {
			var prepared, closed int
			fail := func(current batch.Stage) {
				if current == stage {
					panic("callback panic")
				}
			}
			prepare := func(context.Context, batch.Sample) (batch.Environment, error) {
				prepared++
				fail("prepare")
				return batch.Environment{
					Run: func(context.Context) (trace.Run, error) {
						fail("run")
						return lifecycleTrace("run"), nil
					},
					Collect: func(context.Context, string) ([]eval.Evidence, error) {
						fail("collect")
						return nil, nil
					},
					Close: func(context.Context) error {
						closed++
						fail("close")
						return nil
					},
				}, nil
			}
			opts := batch.Options{ID: "batch", Variant: "v1"}
			result, err := batch.Run(context.Background(), lifecycleSuite(eval.OutputEquals("ok")), opts, prepare)
			wantClosed := 1
			if stage == "prepare" {
				wantClosed = 0
			}
			if !errors.Is(err, batch.ErrCallbackPanic) || prepared != 1 || closed != wantClosed ||
				len(result.Samples) != 2 || !hasStageError(result.Samples[0], stage, batch.ErrCallbackPanic) ||
				result.Samples[1].Status != "not_started" {
				t.Fatalf("prepared=%d closed=%d samples=%+v err=%v", prepared, closed, result.Samples, err)
			}
		})
	}
}

func TestCanceledPrepareStillValidatesEnvironment(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	closed := 0
	r, err := batch.Run(ctx, lifecycleSuite(eval.OutputEquals("ok")), batch.Options{ID: "b", Variant: "v"},
		func(context.Context, batch.Sample) (batch.Environment, error) {
			cancel()
			return batch.Environment{Close: func(context.Context) error { closed++; return nil }}, nil
		})
	if !errors.Is(err, eval.ErrInvalidInput) || !errors.Is(err, context.Canceled) || closed != 1 {
		t.Fatalf("missing Run at cancellation: closed=%d err=%v", closed, err)
	}
	if _, err := r.Experiment(1); !errors.Is(err, eval.ErrInvalidInput) {
		t.Fatal("exported invalid environment")
	}
}

func TestReturnedPanicErrorKeepsTrace(t *testing.T) {
	// A nested batch can return the same sentinel without this callback panicking.
	r, err := batch.Run(context.Background(), lifecycleSuite(eval.OutputEquals("ok")), batch.Options{ID: "b", Variant: "v"},
		func(_ context.Context, s batch.Sample) (batch.Environment, error) {
			return batch.Environment{Run: func(context.Context) (trace.Run, error) {
				return lifecycleTrace(s.Task.ID), batch.ErrCallbackPanic
			}}, nil
		})
	if err != nil || len(r.Samples) != 2 {
		t.Fatalf("unexpected fatal error: %v", err)
	}
	for _, s := range r.Samples {
		if s.Report == nil || s.RunID != s.CaseID || !hasStageError(s, batch.StageRun, batch.ErrCallbackPanic) {
			t.Fatalf("lost run: %+v", s)
		}
	}
}

func TestBatchRunErrorWithoutID(t *testing.T) {
	failure := errors.New("run failed")
	for _, started := range []bool{false, true} {
		r, err := batch.Run(context.Background(), lifecycleSuite(eval.OutputEquals("ok")), batch.Options{ID: "b", Variant: "v"},
			func(_ context.Context, s batch.Sample) (batch.Environment, error) {
				return batch.Environment{Run: func(context.Context) (trace.Run, error) {
					if s.Task.ID == "next" {
						return lifecycleTrace("next"), nil
					}
					if started {
						return trace.Run{Version: 1, StopReason: trace.ModelError, Steps: []trace.Step{{Number: 1}}}, failure
					}
					return trace.Run{}, failure
				}}, nil
			})
		first := r.Samples[0]
		if first.Report != nil || !hasStageError(first, batch.StageRun, failure) {
			t.Fatalf("unexpected failed run: %+v", first)
		}
		exp, exportErr := r.Experiment(1)
		if started {
			if !errors.Is(err, eval.ErrInvalidInput) || !errors.Is(exportErr, eval.ErrInvalidInput) ||
				first.Input == nil || len(first.Input.Trace.Steps) != 1 || r.Samples[1].Status != batch.NotStarted {
				t.Fatalf("accepted malformed trace: %+v err=%v export=%v", r.Samples, err, exportErr)
			}
		} else if err != nil || exportErr != nil || first.Input != nil || len(exp.Reports) != 1 || exp.Reports[0].RunID != "next" {
			t.Fatalf("unexpected pre-start error: %+v err=%v export=%v", r.Samples, err, exportErr)
		}
	}
}
