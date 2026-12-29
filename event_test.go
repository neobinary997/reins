package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func TestEventOrder(t *testing.T) {
	model := reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		return reins.Reply{FinishReason: reins.FinishToolCalls, Attempts: []reins.Attempt{{Model: "demo"}}, Calls: []reins.ToolCall{
			{ID: "a", Name: "write", Arguments: json.RawMessage("{}")},
			{ID: "b", Name: "write", Arguments: json.RawMessage("{}")},
		}}, nil
	}}
	executed := 0
	agent, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		executed++
		return "ok", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var events []reins.Event
	var kinds []reins.EventKind
	opts := reins.RunOptions{Observe: func(_ context.Context, e reins.Event) {
		events = append(events, e)
		kinds = append(kinds, e.Kind)
		if e.Kind == reins.ToolStarting && e.CallID == "b" {
			cancel()
		}
	}}
	result, err := agent.RunWith(ctx, "private", opts)
	want := []reins.EventKind{reins.RunStarted, reins.StepStarted, reins.ModelStarting, reins.AttemptReported, reins.ModelFinished,
		reins.ToolRequested, reins.ToolRequested, reins.ToolStarting, reins.ToolFinished, reins.ToolStarting, reins.ToolFinished, reins.StepFinished, reins.RunFinished}
	if !errors.Is(err, context.Canceled) || executed != 1 || !slices.Equal(kinds, want) {
		t.Fatalf("executions %d, events %v, err %v", executed, kinds, err)
	}
	for _, event := range events {
		if event.RunID != result.Trace.ID || event.RecordID == "" || event.At.IsZero() {
			t.Fatalf("bad event: %+v", event)
		}
	}
	step := result.Trace.Steps[0]
	if events[3].RecordID != step.ModelCall.Attempts[0].ID || events[8].RecordID != step.ToolCalls[0].ID ||
		events[10].Status != trace.Canceled || !step.ToolCalls[1].StartedAt.IsZero() || events[12].StopReason != result.Trace.StopReason {
		t.Fatalf("events and trace disagree: %+v, %+v", events, step)
	}
}

func TestObserverCancelsBeforeModel(t *testing.T) {
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		t.Fatal("model ran after cancellation")
		return reins.Reply{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err := agent.RunWith(ctx, "input", reins.RunOptions{Observe: func(_ context.Context, e reins.Event) {
		if e.Kind == reins.ModelStarting {
			cancel()
		}
	}})
	sum := result.Trace.Summary()
	if !errors.Is(err, context.Canceled) || !result.Trace.Steps[0].ModelCall.StartedAt.IsZero() || sum.Attempts != 0 || sum.ModelCalls != 0 || !sum.Usage.InputComplete {
		t.Fatalf("unexpected model dispatch: %+v, %v", result, err)
	}
}

func TestObserverCannotRewriteAcceptedCalls(t *testing.T) {
	calls := []reins.ToolCall{{ID: "initial", Name: "read", Arguments: json.RawMessage("{}")}}
	model := reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: calls}, nil
	}}
	agent, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		return "ok", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.RunWith(context.Background(), "input", reins.RunOptions{MaxSteps: 1, Observe: func(_ context.Context, e reins.Event) {
		if e.Kind == reins.ModelFinished {
			calls[0].ID = ""
			calls[0].Arguments[0] = 'X'
		}
	}})
	if err != nil || result.Trace.Summary().ToolsStarted != 1 || result.Messages[2].Result.CallID != "initial" {
		t.Fatalf("adapter buffer changed accepted call: %+v, %v", result, err)
	}
}
