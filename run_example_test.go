package reins_test

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func ExampleAgent_RunWith_streaming() {
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if req.OnTextDelta != nil {
			req.OnTextDelta("Hello")
			req.OnTextDelta("!")
		}
		return reins.Reply{Text: "Hello!", FinishReason: reins.FinishStop}, nil
	}}
	agent, err := reins.New(model)
	if err != nil {
		panic(err)
	}
	result, err := agent.RunWith(context.Background(), "Hello", reins.RunOptions{
		OnTextDelta: func(_ context.Context, d reins.TextDelta) {
			fmt.Println("preview", d.Text)
		},
	})
	if err != nil {
		panic(err)
	}
	fmt.Println("final", result.Output)
	// Output:
	// preview Hello
	// preview !
	// final Hello!
}

func ExampleAgent_RunWith() {
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		start := time.Now()
		in, out := int64(10), int64(2)
		reply := reins.Reply{FinishReason: reins.FinishStop}
		last := req.Messages[len(req.Messages)-1]
		if last.Result == nil {
			reply.FinishReason = reins.FinishToolCalls
			reply.Calls = []reins.ToolCall{{ID: "1", Name: "write", Arguments: json.RawMessage("{}")}}
		} else {
			reply.Text = "Write status: " + last.Result.ErrorKind
		}
		reply.Attempts = []reins.Attempt{{
			Provider: "example", Model: "script", StartedAt: start, EndedAt: time.Now(),
			InputTokens: &in, OutputTokens: &out,
		}}
		return reply, nil
	}}
	write := reins.Tool{
		Definition: reins.ToolDefinition{Name: "write"},
		Execute: func(context.Context, json.RawMessage) (string, error) {
			panic("unexpected write")
		},
	}
	agent, err := reins.New(model, write)
	if err != nil {
		panic(err)
	}
	result, err := agent.RunWith(context.Background(), "Update the file.", reins.RunOptions{
		MaxSteps: 2,
		CheckTool: func(_ context.Context, call reins.ToolCall) (bool, error) {
			return call.Name == "read", nil
		},
		Observe: func(_ context.Context, e reins.Event) {
			if e.Kind == reins.ToolFinished {
				fmt.Println(e.Name, e.Status)
			}
		},
		Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
			if item.Kind == reins.FinalOutput {
				return trace.Content{State: trace.Complete, Text: item.Text}
			}
			return trace.Content{}
		},
	})
	if err != nil {
		panic(err)
	}
	summary := result.Trace.Summary()
	fmt.Println(result.Output)
	fmt.Println(result.Trace.StopReason, summary.Steps, summary.ToolsStarted)
	fmt.Println(summary.Usage.InputTokens, summary.Usage.InputComplete)
	// Output:
	// write rejected
	// Write status: rejected
	// completed 2 0
	// 20 true
}

func ExampleRunOptions_parallelTools() {
	opts := reins.RunOptions{ToolParallelism: 2, ParallelTools: []string{"read"}}
	fmt.Println(opts.ToolParallelism, opts.ParallelTools)
	// Output: 2 [read]
}
