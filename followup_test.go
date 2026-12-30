package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

// The application owns the queue and calls this after RunWith or Resume.
// Only a completed run releases the next task. Keep the remaining tasks
// for an explicit decision after cancellation, failure or a pause.
func runFollowUps(ctx context.Context, session *reins.Session, opts reins.RunOptions, queue *[]string, last reins.Result, err error) (reins.Result, error) {
	for err == nil && last.Trace.StopReason == trace.Completed && len(*queue) > 0 {
		input := (*queue)[0]
		last, err = session.RunWith(ctx, input, opts)
		if last.Trace.ID == "" {
			break // Admission failed, so the task is still queued.
		}
		*queue = (*queue)[1:]
	}
	return last, err
}

func ExampleSession_Run_followUp() {
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		m := req.Messages
		text := "tests passed"
		if len(m) > 1 {
			text = m[len(m)-2].Text + ", " + m[len(m)-1].Text
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: text}, nil
	}}
	agent, err := reins.New(model)
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	session := agent.NewSession()
	opts := reins.RunOptions{MaxSteps: 1}
	var queue []string
	first, err := session.RunWith(ctx, "run tests", reins.RunOptions{MaxSteps: 1, Observe: func(_ context.Context, e reins.Event) {
		if e.Kind == reins.RunStarted {
			queue = append(queue, "check concurrency", "publish", "review changes")
			queue = slices.Delete(queue, 1, 2) // Withdraw the publish request.
		}
	}})
	last, err := runFollowUps(ctx, session, opts, &queue, first, err)
	if err != nil {
		panic(err)
	}
	fmt.Println(last.Output)
	fmt.Println("Turns:", len(session.History()))
	fmt.Println("New run:", last.Trace.ID != first.Trace.ID)
	// Output:
	// tests passed, check concurrency, review changes
	// Turns: 3
	// New run: true
}

func TestFollowUpApproval(t *testing.T) {
	for _, decision := range []reins.Decision{reins.Approve, reins.Cancel} {
		t.Run(string(decision), func(t *testing.T) {
			ctx := context.Background()
			var writes []string
			requests := 0
			model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
				requests++
				m := req.Messages
				switch len(m) {
				case 1, 5:
					if len(m) == 5 && (m[2].Result.Content != "saved" || m[3].Text != "confirmed" || m[4].Text != "publish") {
						t.Fatalf("missing prior result or wrong task: %+v", m)
					}
					return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
						{ID: "write", Name: "write", Arguments: json.RawMessage(fmt.Sprintf("%q", m[len(m)-1].Text))},
					}}, nil
				case 3, 7:
					return reins.Reply{FinishReason: reins.FinishStop, Text: "confirmed"}, nil
				default:
					t.Fatalf("unexpected messages: %+v", m)
					return reins.Reply{}, nil
				}
			}}
			agent, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(_ context.Context, raw json.RawMessage) (string, error) {
				writes = append(writes, string(raw))
				return "saved", nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			session := agent.NewSession()
			queue := []string{"publish"}
			opts := reins.RunOptions{MaxSteps: 2, Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}, CheckTool: func(_ context.Context, call reins.ToolCall) (bool, error) {
				if string(call.Arguments) == `"draft"` {
					return false, reins.ErrApprovalRequired
				}
				return true, nil
			}}
			first, err := session.RunWith(ctx, "draft", opts)
			wait, err := runFollowUps(ctx, session, opts, &queue, first, err)
			if err != nil || wait.Pause == nil || len(queue) != 1 || requests != 1 || len(writes) != 0 || len(session.History()) != 0 {
				t.Fatalf("pause: %+v, %v, queue %v, writes %v", wait, err, queue, writes)
			}
			resumed, err := session.Resume(ctx, wait.Pause.ID, decision, opts)
			last, err := runFollowUps(ctx, session, opts, &queue, resumed, err)
			if err != nil {
				t.Fatal(err)
			}
			history := session.History()
			if decision == reins.Cancel {
				if last.Trace.Status != trace.Canceled || len(history) != 1 || requests != 1 || len(writes) != 0 || !slices.Equal(queue, []string{"publish"}) {
					t.Fatalf("canceled: %+v, queue %v, writes %v", last, queue, writes)
				}
				return
			}
			if len(history) != 2 || history[0].RunID != first.Trace.ID || history[1].RunID != last.Trace.ID ||
				last.Trace.ID == first.Trace.ID || len(last.Trace.Steps) != 2 || last.Trace.Steps[0].Number != 1 ||
				requests != 4 || len(queue) != 0 || !slices.Equal(writes, []string{`"draft"`, `"publish"`}) {
				t.Fatalf("follow-up: %+v, queue %v, writes %v", last, queue, writes)
			}
		})
	}
}

func TestFollowUpStopsOnFailure(t *testing.T) {
	for _, mode := range []string{"failure", "cancel", "step limit"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			failure := errors.New("model failed")
			requests := 0
			agent, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
				requests++
				if requests == 1 {
					return reins.Reply{FinishReason: reins.FinishStop, Text: "ready"}, nil
				}
				if requests > 2 {
					t.Fatal("started queued write")
				}
				switch mode {
				case "failure":
					return reins.Reply{}, failure
				case "cancel":
					cancel()
					return reins.Reply{FinishReason: reins.FinishStop, Text: "interrupted"}, nil
				default:
					return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
						{ID: "query", Name: "query", Arguments: json.RawMessage("{}")},
					}}, nil
				}
			}})
			if err != nil {
				t.Fatal(err)
			}
			session := agent.NewSession()
			queue := []string{"check", "write"}
			opts := reins.RunOptions{MaxSteps: 1}
			first, err := session.RunWith(ctx, "prepare", opts)
			last, err := runFollowUps(ctx, session, opts, &queue, first, err)
			if requests != 2 || !slices.Equal(queue, []string{"write"}) || len(session.History()) != 2 {
				t.Fatalf("queue %v, requests %d, history %+v", queue, requests, session.History())
			}
			switch mode {
			case "failure":
				if !errors.Is(err, failure) {
					t.Fatalf("failure: %v", err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation: %v", err)
				}
			case "step limit":
				if err != nil || last.Trace.StopReason != trace.StepLimit {
					t.Fatalf("step limit: %+v, %v", last, err)
				}
			}
		})
	}
}
