package batch_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestRepeatedInputSnapshots(t *testing.T) {
	suite := lifecycleSuite(eval.OutputEquals("ok"))
	suite.Cases = suite.Cases[:1]
	suite.Cases[0].Task.Metadata = map[string]string{"stock": "7"}
	opts := batch.Options{ID: "base", Variant: "a", Repeats: 3}
	r, err := batch.Run(context.Background(), suite, opts, func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		if s.Task.Metadata["stock"] != "7" {
			t.Fatalf("round %d inherited mutated stock", s.Round)
		}
		s.Task.Metadata["stock"] = "6"
		suite.Cases[0].Task.Metadata["stock"] = "0"
		return batch.Environment{Run: func(context.Context) (trace.Run, error) {
			run := lifecycleTrace(fmt.Sprint(s.Round))
			run.Output = trace.Content{State: trace.Complete, Text: "ok"}
			return run, nil
		}}, nil
	})
	if err != nil || r.Repeats != 3 || len(r.Samples) != 3 {
		t.Fatalf("unexpected result: %+v, %v", r, err)
	}
	first, err := r.Experiment(1)
	if err != nil {
		t.Fatal(err)
	}
	first.Cases[0].Required[0] = "changed"
	first.Reports[0].Results[0].Status = eval.Fail
	r.Cases[0].Required[0] = "changed"
	r.Samples[0].Input.Case.Metadata["stock"] = "changed"
	r.Samples[1].Report.Results[0].Status = eval.Fail
	for i, s := range r.Samples {
		if i > 0 && s.Input.Case.Metadata["stock"] != "7" {
			t.Fatalf("round %d shares input metadata with round 1", s.Round)
		}
		e, err := r.Experiment(i + 1)
		if err != nil || e.Cases[0].Required[0] != "output_equals" || len(e.Reports) != 1 ||
			e.Reports[0].RunID != fmt.Sprint(i+1) || e.Reports[0].Results[0].Status != eval.Pass {
			t.Fatalf("corrupt snapshot: %+v, %v", e, err)
		}
	}
	for _, round := range []int{-1, 0, 4} {
		if _, err := r.Experiment(round); !errors.Is(err, eval.ErrInvalidInput) {
			t.Fatalf("accepted round %d", round)
		}
	}
}

func TestRepeatedSampleFailures(t *testing.T) {
	failure := errors.New("sample failure")
	check := eval.Check{Name: "test", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
		switch in.Trace.ID {
		case "2/first":
			return eval.Verdict{}, failure
		case "3/first":
			return eval.Verdict{Status: eval.Fail, Reason: "failed"}, nil
		}
		if in.Trace.StopReason != trace.Completed {
			return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "interrupted"}, nil
		}
		return eval.Verdict{Status: eval.Pass, Reason: "passed"}, nil
	}}
	var order []string
	prepare := func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		id := fmt.Sprintf("%d/%s", s.Round, s.Task.ID)
		order = append(order, id)
		env := batch.Environment{Close: func(context.Context) error {
			order = append(order, "close "+id)
			return nil
		}}
		if id == "1/first" {
			return env, failure
		}
		env.Run = func(context.Context) (trace.Run, error) {
			run := lifecycleTrace(id)
			if id == "2/next" {
				run.StopReason = trace.ModelError
				return run, failure
			}
			return run, nil
		}
		return env, nil
	}
	opts := batch.Options{ID: "b", Variant: "v", Repeats: 3}
	r, err := batch.Run(context.Background(), lifecycleSuite(check), opts, prepare)
	want := []eval.Outcome{eval.CaseUnknown, eval.CasePassed, eval.CaseUnknown, eval.CaseUnknown, eval.CaseFailed, eval.CasePassed}
	if err != nil || len(r.Cases) != 2 || len(r.Samples) != len(want) {
		t.Fatalf("unexpected batch: %+v, %v", r, err)
	}
	var expected []string
	for i, id := range []string{"1/first", "1/next", "2/first", "2/next", "3/first", "3/next"} {
		expected = append(expected, id, "close "+id)
		s := r.Samples[i]
		if fmt.Sprintf("%d/%s", s.Round, s.CaseID) != id || s.Outcome != want[i] {
			t.Fatalf("sample %d: %+v", i, s)
		}
	}
	if !slices.Equal(order, expected) || !hasStageError(r.Samples[0], batch.StagePrepare, failure) ||
		!hasStageError(r.Samples[3], batch.StageRun, failure) || r.Samples[3].StopReason != trace.ModelError {
		t.Fatalf("order %v, samples %+v", order, r.Samples)
	}
	for i, ids := range [][]string{{"1/next"}, {"2/first", "2/next"}, {"3/first", "3/next"}} {
		e, err := r.Experiment(i + 1)
		if err != nil || e.ID != fmt.Sprintf("b/%d", i+1) || len(e.Cases) != 2 || len(e.Reports) != len(ids) {
			t.Fatalf("round %d: %+v, %v", i+1, e, err)
		}
		for j, id := range ids {
			if e.Reports[j].RunID != id || fmt.Sprintf("%d/%s", i+1, e.Reports[j].CaseID) != id {
				t.Fatalf("wrong report in %s: %+v", e.ID, e.Reports[j])
			}
		}
		if i == 1 && (len(e.Reports[0].Errors) != 1 || !errors.Is(e.Reports[0].Errors[0].Err, failure)) {
			t.Fatalf("missing evaluator error: %+v", e.Reports[0])
		}
	}
}

