package batch_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestBatchValidatesBeforePrepare(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*batch.Suite, *batch.Options)
	}{
		{"empty suite", func(s *batch.Suite, _ *batch.Options) { s.Cases = nil }},
		{"empty revision", func(s *batch.Suite, _ *batch.Options) { s.Revision = " " }},
		{"duplicate task", func(s *batch.Suite, _ *batch.Options) { s.Cases[1].Task.ID = "first" }},
		{"blank task", func(s *batch.Suite, _ *batch.Options) { s.Cases[1].Task.ID = " " }},
		{"missing check", func(s *batch.Suite, _ *batch.Options) { s.Cases[1].Required = []string{"absent"} }},
		{"no required checks", func(s *batch.Suite, _ *batch.Options) { s.Cases[1].Required = nil }},
		{"duplicate required", func(s *batch.Suite, _ *batch.Options) {
			s.Cases[1].Required = []string{"output_equals", "output_equals"}
		}},
		{"duplicate check", func(s *batch.Suite, _ *batch.Options) {
			s.Cases[1].Checks = append(s.Cases[1].Checks, eval.OutputEquals("other"))
		}},
		{"nil diagnostic", func(s *batch.Suite, _ *batch.Options) {
			s.Cases[1].Checks = append(s.Cases[1].Checks, eval.Check{Name: "other"})
		}},
		{"blank ID", func(_ *batch.Suite, o *batch.Options) { o.ID = " " }},
		{"empty variant", func(_ *batch.Suite, o *batch.Options) { o.Variant = "" }},
		{"negative timeout", func(_ *batch.Suite, o *batch.Options) { o.Timeout = -1 }},
		{"negative cleanup", func(_ *batch.Suite, o *batch.Options) { o.CleanupTimeout = -1 }},
		{"negative repeats", func(_ *batch.Suite, o *batch.Options) { o.Repeats = -1 }},
		{"sample count overflow", func(_ *batch.Suite, o *batch.Options) { o.Repeats = math.MaxInt/2 + 1 }},
		{"sample storage overflow", func(s *batch.Suite, o *batch.Options) {
			s.Cases = s.Cases[:1]
			o.Repeats = math.MaxInt
		}},
		{"negative parallelism", func(_ *batch.Suite, o *batch.Options) { o.Parallelism = -1 }},
		{"parallel", func(_ *batch.Suite, o *batch.Options) { o.Parallelism = 2 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			suite := lifecycleSuite(eval.OutputEquals("ok"))
			opts := batch.Options{ID: "b", Variant: "v"}
			tc.change(&suite, &opts)
			result, err := batch.Run(context.Background(), suite, opts, func(context.Context, batch.Sample) (batch.Environment, error) {
				t.Fatal("invalid plan started preparation")
				return batch.Environment{}, nil
			})
			if !errors.Is(err, eval.ErrInvalidInput) || len(result.Samples) != 0 {
				t.Fatalf("invalid plan: %+v, %v", result, err)
			}
		})
	}
	if _, err := batch.Run(context.Background(), lifecycleSuite(eval.OutputEquals("ok")), batch.Options{ID: "b", Variant: "v"}, nil); !errors.Is(err, eval.ErrInvalidInput) {
		t.Fatalf("accepted nil prepare: %v", err)
	}
}

