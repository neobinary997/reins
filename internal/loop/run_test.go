package loop_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/internal/testutil"
	"github.com/neobinary997/reins/trace"
)

func TestToolLoop(t *testing.T) {
	var executed []string
	tool := reins.Tool{
		Definition: reins.ToolDefinition{Name: "echo"},
		Execute: func(_ context.Context, args json.RawMessage) (string, error) {
			value := string(args)
			executed = append(executed, value)
			args[0] = 'X'
			return "result: " + value, nil
		},
	}
	want := []string{`"private first"`, `"private second"`}
	calls := []reins.ToolCall{
		{ID: "b", Name: "echo", Arguments: json.RawMessage(want[0])},
		{ID: "a", Name: "echo", Arguments: json.RawMessage(want[1])},
	}
	turn := 0
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		turn++
		if turn == 1 {
			return reins.Reply{Text: "private draft", Calls: calls, FinishReason: reins.FinishToolCalls}, nil
		}
		m := req.Messages
		if turn != 2 || !slices.Equal(executed, want) || len(m) != 4 || m[1].Role != reins.RoleAssistant || m[1].Text != "private draft" || len(m[1].Calls) != 2 {
			t.Fatalf("unexpected conversation: %+v, executed %v", m, executed)
		}
		for i, call := range calls {
			msg := m[i+2]
			if string(m[1].Calls[i].Arguments) != want[i] || msg.Role != reins.RoleTool || msg.Result == nil ||
				msg.Result.CallID != call.ID || msg.Result.Content != "result: "+want[i] || msg.Result.ErrorKind != "" {
				t.Fatalf("wrong call or result at %d: %+v", i, msg)
			}
		}
		m[1].Calls[0].Arguments[0] = 'X'
		m[2].Result.Content = "mutated"
		return reins.Reply{Text: "private final", FinishReason: reins.FinishStop}, nil
	}}, tool)
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.Run(context.Background(), "private input")
	if err != nil {
		t.Fatal(err)
	}
	calls[1].Arguments[0] = 'X'
	if result.Output != "private final" || len(result.Messages) != 5 || result.Messages[2].Result.Content != "result: "+want[0] ||
		string(result.Messages[1].Calls[0].Arguments) != want[0] || string(result.Messages[1].Calls[1].Arguments) != want[1] {
		t.Fatalf("unexpected history: %+v", result)
	}
	steps := result.Trace.Steps
	if result.Trace.StopReason != trace.Completed || len(steps) != 2 || len(steps[0].ToolCalls) != 2 || len(steps[1].ToolCalls) != 0 ||
		steps[1].Number != 2 || steps[1].ID == steps[0].ID || steps[0].ModelCall.FinishReason != reins.FinishToolCalls {
		t.Fatalf("unexpected steps: %+v", steps)
	}
	for i, record := range steps[0].ToolCalls {
		if record.StepID != steps[0].ID || record.CallID != calls[i].ID || record.Name != "echo" || record.Status != trace.Succeeded ||
			record.ResultSource != "tool" || record.RequestedAt.IsZero() || record.StartedAt.Before(record.RequestedAt) || record.EndedAt.Before(record.StartedAt) {
			t.Fatalf("unexpected tool record: %+v", record)
		}
	}
	testutil.AssertPrivate(t, result.Trace)
}

func TestDefaultStepLimit(t *testing.T) {
	executions := 0
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "1", Name: "repeat", Arguments: json.RawMessage("{}")}}}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "repeat"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		executions++
		return "again", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.Run(context.Background(), "input")
	if err != nil || result.Trace.StopReason != trace.StepLimit || len(result.Trace.Steps) != 20 || executions != 20 || len(result.Messages) != 41 {
		t.Fatalf("unexpected stop: %v, %d executions, %+v", err, executions, result.Trace)
	}
}
