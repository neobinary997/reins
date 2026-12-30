package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func TestCancelCheckpoint(t *testing.T) {
	for _, mode := range []string{"direct approval", "session approval", "direct step", "session step"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			managed := mode == "session approval" || mode == "session step"
			boundary := mode == "direct step" || mode == "session step"
			var writes, checks, requests int
			var committed []reins.Message
			model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
				requests++
				if len(req.Messages) == 1 {
					return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
						{ID: "first", Name: "write", Arguments: json.RawMessage("{}")},
						{ID: "second", Name: "write", Arguments: json.RawMessage("{}")},
						{ID: "third", Name: "write", Arguments: json.RawMessage("{}")},
					}}, nil
				}
				if len(req.Messages) != 6 || !reflect.DeepEqual(req.Messages[:5], committed) || req.Messages[5].Text != "status" {
					t.Fatalf("wrong follow-up: %+v", req.Messages)
				}
				return reins.Reply{FinishReason: reins.FinishStop, Text: "confirmed"}, nil
			}}
			agent, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(context.Context, json.RawMessage) (string, error) {
				writes++
				return "written", nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			opts := reins.RunOptions{
				Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}, Revision: "v1", PauseAfterStep: boundary,
				CheckTool: func(_ context.Context, call reins.ToolCall) (bool, error) {
					checks++
					if !boundary && call.ID == "second" {
						return false, reins.ErrApprovalRequired
					}
					return true, nil
				},
			}
			session := agent.NewSession()
			start, resume := agent.RunWith, agent.Resume
			if managed {
				start, resume = session.RunWith, session.Resume
			}
			wait, err := start(ctx, "write", opts)
			if err != nil || wait.Pause == nil || (wait.Pause.Call == nil) != boundary {
				t.Fatalf("pause: %+v, %v", wait, err)
			}
			id := wait.Pause.ID
			if managed {
				if _, err := session.Run(ctx, "too early"); !errors.Is(err, reins.ErrSessionPaused) {
					t.Fatalf("pending session: %v", err)
				}
			}
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := resume(canceled, id, reins.Cancel, opts); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled context: %v", err)
			}
			wrong := opts
			wrong.Revision = "v2"
			if _, err := resume(ctx, id, reins.Cancel, wrong); !errors.Is(err, reins.ErrInvalidCheckpoint) {
				t.Fatalf("incompatible revision: %v", err)
			}
			var events []reins.EventKind
			var finished []string
			opts.Observe = func(_ context.Context, e reins.Event) {
				events = append(events, e.Kind)
				if e.Kind == reins.ToolFinished {
					finished = append(finished, e.CallID)
				}
				if e.RunID != wait.Trace.ID || (managed && len(session.History()) != 0) {
					t.Fatalf("wrong run or early commit: %+v", e)
				}
			}
			done, err := resume(ctx, id, reins.Cancel, opts)
			if err != nil || done.Pause != nil || done.Trace.ID != wait.Trace.ID || done.Trace.Status != trace.Canceled ||
				done.Trace.StopReason != trace.ContextCanceled || len(done.Messages) != 5 || requests != 1 {
				t.Fatalf("cancel: %+v, %v, requests %d", done, err, requests)
			}
			wantEvents := []reins.EventKind{reins.RunResumed, reins.RunFinished}
			wantWrites, wantChecks, wantStep := 3, 3, trace.Succeeded
			if !boundary {
				wantEvents = []reins.EventKind{reins.RunResumed, reins.ToolFinished, reins.ToolFinished, reins.StepFinished, reins.RunFinished}
				wantWrites, wantChecks, wantStep = 1, 2, trace.Canceled
				if !slices.Equal(finished, []string{"second", "third"}) {
					t.Fatalf("finished calls: %v", finished)
				}
			}
			step := done.Trace.Steps[0]
			if !slices.Equal(events, wantEvents) || writes != wantWrites || checks != wantChecks || step.Status != wantStep {
				t.Fatalf("events %v, writes %d, checks %d, step %s", events, writes, checks, step.Status)
			}
			for i, call := range done.Messages[1].Calls {
				result, record := done.Messages[i+2].Result, step.ToolCalls[i]
				if result == nil || result.CallID != call.ID || record.CallID != call.ID || record.Approval != "" {
					t.Fatalf("pairing or approval: %+v, %+v", result, record)
				}
				if i < wantWrites {
					if result.Content != "written" || result.Source != "tool" || record.Status != trace.Succeeded {
						t.Fatalf("lost confirmed write: %+v, %+v", result, record)
					}
				} else if result.ErrorKind != "not_executed" || result.Source != "loop" || result.InterruptedBy != trace.ContextCanceled ||
					record.Status != trace.Canceled || record.ErrorKind != "not_executed" || !record.StartedAt.IsZero() {
					t.Fatalf("pending call: %+v, %+v", result, record)
				}
			}
			if _, err := resume(ctx, id, reins.Approve, opts); !errors.Is(err, reins.ErrCheckpointUnavailable) && !(managed && errors.Is(err, reins.ErrInvalidCheckpoint)) {
				t.Fatalf("reused checkpoint: %v", err)
			}
			if managed {
				history := session.History()
				if len(history) != 1 || history[0].RunID != done.Trace.ID || !reflect.DeepEqual(history[0].Messages, done.Messages) {
					t.Fatalf("committed history: %+v", history)
				}
				committed = done.Messages
				next, err := session.Run(ctx, "status")
				if err != nil || next.Output != "confirmed" || len(session.History()) != 2 || writes != wantWrites || requests != 2 {
					t.Fatalf("follow-up: %+v, %v, writes %d", next, err, writes)
				}
			}
		})
	}
}

