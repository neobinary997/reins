package eval_test

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestOutputEquals(t *testing.T) {
	for _, tc := range []struct {
		output trace.Content
		want   string
		status eval.Status
	}{
		{trace.Content{State: trace.Complete}, "", eval.Pass},
		{trace.Content{State: trace.Complete, Text: "private actual"}, "private expected", eval.Fail},
		{trace.Content{State: trace.Redacted, Text: "filtered"}, "filtered", eval.InsufficientEvidence},
		{trace.Content{State: trace.NotCaptured}, "", eval.InsufficientEvidence},
		{trace.Content{State: trace.Complete, Ref: "private ref"}, "", eval.InsufficientEvidence},
	} {
		in := savedInput()
		in.Trace.Output = tc.output
		report, err := eval.Evaluate(context.Background(), in, eval.OutputEquals(tc.want))
		if err != nil || len(report.Results) != 1 || report.Results[0].Status != tc.status || strings.Contains(report.Results[0].Reason, "private") {
			t.Fatalf("output verdict: %+v %v", report, err)
		}
	}
}

func TestInputTokenLimit(t *testing.T) {
	for _, tc := range []struct {
		limit   int64
		missing bool
		status  eval.Status
	}{
		{12, false, eval.Pass}, {11, false, eval.Fail}, {12, true, eval.InsufficientEvidence}, {11, true, eval.Fail},
	} {
		in := savedInput()
		call := &in.Trace.Steps[0].ModelCall
		if tc.missing {
			call.Attempts = append(call.Attempts, trace.Attempt{})
		}
		report, err := eval.Evaluate(context.Background(), in, eval.InputTokenLimit(tc.limit))
		if err != nil || len(report.Results) != 1 || report.Results[0].Status != tc.status {
			t.Fatalf("budget verdict: %+v %v", report, err)
		}
	}
	report, err := eval.Evaluate(context.Background(), savedInput(), eval.InputTokenLimit(-1))
	if err != nil || len(report.Errors) != 1 || len(report.Results) != 0 {
		t.Fatalf("invalid budget: %+v %v", report, err)
	}
}

func TestHistoricalTrace(t *testing.T) {
	var run trace.Run
	if err := json.Unmarshal([]byte(`{"Version":1,"ID":"old","StopReason":"completed","Steps":[{"ModelCall":{"ID":"model","Status":"succeeded"}}]}`), &run); err != nil {
		t.Fatal(err)
	}
	report, err := eval.Evaluate(context.Background(), eval.Input{Trace: run}, eval.OutputEquals(""), eval.InputTokenLimit(0))
	if err != nil || len(report.Results) != 2 || report.Summary.ModelCalls != 1 || report.Summary.Attempts != 0 {
		t.Fatalf("old trace: %+v %v", report, err)
	}
	for _, result := range report.Results {
		if result.Status != eval.InsufficientEvidence {
			t.Fatalf("invented evidence: %+v", result)
		}
	}
}

func TestTokenBudgetOverflow(t *testing.T) {
	in := savedInput()
	max := int64(math.MaxInt64)
	call := &in.Trace.Steps[0].ModelCall
	call.Attempts = append(call.Attempts, trace.Attempt{InputTokens: &max})
	report, err := eval.Evaluate(context.Background(), in, eval.InputTokenLimit(max))
	if err != nil || len(report.Results) != 1 || report.Results[0].Status != eval.Fail {
		t.Fatalf("overflow must exceed the largest budget: %+v %v", report, err)
	}
}

func TestBudgetWithPartialModelEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, step string
		called     bool
	}{
		{"reply", `{"ModelCall":{"Reply":{"State":"complete","Text":"done"}}}`, true},
		{"input", `{"ModelCall":{"Input":{"State":"not_captured"}}}`, true},
		{"tool", `{"ToolCalls":[{"CallID":"x","Name":"read"}]}`, true},
		{"canceled with reply", `{"ModelCall":{"Status":"canceled","Reply":{"State":"redacted"}}}`, true},
		{"canceled before start", `{"ModelCall":{"ID":"m","Status":"canceled","Input":{"State":"not_produced"}}}`, false},
		{"empty", `{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var run trace.Run
			if err := json.Unmarshal([]byte(`{"ID":"r","Version":1,"Steps":[`+tc.step+`]}`), &run); err != nil {
				t.Fatal(err)
			}
			report, err := eval.Evaluate(context.Background(), eval.Input{Trace: run}, eval.InputTokenLimit(0))
			want, calls := eval.Pass, 0
			if tc.called {
				want, calls = eval.InsufficientEvidence, 1
			}
			s := report.Summary
			if err != nil || len(report.Results) != 1 || report.Results[0].Status != want ||
				s.ModelCalls != calls || s.Attempts != 0 || s.Usage.InputComplete == tc.called || s.Usage.OutputComplete == tc.called {
				t.Fatalf("budget with partial evidence: %+v, %v", report, err)
			}
			if tc.called {
				n := int64(1)
				run.Steps = append(run.Steps, trace.Step{ModelCall: trace.ModelCall{Attempts: []trace.Attempt{{InputTokens: &n}}}})
				report, err = eval.Evaluate(context.Background(), eval.Input{Trace: run}, eval.InputTokenLimit(0))
				if err != nil || len(report.Results) != 1 || report.Results[0].Status != eval.Fail {
					t.Fatalf("known subtotal must still fail: %+v, %v", report, err)
				}
			}
		})
	}
}

func TestBudgetWithoutStepRecords(t *testing.T) {
	for _, raw := range []string{
		`{"ID":"r","Version":1,"StopReason":"completed"}`,
		`{"ID":"r","Version":1,"StopReason":"context_canceled","Output":{"State":"complete","Text":"done"}}`,
		`{"ID":"r","Version":1,"StopReason":"step_limit"}`,
	} {
		var tr trace.Run
		if err := json.Unmarshal([]byte(raw), &tr); err != nil {
			t.Fatal(err)
		}
		report, err := eval.Evaluate(context.Background(), eval.Input{Trace: tr}, eval.InputTokenLimit(0))
		s := report.Summary
		if err != nil || s.ModelCalls != 0 || s.Attempts != 0 || s.Usage.InputComplete || s.Usage.OutputComplete ||
			len(report.Results) != 1 || report.Results[0].Status != eval.InsufficientEvidence {
			t.Fatalf("missing steps in %s: %+v, %v", raw, report, err)
		}
	}
}
