package eval_test

import (
	"context"
	"errors"
	"testing"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestEvidenceScope(t *testing.T) {
	in := savedInput()
	in.Trace.Steps[0].ID = "step"
	in.Trace.Steps[0].ModelCall.ID = "model"
	in.Trace.Steps[0].ModelCall.Attempts[0].ID = "attempt"
	in.Trace.Steps[0].ToolCalls = []trace.ToolCall{{Record: trace.Record{ID: "tool"}}}
	for _, id := range []string{"", "step", "model", "attempt", "tool"} {
		in.Evidence = append(in.Evidence, eval.Evidence{RunID: in.Trace.ID, RecordID: id, Name: "report", Content: trace.Content{State: trace.Complete, Text: id}})
	}
	if err := in.Validate(); err != nil {
		t.Fatal(err)
	}
	read := func(_ context.Context, snapshot eval.Input) (eval.Verdict, error) {
		for _, id := range []string{"", "step", "model", "attempt", "tool"} {
			if value, ok := snapshot.EvidenceText("report", id); !ok || value != id {
				t.Fatalf("wrong evidence %q: %q %v", id, value, ok)
			}
		}
		if _, ok := snapshot.EvidenceText("absent", ""); ok {
			t.Fatal("missing evidence treated as present")
		}
		snapshot.Evidence[0].Content.Text = "changed"
		return eval.Verdict{Status: eval.Pass, Reason: "matched records"}, nil
	}
	report, err := eval.Evaluate(context.Background(), in, eval.Check{Name: "first", Evaluate: read}, eval.Check{Name: "second", Evaluate: read})
	if err != nil || len(report.Results) != 2 || in.Evidence[0].Content.Text != "" {
		t.Fatalf("evidence changed: %+v %v", report, err)
	}
}

func TestInvalidEvidence(t *testing.T) {
	valid := eval.Evidence{Name: "report", RunID: "run-1"}
	for _, invalid := range []eval.Evidence{
		{Name: "other", RunID: "run-2"}, {Name: "other"}, {Name: "other", RunID: "run-1", RecordID: "absent"}, {RunID: "run-1"}, valid,
	} {
		in := savedInput()
		in.Evidence = []eval.Evidence{valid, invalid}
		if err := in.Validate(); !errors.Is(err, eval.ErrInvalidInput) {
			t.Fatalf("Validate accepted %+v: %v", invalid, err)
		}
		_, err := eval.Evaluate(context.Background(), in, eval.Check{Name: "test", Evaluate: func(context.Context, eval.Input) (eval.Verdict, error) {
			t.Fatal("used ambiguous evidence")
			return eval.Verdict{}, nil
		}})
		if !errors.Is(err, eval.ErrInvalidInput) {
			t.Fatalf("accepted %+v: %v", invalid, err)
		}
	}
}

func TestMissingText(t *testing.T) {
	for _, c := range []trace.Content{
		{}, {State: trace.NotCaptured}, {State: trace.NotProduced},
		{State: trace.Redacted, Text: "filtered"}, {State: trace.Complete, Ref: "not-read", Text: "ignore"},
	} {
		if value, ok := eval.CompleteText(c); ok || value != "" {
			t.Fatalf("unexpected content: %q", value)
		}
	}
}

func TestConflictingRecordLinks(t *testing.T) {
	for _, mode := range []string{"run", "model", "attempt", "tool", "ambiguous"} {
		t.Run(mode, func(t *testing.T) {
			in := savedInput()
			step := &in.Trace.Steps[0]
			step.ID = "step"
			step.ModelCall.ID = "model"
			step.ModelCall.Attempts[0].ID = "attempt"
			step.ToolCalls = []trace.ToolCall{{Record: trace.Record{ID: "tool"}}}
			in.Evidence = []eval.Evidence{{RunID: in.Trace.ID, RecordID: "tool", Name: "proof"}}
			switch mode {
			case "run":
				step.RunID = "other"
			case "model":
				step.ModelCall.StepID = "other"
			case "attempt":
				step.ModelCall.Attempts[0].ModelCallID = "other"
			case "tool":
				step.ToolCalls[0].StepID = "other"
			case "ambiguous":
				step.ToolCalls = append(step.ToolCalls, step.ToolCalls[0])
			}
			_, err := eval.Evaluate(context.Background(), in, eval.Check{Name: "test", Evaluate: func(context.Context, eval.Input) (eval.Verdict, error) {
				t.Fatal("inconsistent trace reached check")
				return eval.Verdict{}, nil
			}})
			if !errors.Is(err, eval.ErrInvalidInput) {
				t.Fatalf("expected invalid input, got %v", err)
			}
		})
	}
}
