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

func TestBudgetWithMissingRecords(t *testing.T) {
	const archived = `{"ID":"r","Version":1,"StopReason":"completed","Steps":[
		{"Number":1,"ModelCall":{"FinishReason":"tool_calls","Attempts":[
			{"Number":1,"InputTokens":10,"OutputTokens":1},
			{"Number":2,"InputTokens":2,"OutputTokens":1}]}},
		{"Number":2,"ModelCall":{"FinishReason":"stop","Attempts":[
			{"Number":1,"InputTokens":3,"OutputTokens":1}]}}
	]}`
	for _, tc := range []struct {
		name            string
		edit            func(*trace.Run)
		steps, attempts int
		input           int64
		complete        bool
	}{
		{"intact", func(*trace.Run) {}, 2, 3, 15, true},
		{"unnumbered v1", func(r *trace.Run) {
			for i := range r.Steps {
				r.Steps[i].Number = 0
				for j := range r.Steps[i].ModelCall.Attempts {
					r.Steps[i].ModelCall.Attempts[j].Number = 0
				}
			}
		}, 2, 3, 15, true},
		{"lost first attempt", func(r *trace.Run) {
			c := &r.Steps[0].ModelCall
			c.Attempts = c.Attempts[1:]
		}, 2, 2, 5, false},
		{"attempt gap", func(r *trace.Run) { r.Steps[0].ModelCall.Attempts[1].Number = 3 }, 2, 3, 15, false},
		{"lost first step", func(r *trace.Run) { r.Steps = r.Steps[1:] }, 1, 1, 3, false},
		{"step gap", func(r *trace.Run) { r.Steps[1].Number = 3 }, 2, 3, 15, false},
		{"lost final step", func(r *trace.Run) { r.Steps = r.Steps[:1] }, 1, 2, 12, false},
		{"final output after tools", func(r *trace.Run) {
			r.Steps = r.Steps[:1]
			r.Steps[0].ModelCall.FinishReason = ""
			r.Steps[0].ToolCalls = []trace.ToolCall{{CallID: "a"}}
			r.StopReason = trace.ContextCanceled
			r.Output.State = trace.NotCaptured
		}, 1, 2, 12, false},
		{"step limit after tools", func(r *trace.Run) {
			r.Steps = r.Steps[:1]
			r.StopReason = trace.StepLimit
		}, 1, 2, 12, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var in eval.Input
			if err := json.Unmarshal([]byte(archived), &in.Trace); err != nil {
				t.Fatal(err)
			}
			tc.edit(&in.Trace)
			checkArchivedBudget(t, in.Trace, tc.steps, tc.steps, tc.attempts, tc.input, tc.complete)
		})
	}
}

