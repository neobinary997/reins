package eval_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func savedInput() eval.Input {
	n := int64(12)
	return eval.Input{
		Case: eval.Case{ID: "csv", Input: "private task", Metadata: map[string]string{"api": "v1"}},
		Trace: trace.Run{
			Record:  trace.Record{ID: "run-1", Status: trace.Succeeded},
			Version: 1, StopReason: trace.Completed,
			Metadata: map[string]string{"model": "script"},
			Steps: []trace.Step{{Number: 1, ModelCall: trace.ModelCall{
				Attempts: []trace.Attempt{{InputTokens: &n}},
			}}},
		},
	}
}

func TestIndependentVerdicts(t *testing.T) {
	in := savedInput()
	failure := errors.New("private parser error")
	checks := []eval.Check{
		{Name: "compatibility", Evaluate: func(_ context.Context, snapshot eval.Input) (eval.Verdict, error) {
			snapshot.Case.Metadata["api"] = "changed"
			snapshot.Trace.Metadata["model"] = "changed"
			*snapshot.Trace.Steps[0].ModelCall.Attempts[0].InputTokens = 99
			return eval.Verdict{Status: eval.Fail, Reason: "public API changed"}, nil
		}},
		{Name: "parser", Evaluate: func(context.Context, eval.Input) (eval.Verdict, error) {
			return eval.Verdict{Status: eval.Pass, Reason: "ignore this"}, failure
		}},
		{Name: "context", Evaluate: func(_ context.Context, snapshot eval.Input) (eval.Verdict, error) {
			if !reflect.DeepEqual(snapshot, savedInput()) {
				t.Fatal("shared input between checks")
			}
			return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "model input unavailable"}, nil
		}},
		{Name: "steps", Evaluate: func(_ context.Context, snapshot eval.Input) (eval.Verdict, error) {
			if len(snapshot.Trace.Steps) != 1 {
				t.Fatal("unexpected steps")
			}
			return eval.Verdict{Status: eval.Pass, Reason: "one step"}, nil
		}},
	}
	report, err := eval.Evaluate(context.Background(), in, checks...)
	if err != nil {
		t.Fatal(err)
	}
	if report.RunID != "run-1" || report.CaseID != "csv" || report.Summary != in.Trace.Summary() || len(report.Results) != 3 ||
		report.Results[0].Status != eval.Fail || report.Results[1].Status != eval.InsufficientEvidence || report.Results[2].Status != eval.Pass ||
		report.Results[2].Name != "steps" || report.Results[2].Reason != "one step" {
		t.Fatalf("unexpected verdicts: %+v", report)
	}
	if len(report.Errors) != 1 || report.Errors[0].Name != "parser" || !errors.Is(report.Errors[0].Err, failure) {
		t.Fatalf("lost evaluator error: %+v", report.Errors)
	}
	data, err := json.Marshal(report)
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatalf("leaked input or error: %s %v", data, err)
	}
	if !reflect.DeepEqual(in, savedInput()) {
		t.Fatal("changed source input")
	}
}

func TestInvalidChecks(t *testing.T) {
	check := eval.Check{Name: "first", Evaluate: func(context.Context, eval.Input) (eval.Verdict, error) {
		t.Fatal("check ran before validation")
		return eval.Verdict{}, nil
	}}
	for _, invalid := range []eval.Check{check, {Name: "nil"}, {Name: " ", Evaluate: check.Evaluate}} {
		if _, err := eval.Evaluate(context.Background(), savedInput(), check, invalid); !errors.Is(err, eval.ErrInvalidInput) {
			t.Fatalf("accepted invalid check: %v", err)
		}
	}
	for _, run := range []trace.Run{{Version: 1}, {Version: 2, Record: trace.Record{ID: "future"}}} {
		if _, err := eval.Evaluate(context.Background(), eval.Input{Trace: run}, check); !errors.Is(err, eval.ErrInvalidInput) {
			t.Fatalf("accepted invalid trace: %v", err)
		}
	}
}

func TestInvalidVerdicts(t *testing.T) {
	for _, v := range []eval.Verdict{{Status: eval.Fail, Reason: " "}, {Status: "unknown", Reason: "invalid"}} {
		report, err := eval.Evaluate(context.Background(), savedInput(), eval.Check{Name: "broken", Evaluate: func(context.Context, eval.Input) (eval.Verdict, error) {
			return v, nil
		}})
		if err != nil || len(report.Errors) != 1 || len(report.Results) != 0 {
			t.Fatalf("accepted invalid verdict: %+v %v", report, err)
		}
	}
}

func TestCancelEvaluation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	go func() { <-started; cancel() }()
	before := eval.Check{Name: "before", Evaluate: func(context.Context, eval.Input) (eval.Verdict, error) {
		return eval.Verdict{Status: eval.Pass, Reason: "available"}, nil
	}}
	during := eval.Check{Name: "during", Evaluate: func(ctx context.Context, _ eval.Input) (eval.Verdict, error) {
		close(started)
		<-ctx.Done()
		return eval.Verdict{}, ctx.Err()
	}}
	after := eval.Check{Name: "after", Evaluate: func(context.Context, eval.Input) (eval.Verdict, error) {
		t.Fatal("started a canceled check")
		return eval.Verdict{}, nil
	}}
	report, err := eval.Evaluate(ctx, savedInput(), before, during, after)
	if !errors.Is(err, context.Canceled) || len(report.Results) != 1 || report.Results[0].Name != "before" || len(report.Errors) != 0 {
		t.Fatalf("partial report: %+v %v", report, err)
	}
	if _, err := eval.Evaluate(ctx, savedInput(), after); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled: %v", err)
	}
}

func TestPanickingCheck(t *testing.T) {
	broken := eval.Check{Name: "broken", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
		in.Trace.Steps[0].Number = 99
		panic("private data")
	}}
	next := eval.Check{Name: "next", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
		if in.Trace.Steps[0].Number != 1 {
			t.Fatal("mutated snapshot escaped")
		}
		return eval.Verdict{Status: eval.Pass, Reason: "valid step number"}, nil
	}}
	report, err := eval.Evaluate(context.Background(), savedInput(), broken, next)
	if err != nil || len(report.Errors) != 1 || !errors.Is(report.Errors[0].Err, eval.ErrCheckPanic) ||
		len(report.Results) != 1 || report.Results[0].Name != "next" {
		t.Fatalf("panic was not isolated: %+v %v", report, err)
	}
}

func TestStableEvaluationSnapshot(t *testing.T) {
	in := savedInput()
	in.Evidence = []eval.Evidence{{RunID: in.Trace.ID, Name: "report", Content: trace.Content{State: trace.Complete, Text: "original"}}}
	change := eval.Check{Name: "change caller data", Evaluate: func(context.Context, eval.Input) (eval.Verdict, error) {
		*in.Trace.Steps[0].ModelCall.Attempts[0].InputTokens = 100
		in.Evidence[0].Content.Text = "different"
		return eval.Verdict{Status: eval.Pass, Reason: "caller reused buffers"}, nil
	}}
	read := eval.Check{Name: "read snapshot", Evaluate: func(_ context.Context, snapshot eval.Input) (eval.Verdict, error) {
		text, ok := snapshot.EvidenceText("report", "")
		if !ok || text != "original" || snapshot.Trace.Summary().Usage.InputTokens != 12 {
			t.Fatal("callback changed the evaluation baseline")
		}
		return eval.Verdict{Status: eval.Pass, Reason: "consistent inputs"}, nil
	}}
	if _, err := eval.Evaluate(context.Background(), in, change, read); err != nil {
		t.Fatal(err)
	}
}
