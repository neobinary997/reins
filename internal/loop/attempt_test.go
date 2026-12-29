package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/internal/testutil"
	"github.com/neobinary997/reins/trace"
)

func TestVisibleRetry(t *testing.T) {
	input, output := int64(10), int64(2)
	models, tools := 0, 0
	model := reins.Model{Name: "requested", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		models++
		var reply reins.Reply
		if models == 1 {
			reply.Attempts = []reins.Attempt{{Provider: "demo", Model: "actual", StartedAt: time.Now(), EndedAt: time.Now(),
				Err: fmt.Errorf("private: %w", context.DeadlineExceeded)}}
		}
		reply.Attempts = append(reply.Attempts, reins.Attempt{Provider: "demo", Model: "actual", StartedAt: time.Now(), EndedAt: time.Now(), InputTokens: &input, OutputTokens: &output})
		if models == 4 {
			reply.FinishReason = reins.FinishStop
			reply.Text = req.Messages[len(req.Messages)-1].Result.Content
			return reply, nil
		}
		reply.FinishReason = reins.FinishToolCalls
		reply.Calls = []reins.ToolCall{{ID: "a", Name: "work", Arguments: json.RawMessage("{}")}}
		if models == 1 {
			reply.Calls = append(reply.Calls, reins.ToolCall{ID: "b", Name: "work", Arguments: json.RawMessage("{}")})
		}
		return reply, nil
	}}
	agent, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "work"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		tools++
		return "done", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.RunWith(context.Background(), "input", reins.RunOptions{MaxSteps: 4})
	if err != nil || result.Output != "done" || result.Trace.StopReason != trace.Completed {
		t.Fatalf("result: %+v, %v", result, err)
	}
	input = 99
	data, err := json.Marshal(result.Trace)
	if err != nil {
		t.Fatal(err)
	}
	var offline trace.Run
	if err := json.Unmarshal(data, &offline); err != nil {
		t.Fatal(err)
	}
	sum := offline.Summary()
	if sum.Steps != 4 || sum.ModelCalls != 4 || sum.Attempts != 5 || sum.ToolCalls != 4 || models != 4 || tools != 4 ||
		sum.Usage != result.Usage || sum.Usage != (trace.Usage{InputTokens: 40, OutputTokens: 8}) {
		t.Fatalf("unexpected totals: %+v", sum)
	}
	call := offline.Steps[0].ModelCall
	first := call.Attempts[0]
	if first.ModelCallID != call.ID || first.Number != 1 || first.Provider != "demo" || first.Model != "actual" || first.Status != trace.Failed ||
		first.ErrorKind != "timeout" || first.StartedAt.IsZero() || first.EndedAt.IsZero() || call.Attempts[1].Number != 2 ||
		call.Attempts[1].Status != trace.Succeeded || call.Attempts[1].ID == first.ID {
		t.Fatalf("lost retry: %+v", call)
	}
	testutil.AssertPrivate(t, offline)
	t.Run("offline evaluation", func(t *testing.T) {
		in := eval.Input{Trace: offline, Case: eval.Case{ID: "retry"}}
		retry := eval.Check{Name: "first retry", Evaluate: func(_ context.Context, input eval.Input) (eval.Verdict, error) {
			attempts := input.Trace.Steps[0].ModelCall.Attempts
			if len(attempts) < 2 {
				return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "missing request attempts"}, nil
			}
			if attempts[0].ErrorKind != "timeout" || attempts[1].Status != trace.Succeeded {
				return eval.Verdict{Status: eval.Fail, Reason: "unexpected request outcomes"}, nil
			}
			return eval.Verdict{Status: eval.Pass, Reason: "timeout recovered after one retry"}, nil
		}}
		for range 2 {
			report, err := eval.Evaluate(context.Background(), in, retry, eval.InputTokenLimit(40))
			if err != nil || report.RunID != result.Trace.ID || report.Summary != sum || len(report.Errors) != 0 ||
				len(report.Results) != 2 || report.Results[0].Status != eval.Pass || report.Results[1].Status != eval.InsufficientEvidence {
				t.Fatalf("evaluation: %+v %v", report, err)
			}
		}
		after, err := json.Marshal(offline)
		if err != nil || string(after) != string(data) || models != 4 || tools != 4 {
			t.Fatalf("evaluation changed the trace or replayed calls: models=%d tools=%d err=%v", models, tools, err)
		}
	})
}

func TestFailedAttemptUsage(t *testing.T) {
	failure := errors.New("private failure")
	n := int64(7)
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		return reins.Reply{Attempts: []reins.Attempt{{Err: failure, InputTokens: &n}}}, failure
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.Run(context.Background(), "input")
	if !errors.Is(err, failure) || result.Trace.Summary().Attempts != 1 || result.Usage != (trace.Usage{InputTokens: 7, InputComplete: true}) {
		t.Fatalf("lost partial usage: %+v, %v", result, err)
	}
	testutil.AssertPrivate(t, result.Trace)
}

func TestAttemptErrorSnapshot(t *testing.T) {
	n := int64(7)
	reports := []reins.Attempt{{Err: context.DeadlineExceeded, InputTokens: &n}, {}}
	agent, err := reins.New(reins.Model{Name: "test", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		return reins.Reply{Attempts: reports, FinishReason: reins.FinishStop, Text: "ok"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.RunWith(context.Background(), "input", reins.RunOptions{Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
		if item.Kind == reins.ModelInput {
			n = 99
			reports[0].Err = nil
			reports[1].Err = errors.New("unrelated")
		}
		return trace.Content{State: trace.Complete, Text: item.Text}
	}})
	if err != nil {
		t.Fatal(err)
	}
	a := result.Trace.Steps[0].ModelCall.Attempts
	if len(a) != 2 || a[0].ErrorKind != "timeout" || a[0].ErrorText != (trace.Content{State: trace.Complete, Text: context.DeadlineExceeded.Error()}) ||
		a[0].InputTokens == nil || *a[0].InputTokens != 7 || a[1].Status != trace.Succeeded || a[1].ErrorText != (trace.Content{State: trace.NotProduced}) {
		t.Fatalf("inconsistent attempts: %+v", a)
	}
}