func TestBudgetWithMissingOutcomes(t *testing.T) {
	// Removing a suffix or the contents of a step leaves no numbering gap.
	inTokens, outTokens := int64(2), int64(1)
	step := func(status, model, attempt trace.Status, finish string) trace.Step {
		return trace.Step{Record: trace.Record{Status: status}, ModelCall: trace.ModelCall{
			Record: trace.Record{Status: model}, FinishReason: finish,
			Attempts: []trace.Attempt{{Record: trace.Record{Status: attempt}, Number: 1, InputTokens: &inTokens, OutputTokens: &outTokens}},
		}}
	}
	tools := step(trace.Succeeded, trace.Succeeded, trace.Succeeded, "tool_calls")
	answer := step(trace.Succeeded, trace.Succeeded, trace.Succeeded, "stop")
	timeout := step(trace.Succeeded, trace.Succeeded, "", "stop")
	timeout.ModelCall.Attempts[0].ErrorKind = "timeout"
	truncated := step(trace.Failed, trace.Failed, trace.Failed, "length")
	truncated.ModelCall.Attempts[0].ErrorKind = "timeout"
	for _, tc := range []struct {
		name     string
		stop     trace.StopReason
		steps    []trace.Step
		calls    int
		complete bool
	}{
		{"lost successful retry", trace.Completed, []trace.Step{step(trace.Succeeded, trace.Succeeded, trace.Failed, "tool_calls"), answer}, 2, false},
		{"only timeout kind survives", trace.Completed, []trace.Step{timeout}, 1, false},
		{"lost retry before truncated reply", trace.InvalidResponse, []trace.Step{truncated}, 1, false},
		{"truncated reply after successful request", trace.InvalidResponse, []trace.Step{step(trace.Failed, trace.Failed, trace.Succeeded, "length")}, 1, true},
		{"failed request without reply", trace.InvalidResponse, []trace.Step{step(trace.Failed, trace.Failed, trace.Failed, "")}, 1, true},
		{"lost retry after cancellation", trace.Completed, []trace.Step{step(trace.Succeeded, trace.Succeeded, trace.Canceled, "stop")}, 1, false},
		{"lost model error", trace.ModelError, []trace.Step{tools}, 1, false},
		{"lost invalid response", trace.InvalidResponse, []trace.Step{tools}, 1, false},
		{"lost check error", trace.CheckError, []trace.Step{tools}, 1, false},
		{"lost step contents", trace.Completed, []trace.Step{{Record: trace.Record{Status: trace.Succeeded}}, answer}, 1, false},
		{"lost intermediate call", trace.Completed, []trace.Step{{}, answer}, 1, false},
		{"lost terminal call", trace.ModelError, []trace.Step{tools, {Record: trace.Record{Status: trace.Failed}}}, 1, false},
		{"model failed", trace.ModelError, []trace.Step{step(trace.Failed, trace.Failed, trace.Failed, "")}, 1, true},
		{"model error with partial reply", trace.ModelError, []trace.Step{step(trace.Failed, trace.Failed, trace.Failed, "length")}, 1, true},
		{"invalid tool batch", trace.InvalidResponse, []trace.Step{step(trace.Failed, trace.Failed, trace.Succeeded, "tool_calls")}, 1, true},
		{"check failed", trace.CheckError, []trace.Step{step(trace.Failed, trace.Succeeded, trace.Succeeded, "tool_calls")}, 1, true},
		{"canceled before dispatch", trace.ContextCanceled, []trace.Step{tools, {Record: trace.Record{Status: trace.Canceled}}}, 1, true},
		{"step limit", trace.StepLimit, []trace.Step{tools}, 1, true},
		{"legacy statuses omitted", trace.Completed, []trace.Step{step("", "", "", "")}, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := trace.Run{Version: 1, Record: trace.Record{ID: "r"}, StopReason: tc.stop, Steps: tc.steps}
			for i := range r.Steps {
				r.Steps[i].Number = i + 1
			}
			checkArchivedBudget(t, r, len(tc.steps), tc.calls, tc.calls, int64(tc.calls)*inTokens, tc.complete)
		})
	}
}

// Both fixtures record one output token per visible attempt.
func checkArchivedBudget(t *testing.T, r trace.Run, steps, calls, attempts int, input int64, complete bool) {
	t.Helper()
	want := eval.InsufficientEvidence
	if complete {
		want = eval.Pass
	}
	for i, status := range []eval.Status{want, eval.Fail} {
		limit := input - int64(i)
		report, err := eval.Evaluate(context.Background(), eval.Input{Trace: r}, eval.InputTokenLimit(limit))
		s := report.Summary
		if err != nil || len(report.Results) != 1 || report.Results[0].Status != status ||
			s.Steps != steps || s.ModelCalls != calls || s.Attempts != attempts ||
			s.Usage.InputTokens != input || s.Usage.OutputTokens != int64(attempts) ||
			s.Usage.InputComplete != complete || s.Usage.OutputComplete != complete {
			t.Fatalf("limit %d, want %s: %+v, %v", limit, status, report, err)
		}
	}
}

func TestTokenBudgetMissingFinalBatch(t *testing.T) {
	n, one := int64(49), int64(1)
	for _, reason := range []trace.StopReason{trace.TokenLimit, trace.UsageUnknown} {
		r := trace.Run{Record: trace.Record{ID: "r", Status: trace.Stopped}, Version: 1, MaxTokens: 100, StopReason: reason}
		for i := 1; i <= 2; i++ {
			r.Steps = append(r.Steps, trace.Step{Number: i, Record: trace.Record{Status: trace.Succeeded}, ModelCall: trace.ModelCall{
				FinishReason: "tool_calls", Attempts: []trace.Attempt{{InputTokens: &n, OutputTokens: &one}},
			}, ToolCalls: []trace.ToolCall{{Record: trace.Record{Status: trace.Succeeded}}}})
		}
		if reason == trace.UsageUnknown {
			r.Steps[1].ModelCall.Attempts[0].OutputTokens = nil
		}
		if u := r.Summary().Usage; !u.InputComplete || u.InputTokens != 98 || u.OutputComplete != (reason == trace.TokenLimit) {
			t.Fatalf("%s: %+v", reason, u)
		}
		r.Steps = r.Steps[:1]
		checkArchivedBudget(t, r, 1, 1, 1, 49, false)
	}
}
