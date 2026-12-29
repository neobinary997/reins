package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func TestTextDeltaOrderAndScope(t *testing.T) {
	var events []string
	var deltas []reins.TextDelta
	var retained func(string)
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(ctx context.Context, req reins.Request) (reins.Reply, error) {
		data, err := json.Marshal(req)
		if err != nil || strings.Contains(string(data), "OnTextDelta") {
			t.Fatalf("callback changed request JSON: %s, %v", data, err)
		}
		if req.Messages[0].Text == "default" {
			if req.OnTextDelta != nil {
				t.Fatal("streaming enabled by default")
			}
		} else {
			retained = req.OnTextDelta
			req.OnTextDelta("")
			req.OnTextDelta("private")
			req.OnTextDelta(" text")
			if len(deltas) != 2 {
				t.Fatalf("expected synchronous delivery, got %v", deltas)
			}
		}
		return reins.Reply{Text: "private text", FinishReason: reins.FinishStop, Attempts: []reins.Attempt{{}}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	result, err := agent.RunWith(ctx, "stream", reins.RunOptions{
		Observe: func(_ context.Context, e reins.Event) {
			events = append(events, string(e.Kind))
		},
		OnTextDelta: func(_ context.Context, d reins.TextDelta) {
			deltas = append(deltas, d)
			events = append(events, d.Text)
		},
		Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
			if item.Kind == reins.ModelInput {
				return trace.Content{State: trace.Complete, Text: item.Text}
			}
			return trace.Content{}
		},
	})
	if err != nil || result.Output != "private text" || len(result.Messages) != 2 {
		t.Fatalf("unexpected result: %+v, %v", result, err)
	}
	retained("late")
	step := result.Trace.Steps[0]
	if !slices.Equal(deltas, []reins.TextDelta{
		{RunID: result.Trace.ID, StepID: step.ID, Text: "private"},
		{RunID: result.Trace.ID, StepID: step.ID, Text: " text"},
	}) {
		t.Fatalf("deltas = %+v", deltas)
	}
	if !slices.Equal(events, []string{string(reins.RunStarted), string(reins.StepStarted), string(reins.ModelStarting),
		"private", " text", string(reins.AttemptReported), string(reins.ModelFinished), string(reins.StepFinished), string(reins.RunFinished)}) {
		t.Fatalf("order = %q", events)
	}
	data, err := json.Marshal(result.Trace)
	if err != nil || strings.Contains(string(data), "private") || !strings.Contains(step.ModelCall.Input.Text, "stream") {
		t.Fatalf("unexpected capture: %s, %v", data, err)
	}
	if _, err := agent.Run(ctx, "default"); err != nil {
		t.Fatal(err)
	}
}

func TestTextDeltaFallback(t *testing.T) {
	for _, tc := range []struct {
		reason string
		want   []string
		err    error
	}{
		{reins.FinishStop, []string{"answer"}, nil},
		{reins.FinishLength, nil, reins.ErrInvalidResponse},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			agent, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
				return reins.Reply{Text: "answer", FinishReason: tc.reason}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			_, err = agent.RunWith(context.Background(), "input", reins.RunOptions{
				OnTextDelta: func(_ context.Context, d reins.TextDelta) { got = append(got, d.Text) },
			})
			if !errors.Is(err, tc.err) || !slices.Equal(got, tc.want) {
				t.Fatalf("deltas = %q, error = %v", got, err)
			}
		})
	}
}
