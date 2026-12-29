package reins_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/neobinary997/reins"
)

func TestToolDefinitions(t *testing.T) {
	tool := reins.Tool{
		Definition: reins.ToolDefinition{Name: "lookup", Parameters: json.RawMessage("{}")},
		Execute: func(context.Context, json.RawMessage) (string, error) {
			t.Fatal("unexpected call")
			return "", nil
		},
	}
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if len(req.Tools) != 1 || req.Tools[0].Name != "lookup" || string(req.Tools[0].Parameters) != "{}" {
			t.Fatalf("unexpected tools: %+v", req.Tools)
		}
		req.Tools[0].Parameters[0] = 'X'
		return reins.Reply{Text: "done", FinishReason: reins.FinishStop}, nil
	}}
	if _, err := reins.New(model, tool, tool); err == nil {
		t.Fatal("accepted duplicate tool names")
	}
	agent, err := reins.New(model, tool)
	if err != nil {
		t.Fatal(err)
	}
	tool.Definition.Parameters[0] = 'X'
	if _, err := reins.New(model, tool); err == nil {
		t.Fatal("accepted invalid parameters JSON")
	}
	for range 2 {
		if _, err := agent.Run(context.Background(), "input"); err != nil {
			t.Fatal(err)
		}
	}
}
