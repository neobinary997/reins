package eval_test

import (
	"context"
	"testing"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestBenchmarkSnapshot(t *testing.T) {
	tokens := int64(7)
	in := eval.Input{
		Case: eval.Case{ID: "repair", Metadata: map[string]string{"api": "v1"}},
		Trace: trace.Run{
			Version: 1, Record: trace.Record{ID: "run", Status: trace.Succeeded},
			StopReason: trace.Completed,
			Steps: []trace.Step{{Number: 1, ModelCall: trace.ModelCall{
				Attempts: []trace.Attempt{{InputTokens: &tokens}},
			}}},
		},
		Evidence: []eval.Evidence{{
			RunID: "run", Name: "tests", Content: trace.Content{State: trace.Complete, Text: "passed"},
		}},
	}
	reuse := eval.Check{Name: "reuse", Evaluate: func(_ context.Context, snapshot eval.Input) (eval.Verdict, error) {
		// The caller reuses its buffers while the check also edits its own copy.
		in.Case.Metadata["api"] = "v2"
		in.Evidence[0].Content.Text = "failed"
		tokens = 80
		snapshot.Evidence[0].Content.Text = "local"
		return eval.Verdict{Status: eval.Pass, Reason: "buffers reused"}, nil
	}}
	verify := eval.Check{Name: "verify", Evaluate: func(_ context.Context, snapshot eval.Input) (eval.Verdict, error) {
		text, ok := snapshot.EvidenceText("tests", "")
		if !ok || text != "passed" || snapshot.Case.Metadata["api"] != "v1" {
			t.Errorf("snapshot mismatch: later check saw changed caller data: evidence=%q api=%q", text, snapshot.Case.Metadata["api"])
		}
		*snapshot.Trace.Steps[0].ModelCall.Attempts[0].InputTokens = 91
		return eval.Verdict{Status: eval.Pass, Reason: "checked evidence"}, nil
	}}
	report, err := eval.Evaluate(context.Background(), in, reuse, verify, eval.InputTokenLimit(7))
	if err != nil || len(report.Errors) != 0 || len(report.Results) != 3 {
		t.Fatalf("unexpected report: %+v, err=%v", report, err)
	}
	if report.Summary.Usage.InputTokens != 7 || report.Results[2].Status != eval.Pass {
		t.Errorf("budget check disagreed with original usage: summary=%+v result=%+v", report.Summary.Usage, report.Results[2])
	}
	if tokens != 80 || in.Evidence[0].Content.Text != "failed" {
		t.Errorf("a check's local changes escaped into the caller's buffers")
	}
}
