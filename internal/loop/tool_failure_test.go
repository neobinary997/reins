package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/internal/testutil"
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
			testutil.AssertPrivate(t, result.Trace)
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
	testutil.AssertPrivate(t, result.Trace)
}

func TestCancellationBetweenToolCalls(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status trace.Status
		kind   string
	}{
		{"completed", nil, trace.Succeeded, ""},
		{"interrupted", context.Canceled, trace.Canceled, "outcome_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started := make(chan struct{})
			model := reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
				return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
					{ID: "a", Name: "write", Arguments: json.RawMessage("{}")},
					{ID: "b", Name: "write", Arguments: json.RawMessage("{}")},
				}}, nil
			}}
			tool := reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(ctx context.Context, _ json.RawMessage) (string, error) {
				close(started)
				<-ctx.Done()
				return "written", tc.err
			}}
			agent, err := reins.New(model, tool)
			if err != nil {
				t.Fatal(err)
			}
			go func() { <-started; cancel() }()
			result, err := agent.Run(ctx, "input")
			if !errors.Is(err, context.Canceled) || result.Trace.StopReason != trace.ContextCanceled || len(result.Messages) != 4 ||
				len(result.Trace.Steps) != 1 || len(result.Trace.Steps[0].ToolCalls) != 2 {
				t.Fatalf("unexpected cancellation: %+v, %v", result, err)
			}
			first, second := result.Messages[2].Result, result.Messages[3].Result
			records := result.Trace.Steps[0].ToolCalls
			if first == nil || first.CallID != "a" || first.ErrorKind != tc.kind || records[0].Status != tc.status || records[0].StartedAt.IsZero() ||
				(tc.err == nil && first.Content != "written") {
				t.Fatalf("lost first outcome: %+v, %+v", first, records[0])
			}
			if second == nil || second.CallID != "b" || second.ErrorKind != "not_executed" || records[1].Status != trace.Canceled ||
				!records[1].StartedAt.IsZero() || records[1].ResultSource != "loop" {
				t.Fatalf("unexpected second outcome: %+v, %+v", second, records[1])
			}
		})
	}
}
