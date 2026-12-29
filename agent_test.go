package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func TestDirectAnswer(t *testing.T) {
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if len(req.Messages) != 1 || req.Messages[0].Role != reins.RoleUser || req.Messages[0].Text != "private input" {
			t.Fatalf("unexpected request: %+v", req)
		}
		req.Messages[0].Text = "mutated"
		return reins.Reply{Text: "private output", FinishReason: reins.FinishStop}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	var previous trace.Run
	for range 2 {
		result, err := agent.Run(context.Background(), "private input")
		if err != nil {
			t.Fatal(err)
		}
		if result.Output != "private output" || len(result.Messages) != 2 || result.Messages[0].Text != "private input" ||
			result.Messages[1].Role != reins.RoleAssistant || result.Messages[1].Text != result.Output {
			t.Fatalf("unexpected result: %+v", result)
		}
		run := result.Trace
		if run.ID == "" || run.ID == previous.ID || run.AgentID == "" || (previous.ID != "" && previous.AgentID != run.AgentID) ||
			run.Version != 1 || run.StopReason != trace.Completed || len(run.Steps) != 1 {
			t.Fatalf("unexpected trace: %+v", run)
		}
		step := run.Steps[0]
		call := step.ModelCall
		if step.Number != 1 || step.RunID != run.ID || call.StepID != step.ID || call.Model != "script" || call.FinishReason != reins.FinishStop {
			t.Fatalf("unexpected step: %+v", step)
		}
		for _, record := range []trace.Record{run.Record, step.Record, call.Record} {
			if record.ID == "" || record.Status != trace.Succeeded || record.StartedAt.IsZero() || record.EndedAt.Before(record.StartedAt) {
				t.Fatalf("incomplete record: %+v", record)
			}
		}
		assertPrivate(t, run)
		previous = run
	}
}

func assertPrivate(t *testing.T, run trace.Run) {
	t.Helper()
	data, err := json.Marshal(run)
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatalf("trace includes sensitive data or is unreadable: %s, %v", data, err)
	}
}

func TestModelFailure(t *testing.T) {
	failure := errors.New("private model error")
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		return reins.Reply{}, failure
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.Run(context.Background(), "private input")
	if !errors.Is(err, failure) || len(result.Messages) != 1 || result.Trace.StopReason != trace.ModelError ||
		len(result.Trace.Steps) != 1 || result.Trace.Steps[0].ModelCall.Status != trace.Failed {
		t.Fatalf("lost failure or partial result: %+v, %v", result, err)
	}
	assertPrivate(t, result.Trace)
}

func TestCancellationDuringGenerate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(ctx context.Context, _ reins.Request) (reins.Reply, error) {
		close(started)
		<-ctx.Done()
		return reins.Reply{}, ctx.Err()
	}})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		<-started
		cancel()
	}()
	result, err := agent.Run(ctx, "input")
	if !errors.Is(err, context.Canceled) || result.Trace.StopReason != trace.ContextCanceled ||
		len(result.Trace.Steps) != 1 || result.Trace.Steps[0].ModelCall.Status != trace.Canceled {
		t.Fatalf("unexpected interrupted run: %+v, %v", result, err)
	}
	result, err = agent.Run(ctx, "input")
	if !errors.Is(err, context.Canceled) || len(result.Trace.Steps) != 0 {
		t.Fatalf("started a step after cancellation: %+v, %v", result, err)
	}
}
