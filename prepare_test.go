package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
	"strings"
	"testing"
)

func ExampleRunOptions_prepareMessages() {
	a, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		return reins.Reply{FinishReason: reins.FinishStop, Text: req.Messages[0].Text}, nil
	}})
	if err != nil {
		panic(err)
	}
	s := a.NewSession()
	ctx := context.Background()
	if _, err := s.Run(ctx, "private long history"); err != nil {
		panic(err)
	}
	next, err := s.RunWith(ctx, "current question", reins.RunOptions{PrepareMessages: func(_ context.Context, req reins.Request) ([]reins.Message, error) {
		return req.Messages[len(req.Messages)-1:], nil
	}})
	if err != nil {
		panic(err)
	}
	fmt.Println(next.Output, s.History()[0].Messages[0].Text)
	// Output: current question private long history
}

func TestPrepareMessagesFailure(t *testing.T) {
	failure := errors.New("private error")
	for _, mode := range []string{"error", "cancel", "broken pair"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
				t.Fatal("model started")
				return reins.Reply{}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			want := failure
			reason := trace.PreparationError
			s := a.NewSession()
			r, err := s.RunWith(ctx, "input", reins.RunOptions{PrepareMessages: func(_ context.Context, req reins.Request) ([]reins.Message, error) {
				switch mode {
				case "cancel":
					cancel()
					reason = trace.ContextCanceled
					want = context.Canceled
					return req.Messages, nil
				case "broken pair":
					want = reins.ErrInvalidHistory
					return append(req.Messages, reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "missing"}}), nil
				}
				return nil, failure
			}})
			if !errors.Is(err, want) || r.Trace.StopReason != reason || r.Trace.Summary().ModelCalls != 0 || len(r.Trace.Steps) != 0 || len(s.History()) != 1 {
				t.Fatalf("result %+v err %v", r, err)
			}
		})
	}
}

func TestPrepareMessagesResume(t *testing.T) {
	ctx := context.Background()
	var q reins.Steering
	var retained []reins.Message
	var captured string
	prepared, calls := 0, 0
	a, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		calls++
		if calls == 1 {
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "a", Name: "read", Arguments: json.RawMessage("{}")}}}, nil
		}
		m := req.Messages
		if len(m) != 4 || m[2].Result.Content != "summary" || m[3].Text != "tests only" || string(m[1].Calls[0].Arguments) != "{}" || req.Tools[0].Name != "read" {
			t.Fatalf("input %+v", req)
		}
		m[2].Result.Content = "adapter mutation"
		return reins.Reply{FinishReason: reins.FinishStop, Text: "ok"}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(context.Context, json.RawMessage) (string, error) { return "private output", nil }})
	if err != nil {
		t.Fatal(err)
	}
	opts := reins.RunOptions{Steering: &q, Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}, PauseAfterStep: true,
		PrepareMessages: func(_ context.Context, req reins.Request) ([]reins.Message, error) {
			prepared++
			req.Tools[0].Name = "changed"
			if len(req.Messages) > 1 {
				req.Messages[2].Result.Content = "summary"
				retained = req.Messages
			}
			return req.Messages, nil
		}, Observe: func(_ context.Context, e reins.Event) {
			if e.Kind == reins.ModelStarting && retained != nil {
				retained[1].Calls[0].Arguments[0] = 'X'
				retained[2].Result.Content = "mutation"
			}
		},
		Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
			if item.Kind == reins.ModelInput {
				captured = item.Text
			}
			return trace.Content{}
		}}
	s := a.NewSession()
	wait, err := s.RunWith(ctx, "start", opts)
	if err != nil || wait.Pause == nil {
		t.Fatal(err)
	}
	unsafe := opts
	unsafe.PrepareMessages = nil
	if _, err := s.Resume(ctx, wait.Pause.ID, reins.Continue, unsafe); !errors.Is(err, reins.ErrInvalidCheckpoint) {
		t.Fatalf("missing preparation: %v", err)
	}
	q.Submit("tests only")
	done, err := s.Resume(ctx, wait.Pause.ID, reins.Continue, opts)
	if err != nil || done.Output != "ok" || calls != 2 || prepared != 2 || !strings.Contains(captured, "summary") || !strings.Contains(captured, "tests only") || strings.Contains(captured, "mutation") || strings.Contains(captured, "private output") || s.History()[0].Messages[2].Result.Content != "private output" {
		t.Fatalf("result %+v captured %s err %v", done, captured, err)
	}
}
