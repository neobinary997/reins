package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/neobinary997/reins"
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
	assertPrivate(t, offline)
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
	assertPrivate(t, result.Trace)
}
