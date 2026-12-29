package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func TestInvalidBatchHasNoSideEffects(t *testing.T) {
	first := reins.ToolCall{ID: "first", Name: "write", Arguments: json.RawMessage("{}")}
	for name, reply := range map[string]reins.Reply{
		"duplicate": {FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{first, first}},
		"missing":   {FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{first, {Name: "write"}}},
		"truncated": {FinishReason: "length", Text: "private draft", Calls: []reins.ToolCall{first}},
	} {
		t.Run(name, func(t *testing.T) {
			agent, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
				return reply, nil
			}}, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(context.Context, json.RawMessage) (string, error) {
				t.Fatal("executed a tool in an invalid batch")
				return "", nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			result, err := agent.Run(context.Background(), "input")
			if !errors.Is(err, reins.ErrInvalidResponse) || result.Trace.StopReason != trace.InvalidResponse || len(result.Messages) != 1 ||
				len(result.Trace.Steps) != 1 || len(result.Trace.Steps[0].ToolCalls) != 0 {
				t.Fatalf("unexpected failure: %+v, %v", result, err)
			}
			assertPrivate(t, result.Trace)
		})
	}
}

func TestRecoverableToolFailures(t *testing.T) {
	executions := 0
	want := []string{"unknown_tool", "invalid_arguments", "tool_error"}
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if len(req.Messages) == 1 {
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
				{ID: "missing", Name: "missing", Arguments: json.RawMessage("{}")},
				{ID: "invalid", Name: "read", Arguments: json.RawMessage("{")},
				{ID: "failed", Name: "read", Arguments: json.RawMessage("{}")},
			}}, nil
		}
		if len(req.Messages) != 5 {
			t.Fatalf("unexpected conversation: %+v", req.Messages)
		}
		for i, kind := range want {
			value := req.Messages[i+2].Result
			if value == nil || value.CallID != req.Messages[1].Calls[i].ID || value.ErrorKind != kind {
				t.Fatalf("unexpected error result: %+v", value)
			}
		}
		if req.Messages[4].Result.Content != "file unavailable" {
			t.Fatal("lost model-visible error content")
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: "unable to read"}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		executions++
		return "file unavailable", errors.New("private path")
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.Run(context.Background(), "input")
	if err != nil || executions != 1 || result.Trace.StopReason != trace.Completed || len(result.Trace.Steps) != 2 || len(result.Trace.Steps[0].ToolCalls) != 3 {
		t.Fatalf("unexpected result: %+v, %v", result, err)
	}
	for i, record := range result.Trace.Steps[0].ToolCalls {
		if record.ErrorKind != want[i] || record.Status != trace.Failed || record.StartedAt.IsZero() != (i < 2) {
			t.Fatalf("unexpected tool failure: %+v", record)
		}
	}
	assertPrivate(t, result.Trace)
}
