package reins_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/neobinary997/reins"
)

func ExampleAgent_Resume() {
	dir, err := os.MkdirTemp("", "reins-checkpoints-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	opts := reins.RunOptions{
		Checkpoints: reins.FileCheckpoints{Dir: dir},
		CheckTool: func(context.Context, reins.ToolCall) (bool, error) {
			return false, reins.ErrApprovalRequired
		},
	}
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if last := req.Messages[len(req.Messages)-1]; last.Result != nil {
			return reins.Reply{Text: last.Result.Content, FinishReason: reins.FinishStop}, nil
		}
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
			{ID: "1", Name: "publish", Arguments: json.RawMessage(`{"draft":42}`)},
		}}, nil
	}}
	tool := reins.Tool{Definition: reins.ToolDefinition{Name: "publish"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		return "published", nil
	}}
	ctx := context.Background()
	agent, err := reins.New(model, tool)
	if err != nil {
		panic(err)
	}
	first, err := agent.RunWith(ctx, "Publish the draft.", opts)
	if err != nil {
		panic(err)
	}
	id := first.Pause.ID
	// A new process needs the store, the ID and the same application definition.
	pending, err := reins.InspectCheckpoint(ctx, opts.Checkpoints, id)
	if err != nil {
		panic(err)
	}
	fmt.Println(first.Trace.StopReason, pending.Call.Name, string(pending.Call.Arguments))
	restarted, err := reins.New(model, tool)
	if err != nil {
		panic(err)
	}
	// The application has obtained approval for this exact checkpoint.
	result, err := restarted.Resume(ctx, id, reins.Approve, opts)
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Trace.ID == first.Trace.ID, result.Output)
	// Output:
	// awaiting_approval publish {"draft":42}
	// true published
}

func ExampleSession_Resume_cancel() {
	dir, err := os.MkdirTemp("", "reins-cancel-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	ctx := context.Background()
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "1", Name: "reserve", Arguments: json.RawMessage("{}")}}}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "reserve"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		panic("unexpected reservation")
	}})
	if err != nil {
		panic(err)
	}
	opts := reins.RunOptions{Checkpoints: reins.FileCheckpoints{Dir: dir}, CheckTool: func(context.Context, reins.ToolCall) (bool, error) { return false, reins.ErrApprovalRequired }}
	session := agent.NewSession()
	wait, err := session.RunWith(ctx, "Reserve", opts)
	if err != nil {
		panic(err)
	}
	done, err := session.Resume(ctx, wait.Pause.ID, reins.Cancel, opts)
	if err != nil {
		panic(err)
	}
	fmt.Println(done.Trace.Status, done.Messages[2].Result.ErrorKind, len(session.History()))
	// Output: canceled not_executed 1
}