// Hold both contenders at Claim so each has loaded the same pending run.
type competingClaims struct {
	reins.CheckpointStore
	ready chan struct{}
	start chan struct{}
}

func (s competingClaims) Claim(ctx context.Context, id string) error {
	select {
	case s.ready <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-s.start:
		return s.CheckpointStore.Claim(ctx, id)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestCancelCheckpointCompetesWithApproval(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	writes := 0
	agent := approvalAgent(t, &writes, "script")
	store := competingClaims{reins.FileCheckpoints{Dir: t.TempDir()}, make(chan struct{}), make(chan struct{})}
	opts := reins.RunOptions{MaxSteps: 1, Checkpoints: store, CheckTool: requireApproval}
	wait, err := agent.RunWith(ctx, "write", opts)
	if err != nil || wait.Pause == nil {
		t.Fatalf("pause: %+v, %v", wait, err)
	}
	type outcome struct {
		decision reins.Decision
		result   reins.Result
		err      error
	}
	results := make(chan outcome, 2)
	for _, decision := range []reins.Decision{reins.Cancel, reins.Approve} {
		go func() {
			result, err := agent.Resume(ctx, wait.Pause.ID, decision, opts)
			results <- outcome{decision, result, err}
		}()
	}
	for range 2 {
		select {
		case <-store.ready:
		case <-ctx.Done():
			t.Fatal("both decisions did not reach Claim")
		}
	}
	close(store.start)
	var winner outcome
	for range 2 {
		got := <-results
		if got.err == nil {
			if winner.decision != "" {
				t.Fatal("both decisions claimed the checkpoint")
			}
			winner = got
		} else if !errors.Is(got.err, reins.ErrCheckpointUnavailable) || got.result.Trace.ID != "" {
			t.Fatalf("losing decision: %+v", got)
		}
	}
	switch winner.decision {
	case reins.Cancel:
		if writes != 0 || winner.result.Trace.Status != trace.Canceled {
			t.Fatalf("cancel won: %+v, writes %d", winner, writes)
		}
	case reins.Approve:
		if writes != 1 || winner.result.Pause == nil || winner.result.Pause.Call.ID != "2" {
			t.Fatalf("approval won: %+v, writes %d", winner, writes)
		}
	default:
		t.Fatal("neither decision claimed the checkpoint")
	}
}
