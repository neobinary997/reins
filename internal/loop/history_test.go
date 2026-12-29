package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/internal/testutil"
)

func TestHistorySnapshot(t *testing.T) {
	history := []reins.Message{
		{Role: reins.RoleUser, Text: "private question"},
		{Role: reins.RoleAssistant, Calls: []reins.ToolCall{{ID: "a", Name: "read", Arguments: json.RawMessage("{}")}, {ID: "b", Name: "read", Arguments: json.RawMessage("{}")}}},
		{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "b", Content: "private b"}},
		{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "a", Content: "private a"}},
	}
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		m := req.Messages
		if len(m) != 5 || m[4].Text != "again" || m[0].Text != "private question" || m[3].Result.Content != "private a" {
			t.Fatalf("wrong snapshot: %+v", m)
		}
		m[1].Calls[0].Arguments[0] = 'X'
		m[2].Result.Content = "mutated"
		return reins.Reply{FinishReason: reins.FinishStop, Text: m[3].Result.Content}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.RunWith(context.Background(), "again", reins.RunOptions{History: history, Observe: func(_ context.Context, e reins.Event) {
		if e.Kind == reins.RunStarted {
			history[0].Text = "changed"
			history[3].Result.Content = "changed"
		}
	}})
	if err != nil || result.Output != "private a" || len(result.Messages) != 2 || result.Messages[0].Text != "again" {
		t.Fatalf("unexpected delta: %+v, %v", result, err)
	}
	if string(history[1].Calls[0].Arguments) != "{}" || history[2].Result.Content != "private b" {
		t.Fatal("model changed caller history")
	}
	testutil.AssertPrivate(t, result.Trace)
}

func TestInvalidHistoryBeforeRun(t *testing.T) {
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		t.Fatal("model called")
		return reins.Reply{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	ask := reins.Message{Role: reins.RoleAssistant, Calls: []reins.ToolCall{{ID: "a"}}}
	answer := reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "a"}}
	for name, messages := range map[string][]reins.Message{
		"missing": {ask}, "orphan": {answer}, "duplicate result": {ask, answer, answer},
		"interrupted":  {ask, {Role: reins.RoleUser}, answer},
		"wrong id":     {ask, {Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "b"}}},
		"duplicate id": {{Role: reins.RoleAssistant, Calls: []reins.ToolCall{{ID: "a"}, {ID: "a"}}}, answer},
		"missing id":   {{Role: reins.RoleAssistant, Calls: []reins.ToolCall{{}}}},
		"unknown role": {{Role: "system"}}, "nil result": {ask, {Role: reins.RoleTool}},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := agent.RunWith(context.Background(), "input", reins.RunOptions{History: messages, Observe: func(context.Context, reins.Event) { t.Fatal("unexpected event") }})
			if !errors.Is(err, reins.ErrInvalidHistory) || result.Trace.ID != "" || len(result.Messages) > 0 {
				t.Fatalf("accepted history: %+v %v", result, err)
			}
		})
	}
}
