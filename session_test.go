package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/internal/testutil"
	"github.com/neobinary997/reins/trace"
)

func TestSessionHistory(t *testing.T) {
	executions := 0
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		m := req.Messages
		if len(m) == 1 {
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "1", Name: "read", Arguments: json.RawMessage("{}")}}}, nil
		}
		if len(m) != 4 || m[0].Text != "private task" || m[3].Text != "what happened?" || req.System != "" ||
			string(m[1].Calls[0].Arguments) != "{}" || m[2].Result.Content != "private answer" {
			t.Fatalf("unexpected follow-up: %+v", req)
		}
		answer := m[2].Result.Content
		m[2].Result.Content = "changed"
		m[1].Calls[0].Arguments[0] = 'X'
		return reins.Reply{FinishReason: reins.FinishStop, Text: answer}, nil
	}}
	agent, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		executions++
		return "private answer", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	session := agent.NewSession()
	ctx := context.Background()
	first, err := session.RunWith(ctx, "private task", reins.RunOptions{System: "private system", MaxSteps: 1})
	if err != nil || first.Trace.StopReason != trace.StepLimit || len(first.Messages) != 3 {
		t.Fatalf("first: %+v, %v", first, err)
	}
	testutil.AssertPrivate(t, first.Trace)
	first.Messages[1].Calls[0].Arguments[0] = 'X'
	first.Messages[2].Result.Content = "changed"
	snapshot := session.History()
	snapshot[0].RunID = "changed"
	snapshot[0].Messages[0].Text = "changed"
	snapshot[0].Messages[1].Calls[0].Arguments[0] = 'X'
	snapshot[0].Messages[2].Result.Content = "changed"
	second, err := session.RunWith(ctx, "what happened?", reins.RunOptions{Observe: func(_ context.Context, e reins.Event) {
		if len(session.History()) != 1 {
			t.Fatal("partially visible turn")
		}
	}})
	if err != nil || second.Output != "private answer" || len(second.Messages) != 2 || executions != 1 || first.Trace.ID == second.Trace.ID ||
		len(second.Trace.Steps) != 1 || second.Trace.Steps[0].Number != 1 || second.Trace.Summary().ToolCalls != 0 {
		t.Fatalf("second: %+v, %v", second, err)
	}
	testutil.AssertPrivate(t, second.Trace)
	turns := session.History()
	if len(turns) != 2 || turns[0].RunID != first.Trace.ID || turns[1].RunID != second.Trace.ID ||
		turns[0].Messages[2].Result.Content != "private answer" || string(turns[0].Messages[1].Calls[0].Arguments) != "{}" {
		t.Fatalf("corrupt history: %+v", turns)
	}
}

func TestSessionPreflight(t *testing.T) {
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		t.Fatal("unexpected model invocation")
		return reins.Reply{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	session := agent.NewSession()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if result, err := session.Run(ctx, "canceled"); !errors.Is(err, context.Canceled) || result.Trace.ID != "" {
		t.Fatalf("canceled admission: %+v %v", result, err)
	}
	if _, err := session.RunWith(context.Background(), "invalid", reins.RunOptions{MaxSteps: -1}); err == nil {
		t.Fatal("accepted invalid options")
	}
	if _, err := session.RunWith(context.Background(), "invalid", reins.RunOptions{History: []reins.Message{{Role: reins.RoleUser}}}); !errors.Is(err, reins.ErrInvalidHistory) {
		t.Fatal("accepted two history sources")
	}
	if len(session.History()) != 0 {
		t.Fatal("preflight failure changed session")
	}
}
