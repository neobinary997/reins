package loop_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/internal/testutil"
	"github.com/neobinary997/reins/trace"
)

func TestRunBudget(t *testing.T) {
	models, tools := 0, 0
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		models++
		if len(req.Messages) == 1 {
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
				{ID: "a", Name: "read", Arguments: json.RawMessage("{}")},
				{ID: "b", Name: "read", Arguments: json.RawMessage("{}")},
			}}, nil
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: req.Messages[3].Result.Content}, nil
	}}
	read := reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		tools++
		return "done", nil
	}}
	agent, err := reins.New(model, read)
	if err != nil {
		t.Fatal(err)
	}
	run := func(limit int) (reins.Result, error) {
		return agent.RunWith(context.Background(), "input", reins.RunOptions{MaxSteps: limit})
	}
	if result, err := run(-1); err == nil || result.Trace.ID != "" || models != 0 {
		t.Fatal("invalid budget started a run")
	}
	result, err := run(1)
	if err != nil || models != 1 || tools != 2 || len(result.Messages) != 4 || result.Trace.StopReason != trace.StepLimit || result.Trace.Status != trace.Stopped {
		t.Fatalf("budget did not finish the last batch: %+v, %v", result, err)
	}
	for _, limit := range []int{2, 0} {
		result, err = run(limit)
		if err != nil || result.Output != "done" || result.Trace.StopReason != trace.Completed || len(result.Trace.Steps) != 2 {
			t.Fatalf("lost the final reply: %+v, %v", result, err)
		}
	}
}

func TestConcurrentRunInstructions(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if len(req.Messages) == 1 {
			if req.System != "private "+req.Messages[0].Text {
				t.Error("missing first-turn instructions")
			}
			entered <- struct{}{}
			<-release
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "a", Name: "missing", Arguments: json.RawMessage("{}")}}}, nil
		}
		if len(req.Messages) != 3 || req.System != "private "+req.Messages[0].Text {
			t.Errorf("unexpected second request: %+v", req)
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: req.System}, nil
	}}
	agent, err := reins.New(model)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan reins.Result, 2)
	for _, input := range []string{"a", "b"} {
		go func() {
			result, err := agent.RunWith(context.Background(), input, reins.RunOptions{System: "private " + input})
			if err != nil {
				t.Error(err)
			}
			results <- result
		}()
	}
	<-entered
	<-entered
	close(release)
	for range 2 {
		result := <-results
		if len(result.Messages) != 4 || result.Output != "private "+result.Messages[0].Text {
			t.Fatalf("mixed runs: %+v", result)
		}
		testutil.AssertPrivate(t, result.Trace)
	}
}
