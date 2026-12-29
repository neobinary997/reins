package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func TestSessionRestoreApprovalAndStep(t *testing.T) {
	ctx := context.Background()
	calls, writes := 0, 0
	makeSession := func() *reins.Session {
		model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			calls++
			m := req.Messages
			switch len(m) {
			case 1:
				return reins.Reply{FinishReason: reins.FinishStop, Text: "previous"}, nil
			case 3:
				if m[1].Text != "previous" || m[2].Text != "publish" {
					t.Fatalf("wrong first history: %+v", m)
				}
				return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
					{ID: "a", Name: "write", Arguments: json.RawMessage("{}")},
				}}, nil
			case 5:
				if m[0].Text != "intro" || m[1].Text != "previous" || m[2].Text != "publish" || m[4].Result.Content != "saved" {
					t.Fatalf("wrong continuation: %+v", m)
				}
				return reins.Reply{FinishReason: reins.FinishStop, Text: m[4].Result.Content}, nil
			case 7:
				if m[5].Text != "saved" || m[6].Text != "status" {
					t.Fatalf("wrong follow-up: %+v", m)
				}
				return reins.Reply{FinishReason: reins.FinishStop, Text: "confirmed"}, nil
			}
			t.Fatalf("unexpected messages: %+v", m)
			return reins.Reply{}, nil
		}}
		a, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(context.Context, json.RawMessage) (string, error) {
			writes++
			return "saved", nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		return a.NewSession()
	}
	session := makeSession()
	prior, err := session.Run(ctx, "intro")
	if err != nil {
		t.Fatal(err)
	}
	opts := reins.RunOptions{Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}, CheckTool: requireApproval, PauseAfterStep: true, MaxSteps: 2}
	wait, err := session.RunWith(ctx, "publish", opts)
	if err != nil || wait.Pause == nil || wait.Pause.Call == nil || len(session.History()) != 1 {
		t.Fatalf("pause: %+v %v", wait, err)
	}
	if _, err := session.Run(ctx, "too early"); !errors.Is(err, reins.ErrSessionPaused) {
		t.Fatalf("pending run was bypassed: %v", err)
	}
	if _, err := session.Resume(ctx, "wrong", reins.Approve, opts); !errors.Is(err, reins.ErrInvalidCheckpoint) {
		t.Fatalf("different checkpoint: %v", err)
	}
	if _, err := session.Resume(ctx, wait.Pause.ID, reins.Continue, opts); !errors.Is(err, reins.ErrInvalidCheckpoint) {
		t.Fatalf("bypassed approval: %v", err)
	}
	boundary, err := session.Resume(ctx, wait.Pause.ID, reins.Approve, opts)
	if err != nil || boundary.Trace.StopReason != trace.StepPaused || boundary.Pause == nil || boundary.Pause.Call != nil ||
		boundary.Trace.Steps[0].Status != trace.Succeeded || len(session.History()) != 1 || writes != 1 || calls != 2 {
		t.Fatalf("step boundary: %+v %v", boundary, err)
	}
	restored := makeSession()
	if _, err := restored.Resume(ctx, boundary.Pause.ID, reins.Approve, opts); !errors.Is(err, reins.ErrInvalidCheckpoint) || len(restored.History()) != 0 {
		t.Fatalf("bad decision changed empty session: %v", err)
	}
	opts.Observe = func(_ context.Context, e reins.Event) {
		if e.Kind == reins.RunResumed || e.Kind == reins.RunFinished {
			h := restored.History()
			if len(h) != 1 || h[0].RunID != prior.Trace.ID {
				t.Fatalf("early or lost history: %+v", h)
			}
			h[0].Messages[0].Text = "changed"
		}
	}
	done, err := restored.Resume(ctx, boundary.Pause.ID, reins.Continue, opts)
	if err != nil || done.Output != "saved" || done.Trace.ID != wait.Trace.ID || len(done.Messages) != 4 || len(done.Trace.Steps) != 2 ||
		done.Trace.Steps[1].Number != 2 || len(restored.History()) != 2 || restored.History()[1].RunID != wait.Trace.ID {
		t.Fatalf("bad restore: %+v %v", done, err)
	}
	done.Messages[3].Text = "changed"
	next, err := restored.Run(ctx, "status")
	if err != nil || next.Output != "confirmed" || calls != 4 || writes != 1 || len(restored.History()) != 3 {
		t.Fatalf("follow-up: %+v %v", next, err)
	}
}

func TestStepCheckpointRequiresAnotherDecision(t *testing.T) {
	ctx := context.Background()
	writes := 0
	a := approvalAgent(t, &writes, "script")
	opts := reins.RunOptions{MaxSteps: 1, PauseAfterStep: true}
	if res, err := a.RunWith(ctx, "input", opts); err == nil || res.Trace.ID != "" || writes != 0 {
		t.Fatal("missing store allowed dispatch")
	}
	opts.Checkpoints = reins.FileCheckpoints{Dir: t.TempDir()}
	res, err := a.RunWith(ctx, "input", opts)
	if err != nil || res.Pause != nil || res.Trace.StopReason != trace.StepLimit || writes != 2 {
		t.Fatalf("extra pause: %+v %v", res, err)
	}
}
