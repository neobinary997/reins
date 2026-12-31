package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

// A follow-up after an interrupted turn and a steering message inside
// that turn can yield exactly the same merged PrepareMessages request.
func TestDecisionBoundary(t *testing.T) {
	var merged []reins.Request
	for _, followUp := range []bool{false, true} {
		var q reins.Steering
		model := reins.Model{Name: "probe", Generate: func(_ context.Context, r reins.Request) (reins.Reply, error) {
			if len(r.Messages) == 6 {
				return reins.Reply{FinishReason: reins.FinishStop, Text: r.System}, nil
			}
			if r.System != "" {
				t.Fatal("received a hint before a batch or with steering")
			}
			if len(r.Messages) == 1 {
				q.Submit("again")
			}
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "r", Name: "read", Arguments: json.RawMessage("{}")}}}, nil
		}}
		a, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(context.Context, json.RawMessage) (string, error) { return "old", nil }})
		if err != nil {
			t.Fatal(err)
		}
		opts := reins.RunOptions{MaxSteps: 4, Steering: &q, PrepareMessages: func(_ context.Context, r reins.Request) ([]reins.Message, error) {
			if len(r.Messages) == 6 {
				merged = append(merged, r)
			}
			return r.Messages, nil
		}}
		var last reins.DecisionInput
		opts.DecisionHint = func(_ context.Context, d reins.DecisionInput) string {
			last = d
			return fmt.Sprintf("messages=%d left=%d", len(d.Messages), d.RemainingSteps)
		}
		input := "start"
		if followUp {
			opts.History = merged[0].Messages[:3]
			input = "again"
		}
		result, err := a.RunWith(context.Background(), input, opts)
		steps, want := 3, "messages=6 left=2"
		if followUp {
			steps, want = 2, "messages=3 left=3"
		}
		if err != nil || result.Output != want || last.RunID != result.Trace.ID || len(result.Trace.Steps) != steps {
			t.Fatalf("steps=%d err=%v", len(result.Trace.Steps), err)
		}
	}
	if len(merged) != 2 || !reflect.DeepEqual(merged[0], merged[1]) {
		t.Fatal("expected identical merged requests")
	}
}

func ExampleRunOptions_decisionHint() {
	a, err := reins.New(reins.Model{Name: "example", Generate: func(_ context.Context, r reins.Request) (reins.Reply, error) {
		if len(r.Messages) == 1 {
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "r", Name: "lookup", Arguments: json.RawMessage("{}")}}}, nil
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: r.System}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "lookup"}, Execute: func(context.Context, json.RawMessage) (string, error) { return "found", nil }})
	if err != nil {
		panic(err)
	}
	result, err := a.RunWith(context.Background(), "find", reins.RunOptions{MaxSteps: 2, DecisionHint: func(_ context.Context, d reins.DecisionInput) string {
		if d.RemainingSteps == 1 {
			return "Last decision. Report what you verified."
		}
		return ""
	}})
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Output)
	// Output: Last decision. Report what you verified.
}