func TestRepeatedBatchStops(t *testing.T) {
	closeErr := errors.New("cleanup failed")
	for _, tc := range []struct {
		name    string
		cause   error
		started int
	}{
		{"cancel between rounds", context.Canceled, 2},
		{"cleanup fails mid-round", closeErr, 3},
		{"run ID reused across rounds", eval.ErrInvalidInput, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var prepared, closed int
			prepare := func(_ context.Context, s batch.Sample) (batch.Environment, error) {
				prepared++
				return batch.Environment{
					Run: func(context.Context) (trace.Run, error) {
						id := fmt.Sprintf("%d/%s", s.Round, s.Task.ID)
						if tc.cause == eval.ErrInvalidInput && s.Round == 2 {
							id = "1/first"
						}
						run := lifecycleTrace(id)
						run.Output = trace.Content{State: trace.Complete, Text: "ok"}
						return run, nil
					},
					Close: func(context.Context) error {
						closed++
						if tc.cause == context.Canceled && closed == 2 {
							cancel()
						}
						if tc.cause == closeErr && closed == 3 {
							return closeErr
						}
						return nil
					},
				}, nil
			}
			opts := batch.Options{ID: "b", Variant: "v", Repeats: 3}
			r, err := batch.Run(ctx, lifecycleSuite(eval.OutputEquals("ok")), opts, prepare)
			if !errors.Is(err, tc.cause) || prepared != tc.started || closed != prepared || len(r.Samples) != 6 {
				t.Fatalf("prepared=%d closed=%d samples=%+v err=%v", prepared, closed, r.Samples, err)
			}
			if r.Samples[0].Outcome != eval.CasePassed || r.Samples[1].Outcome != eval.CasePassed {
				t.Fatal("lost completed round")
			}
			for i := tc.started; i < 6; i++ {
				s := r.Samples[i]
				if s.Round != i/2+1 || s.Status != batch.NotStarted || s.Outcome != eval.CaseUnknown || s.RunID != "" {
					t.Fatalf("unexpected unstarted sample: %+v", s)
				}
			}
			wantReports := []int{2, tc.started - 2, 0}
			for round := 1; round <= 3; round++ {
				e, err := r.Experiment(round)
				if tc.cause == eval.ErrInvalidInput {
					if !errors.Is(err, eval.ErrInvalidInput) {
						t.Fatalf("exported round %d after duplicate run ID", round)
					}
					continue
				}
				if err != nil || len(e.Cases) != 2 || len(e.Reports) != wantReports[round-1] {
					t.Fatalf("round %d: %+v, %v", round, e, err)
				}
			}
		})
	}
}

func TestRepeatedRunIDAfterTimeout(t *testing.T) {
	suite := lifecycleSuite(eval.OutputEquals("ok"))
	suite.Cases = suite.Cases[:1]
	opts := batch.Options{ID: "b", Variant: "v", Repeats: 3, Timeout: 100 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := batch.Run(ctx, suite, opts, func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		return batch.Environment{Run: func(ctx context.Context) (trace.Run, error) {
			run := lifecycleTrace("reused")
			if s.Round == 1 {
				<-ctx.Done()
				run.StopReason = trace.ContextCanceled
				return run, ctx.Err()
			}
			return run, nil
		}}, nil
	})
	if !errors.Is(err, eval.ErrInvalidInput) || len(r.Samples) != 3 || r.Samples[0].Status != batch.TimedOut ||
		r.Samples[0].Report != nil || r.Samples[0].RunID != "reused" || !hasStageError(r.Samples[1], batch.StageRun, eval.ErrInvalidInput) ||
		r.Samples[2].Status != batch.NotStarted {
		t.Fatalf("lost unreported run: %+v, %v", r.Samples, err)
	}
}