func TestBatchFreezesPlanAndSnapshots(t *testing.T) {
	check := eval.Check{Name: "ok", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
		if in.Case.Metadata["version"] != "v1" || in.Trace.Metadata["version"] != "v1" {
			t.Fatal("aliased metadata")
		}
		if got, ok := in.EvidenceText("report", ""); !ok || got != "private evidence" {
			t.Fatal("wrong report")
		}
		return eval.Verdict{Status: eval.Pass, Reason: "private verdict"}, nil
	}}
	suite := lifecycleSuite(check, eval.Check{Name: "diagnostic", Evaluate: func(context.Context, eval.Input) (eval.Verdict, error) {
		return eval.Verdict{}, errors.New("private failure")
	}})
	for i := range suite.Cases {
		suite.Cases[i].Task.Metadata = map[string]string{"version": "v1"}
		suite.Cases[i].Task.Input = "private task"
	}
	opts := batch.Options{ID: "base", Variant: "a", Repeats: 1, Parallelism: 1}
	prepare := func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		if s.Round != 1 || s.BatchID != "base" || s.Variant != "a" || s.Task.Metadata["version"] != "v1" {
			t.Fatalf("bad sample: %+v", s)
		}
		s.Task.Metadata["version"] = "changed"
		if s.Task.ID == "first" {
			suite.Cases[1].Task.Metadata["version"] = "changed"
			suite.Cases[1].Required[0] = "changed"
			suite.Cases[1].Checks[0] = eval.Check{}
		}
		run := lifecycleTrace(s.Task.ID)
		run.Metadata = map[string]string{"version": "v1"}
		evidence := []eval.Evidence{{RunID: run.ID, Name: "report", Content: trace.Content{State: trace.Complete, Text: "private evidence"}}}
		return batch.Environment{
			Run: func(context.Context) (trace.Run, error) { return run, nil },
			Collect: func(context.Context, string) ([]eval.Evidence, error) {
				run.Metadata["version"] = "changed"
				return evidence, nil
			},
			Close: func(context.Context) error { evidence[0].Content.Text = "changed"; return nil },
		}, nil
	}
	r, err := batch.Run(context.Background(), suite, opts, prepare)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range r.Samples {
		if s.Status != batch.Completed || s.Outcome != eval.CasePassed || s.Input.Evidence[0].Content.Text != "private evidence" || len(s.Report.Errors) != 1 {
			t.Fatalf("unexpected sample: %+v", s)
		}
	}
	data, err := json.Marshal(r)
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatalf("unsafe batch index: %s %v", data, err)
	}
	for _, round := range []int{0, 2} {
		if _, err := r.Experiment(round); !errors.Is(err, eval.ErrInvalidInput) {
			t.Fatalf("accepted round %d", round)
		}
	}
	original, err := r.Experiment(1)
	if err != nil || original.ID != "base/1" || original.SuiteRevision != suite.Revision || len(original.Reports) != 2 || original.Cases[1].Required[0] != "ok" {
		t.Fatal(original, err)
	}
	first, _ := r.Experiment(1)
	r.Cases[0].Required[0] = "changed"
	r.Samples[0].Report.Results[0].Status = eval.Fail
	first.Cases[1].Required[0] = "changed"
	first.Reports[1].Results[0].Name = "changed"
	first.Reports[1].Errors[0].Name = "changed"
	again, err := r.Experiment(1)
	if err != nil || !reflect.DeepEqual(again, original) || original.Reports[0].Results[0].Status != eval.Pass || original.Cases[0].Required[0] != "ok" || original.Reports[1].Errors[0].Name != "diagnostic" {
		t.Fatalf("shared experiment buffers: %+v, %v", again, err)
	}
}

func TestInvalidBatchKeepsEarlierOutcomes(t *testing.T) {
	for _, kind := range []string{"duplicate run", "wrong evidence", "invalid trace", "missing run"} {
		t.Run(kind, func(t *testing.T) {
			checks, closed, collections := 0, 0, 0
			suite := lifecycleSuite(eval.Check{Name: "ok", Evaluate: func(context.Context, eval.Input) (eval.Verdict, error) {
				checks++
				return eval.Verdict{Status: eval.Pass, Reason: "ok"}, nil
			}})
			suite.Cases = append(suite.Cases, batch.Case{Task: eval.Case{ID: "never"}, Checks: suite.Cases[0].Checks, Required: []string{"ok"}})
			r, err := batch.Run(context.Background(), suite, batch.Options{ID: "b", Variant: "v"}, func(_ context.Context, s batch.Sample) (batch.Environment, error) {
				if s.Task.ID == "never" {
					t.Fatal("scheduled after invalid input")
				}
				env := batch.Environment{
					Run: func(context.Context) (trace.Run, error) {
						run := lifecycleTrace(s.Task.ID)
						if s.Task.ID == "next" {
							switch kind {
							case "duplicate run":
								run.ID = "first"
							case "invalid trace":
								run.Steps = []trace.Step{{RunID: "other"}}
							}
						}
						return run, nil
					},
					Collect: func(context.Context, string) ([]eval.Evidence, error) {
						collections++
						if s.Task.ID == "next" {
							return []eval.Evidence{{Name: "bad", RunID: "other"}}, nil
						}
						return nil, nil
					},
					Close: func(context.Context) error { closed++; return nil },
				}
				if s.Task.ID == "next" && kind == "missing run" {
					env.Run = nil
				}
				return env, nil
			})
			wantCollections := 1
			if kind == "wrong evidence" {
				wantCollections++
			}
			if !errors.Is(err, eval.ErrInvalidInput) || checks != 1 || closed != 2 || collections != wantCollections {
				t.Fatalf("checks=%d closed=%d collections=%d err=%v", checks, closed, collections, err)
			}
			if _, err := r.Experiment(1); !errors.Is(err, eval.ErrInvalidInput) {
				t.Fatal("exported invalid batch")
			}
			if r.Samples[0].Outcome != eval.CasePassed || r.Samples[1].Status != batch.Errored || r.Samples[2].Status != batch.NotStarted {
				t.Fatalf("lost outcomes: %+v", r.Samples)
			}
		})
	}
}