func TestDecisionHintIsolation(t *testing.T) {
	for _, mode := range []string{"send", "steer", "cancel", "invalid preparation"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var q reins.Steering
			var captured string
			calls, hints := 0, 0
			a, err := reins.New(reins.Model{Name: "local", Generate: func(_ context.Context, r reins.Request) (reins.Reply, error) {
				calls++
				if calls == 1 {
					return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "r", Name: "lookup", Arguments: json.RawMessage("{}")}}}, nil
				}
				if r.Messages[2].Result.Content != "excerpt" || string(r.Messages[1].Calls[0].Arguments) != "{}" {
					t.Fatal("changed prepared messages")
				}
				if mode == "steer" {
					if r.System != "base" || len(r.Messages) != 4 || r.Messages[3].Text != "recheck" {
						t.Fatal("stale hint or missing steering")
					}
				} else if r.System != "base\n\nprivate suggestion" || len(r.Messages) != 3 {
					t.Fatal("expected a system-only suggestion")
				}
				return reins.Reply{FinishReason: reins.FinishStop, Text: "ok"}, nil
			}}, reins.Tool{Definition: reins.ToolDefinition{Name: "lookup"}, Execute: func(context.Context, json.RawMessage) (string, error) { return "original", nil }})
			if err != nil {
				t.Fatal(err)
			}
			opts := reins.RunOptions{System: "base", Steering: &q, PrepareMessages: func(_ context.Context, r reins.Request) ([]reins.Message, error) {
				if len(r.Messages) > 1 {
					if mode == "invalid preparation" {
						return r.Messages[:2], nil
					}
					r.Messages[2].Result.Content = "excerpt"
				}
				return r.Messages, nil
			}, DecisionHint: func(_ context.Context, d reins.DecisionInput) string {
				hints++
				if d.Messages[2].Result.Content != "original" || d.RemainingSteps != 19 {
					t.Fatal("lost decision context")
				}
				d.Messages[1].Calls[0].Arguments[0] = '!'
				d.Messages[2].Result.Content = "changed"
				if mode == "cancel" {
					q.Submit("pending")
					cancel()
				}
				return "private suggestion"
			}, Observe: func(_ context.Context, e reins.Event) {
				if mode == "steer" && e.Kind == reins.ModelStarting && calls == 1 {
					q.Submit("recheck")
				}
			}, Capture: func(_ context.Context, c reins.CaptureItem) trace.Content {
				if c.Kind == reins.ModelInput {
					captured = c.Text
				}
				return trace.Content{}
			}}
			s := a.NewSession()
			r, err := s.RunWith(ctx, "begin", opts)
			if mode == "cancel" {
				if !errors.Is(err, context.Canceled) || calls != 1 || len(r.Trace.Steps) != 1 || len(q.Pending()) != 1 {
					t.Fatal("canceled hint started a step")
				}
				return
			}
			if mode == "invalid preparation" {
				if !errors.Is(err, reins.ErrInvalidHistory) || calls != 1 || hints != 0 {
					t.Fatal("hint ran for invalid preparation")
				}
				return
			}
			if err != nil || r.Output != "ok" || hints != 1 || calls != 2 || strings.Contains(captured, "private suggestion") != (mode == "send") {
				t.Fatalf("calls=%d hints=%d err=%v", calls, hints, err)
			}
			data, err := json.Marshal(r.Trace)
			m := s.History()[0].Messages
			wantMessages := 4
			if mode == "steer" {
				wantMessages++
			}
			if err != nil || strings.Contains(string(data), "private suggestion") || m[2].Result.Content != "original" || string(m[1].Calls[0].Arguments) != "{}" || len(m) != wantMessages {
				t.Fatal("hint or mutation leaked")
			}
		})
	}
}

func TestDecisionHintCheckpoint(t *testing.T) {
	ctx := context.Background()
	hint := func(context.Context, reins.DecisionInput) string {
		t.Fatal("step limit permits no further decisions")
		return ""
	}
	for _, enabled := range []bool{true, false} {
		writes := 0
		a := approvalAgent(t, &writes, "original")
		opts := reins.RunOptions{MaxSteps: 1, Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}, CheckTool: requireApproval}
		if enabled {
			opts.DecisionHint = hint
		}
		first, err := a.RunWith(ctx, "input", opts)
		if err != nil || first.Pause == nil {
			t.Fatal(err)
		}
		changed := opts
		if enabled {
			changed.DecisionHint = nil
		} else {
			changed.DecisionHint = hint
		}
		if _, err := a.Resume(ctx, first.Pause.ID, reins.Approve, changed); !errors.Is(err, reins.ErrInvalidCheckpoint) || writes != 0 {
			t.Fatalf("changed hint accepted: %v", err)
		}
		next, err := a.Resume(ctx, first.Pause.ID, reins.Approve, opts)
		if err != nil || next.Pause == nil || writes != 1 {
			t.Fatalf("checkpoint lost: %v", err)
		}
		done, err := a.Resume(ctx, next.Pause.ID, reins.Approve, opts)
		if err != nil || done.Trace.StopReason != trace.StepLimit || writes != 2 {
			t.Fatalf("unexpected terminal decision: %v", err)
		}
	}
}
