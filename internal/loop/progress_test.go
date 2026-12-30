package loop

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/neobinary997/reins/model"
	"github.com/neobinary997/reins/trace"
)

func TestToolOutcomeBeforeProgressCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Simulate cancellation while waiting for an unrelated progress callback.
	x := Execution{Tools: map[string]Execute{"read": func(context.Context, json.RawMessage) (string, error) { return "known failure", errors.New("failed") }},
		ToolContext: func(ctx context.Context, _ string, _ model.ToolCall) (context.Context, func()) { return ctx, cancel }}
	step := trace.Step{}
	reason, err := x.executeBatch(ctx, []model.ToolCall{{ID: "one", Name: "read", Arguments: json.RawMessage("{}")}}, &step)
	got := x.Messages[0].Result
	if reason != trace.ContextCanceled || !errors.Is(err, context.Canceled) || got.ErrorKind != "tool_error" || got.Content != "known failure" {
		t.Fatalf("reason=%s err=%v result=%+v", reason, err, got)
	}
}
