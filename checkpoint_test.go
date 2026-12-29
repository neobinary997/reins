package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func requireApproval(context.Context, reins.ToolCall) (bool, error) {
	return false, reins.ErrApprovalRequired
}

func TestApprovalFlow(t *testing.T) {
	ctx := context.Background()
	var writes, deltas []string
	var events []reins.EventKind
	var requests int
	const args = " { \"draft\" : 42 } "
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		requests++
		if req.System != "private system" || req.Messages[0].Text != "earlier" {
			t.Fatal("lost instructions or original history")
		}
		n := int64(3)
		reply := reins.Reply{Attempts: []reins.Attempt{{InputTokens: &n, OutputTokens: &n}}}
		if len(req.Messages) == 2 {
			reply.Text, reply.FinishReason = "private plan", reins.FinishToolCalls
			reply.Calls = []reins.ToolCall{
				{ID: "bad", Name: "publish", Arguments: json.RawMessage{0xff, '{'}},
				{ID: "a", Name: "publish", Arguments: json.RawMessage(args)},
				{ID: "b", Name: "publish", Arguments: json.RawMessage("{}")},
			}
		} else {
			m := req.Messages
			if len(m) != 6 || !slices.Equal([]byte(m[2].Calls[0].Arguments), []byte{0xff, '{'}) ||
				m[3].Result.ErrorKind != "invalid_arguments" || m[4].Result.Content != "private published" ||
				m[5].Result.ErrorKind != "rejected" || m[5].Result.CallID != "b" {
				t.Fatalf("lost messages or tool pairing: %+v", m)
			}
			reply.Text, reply.FinishReason = "private done", reins.FinishStop
		}
		req.OnTextDelta(reply.Text)
		return reply, nil
	}}
	tool := reins.Tool{Definition: reins.ToolDefinition{Name: "publish"}, Execute: func(_ context.Context, data json.RawMessage) (string, error) {
		writes = append(writes, string(data))
		return "private published", nil
	}}
	newAgent := func() *reins.Agent {
		a, err := reins.New(model, tool)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	opts := reins.RunOptions{
		Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}, MaxSteps: 2, System: "private system",
		Metadata: map[string]string{"case": "review"}, History: []reins.Message{{Role: reins.RoleUser, Text: "earlier"}},
		CheckTool: func(_ context.Context, call reins.ToolCall) (bool, error) {
			call.Arguments[0] = 'X'
			return false, reins.ErrApprovalRequired
		},
		Observe:     func(_ context.Context, e reins.Event) { events = append(events, e.Kind) },
		OnTextDelta: func(_ context.Context, d reins.TextDelta) { deltas = append(deltas, d.Text) },
	}
	first, err := newAgent().RunWith(ctx, "private input", opts)
	if err != nil || first.Pause == nil || first.Pause.Call.ID != "a" || first.Trace.StopReason != trace.AwaitingApproval ||
		first.Trace.Status != trace.Paused || !first.Trace.EndedAt.IsZero() || len(first.Messages) != 0 || len(writes) != 0 ||
		first.Usage.InputTokens != 3 || !first.Usage.InputComplete || first.Trace.Steps[0].ToolCalls[1].Approval != "pending" {
		t.Fatalf("bad first pause: %+v %v", first, err)
	}
	id := first.Pause.ID
	if first.Trace.ErrorText.State != trace.NotProduced || first.Trace.Steps[0].ErrorText.State != trace.NotProduced ||
		first.Trace.Steps[0].ToolCalls[1].Result.State != trace.NotProduced || first.Trace.Steps[0].ToolCalls[2].Result.State != trace.NotProduced {
		t.Fatalf("pending records should not have produced outcomes: %+v", first.Trace)
	}
	first.Pause.Call.Arguments[0] = 'X'
	first.Trace.Steps[0].ToolCalls[1].Name = "corrupt"
	*first.Trace.Steps[0].ModelCall.Attempts[0].InputTokens = 99
	pending, err := reins.InspectCheckpoint(ctx, opts.Checkpoints, id)
	if err != nil || pending.RunID != first.Trace.ID || string(pending.Call.Arguments) != args {
		t.Fatalf("bad inspection: %+v %v", pending, err)
	}
	pending.Call.Arguments[0] = 'X'
	opts.System, opts.History, opts.Metadata, opts.MaxSteps = "", nil, nil, 0
	second, err := newAgent().Resume(ctx, id, reins.Approve, opts)
	if err != nil || second.Pause == nil || second.Pause.ID == id || second.Pause.Call.ID != "b" ||
		requests != 1 || !slices.Equal(writes, []string{args}) || len(second.Messages) != 0 {
		t.Fatalf("bad second pause: %+v %v, writes %v", second, err, writes)
	}
	if _, err := newAgent().Resume(ctx, id, reins.Approve, opts); !errors.Is(err, reins.ErrCheckpointUnavailable) {
		t.Fatalf("replayed approval: %v", err)
	}
	result, err := newAgent().Resume(ctx, second.Pause.ID, reins.Reject, opts)
	if err != nil || result.Pause != nil || result.Trace.ID != first.Trace.ID || result.Trace.AgentID != first.Trace.AgentID ||
		result.Output != "private done" || result.Trace.Metadata["case"] != "review" || result.Trace.StopReason != trace.Completed ||
		len(result.Messages) != 6 || result.Usage.InputTokens != 6 || !result.Usage.OutputComplete || requests != 2 ||
		!slices.Equal(writes, []string{args}) || !slices.Equal(deltas, []string{"private plan", "private done"}) {
		t.Fatalf("bad final result: %+v, %v writes %v deltas %v", result, err, writes, deltas)
	}
	tools := result.Trace.Steps[0].ToolCalls
	if tools[1].Approval != "approved" || tools[2].Approval != "rejected" || tools[2].Status != trace.Rejected ||
		!tools[2].StartedAt.IsZero() || result.Trace.Summary().ToolsStarted != 1 {
		t.Fatalf("bad approval facts: %+v", tools)
	}
	want := []reins.EventKind{
		reins.RunStarted, reins.StepStarted, reins.ModelStarting, reins.AttemptReported, reins.ModelFinished,
		reins.ToolRequested, reins.ToolRequested, reins.ToolRequested, reins.ToolFinished,
		reins.RunPaused, reins.RunResumed, reins.ToolStarting, reins.ToolFinished,
		reins.RunPaused, reins.RunResumed, reins.ToolFinished, reins.StepFinished,
		reins.StepStarted, reins.ModelStarting, reins.AttemptReported, reins.ModelFinished, reins.StepFinished, reins.RunFinished,
	}
	if !slices.Equal(events, want) {
		t.Fatalf("events: %v", events)
	}
	for _, run := range []trace.Run{first.Trace, second.Trace, result.Trace} {
		raw, err := json.Marshal(run)
		if err != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "draft") {
			t.Fatalf("unexpected trace: %s %v", raw, err)
		}
	}
}

func approvalAgent(t *testing.T, writes *int, name string) *reins.Agent {
	t.Helper()
	agent, err := reins.New(reins.Model{Name: name, Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
			{ID: "1", Name: "write", Arguments: json.RawMessage("{}")},
			{ID: "2", Name: "write", Arguments: json.RawMessage("{}")},
		}}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		*writes++
		return "written", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

func TestCheckpointPreflightAndBudget(t *testing.T) {
	ctx := context.Background()
	store := reins.FileCheckpoints{Dir: t.TempDir()}
	writes := 0
	agent := approvalAgent(t, &writes, "original")
	opts := reins.RunOptions{MaxSteps: 1, Checkpoints: store, CheckTool: requireApproval, Revision: "v1"}
	first, err := agent.RunWith(ctx, "request", opts)
	if err != nil || first.Pause == nil {
		t.Fatal(err)
	}
	id := first.Pause.ID
	for _, change := range []string{"decision", "budget", "system", "revision", "missing policy", "model", "mode", "cancel"} {
		t.Run(change, func(t *testing.T) {
			a, options, decision, c := agent, opts, reins.Approve, ctx
			want := reins.ErrInvalidCheckpoint
			switch change {
			case "decision":
				decision = reins.Continue
			case "budget":
				options.MaxSteps++
			case "system":
				options.System = "different"
			case "revision":
				options.Revision = "v2"
			case "missing policy":
				options.CheckTool = nil
			case "model":
				a = approvalAgent(t, &writes, "different")
			case "cancel":
				var cancel context.CancelFunc
				c, cancel = context.WithCancel(ctx)
				cancel()
				want = context.Canceled
			}
			var err error
			if change == "mode" {
				_, err = a.NewSession().Resume(c, id, decision, options)
			} else {
				_, err = a.Resume(c, id, decision, options)
			}
			if !errors.Is(err, want) || writes != 0 {
				t.Fatalf("unauthorized resume: %v, writes %d", err, writes)
			}
		})
	}
	path := filepath.Join(store.Dir, id)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(original, ' '), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Resume(ctx, id, reins.Approve, opts); !errors.Is(err, reins.ErrInvalidCheckpoint) {
		t.Fatalf("changed snapshot: %v", err)
	}
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	opts.MaxSteps = 0
	opts.CheckTool = func(_ context.Context, call reins.ToolCall) (bool, error) { return call.ID == "2", nil }
	res, err := agent.Resume(ctx, id, reins.Approve, opts)
	if err != nil || res.Trace.StopReason != trace.StepLimit || len(res.Trace.Steps) != 1 || writes != 1 ||
		res.Messages[2].Result.ErrorKind != "rejected" || res.Messages[3].Result.Content != "written" {
		t.Fatalf("current policy or original budget bypassed: %+v %v, writes %d", res, err, writes)
	}
}

type failingStore struct {
	reins.CheckpointStore
	err error
}

func (s failingStore) Save(context.Context, string, []byte) error { return s.err }

func TestCheckpointFailurePairsBatch(t *testing.T) {
	failure := errors.New("private storage unavailable")
	for _, mode := range []string{"missing store", "approval", "step"} {
		t.Run(mode, func(t *testing.T) {
			writes := 0
			agent := approvalAgent(t, &writes, "script")
			opts := reins.RunOptions{Checkpoints: failingStore{err: failure}, CheckTool: requireApproval}
			want, reason, count := failure, trace.CheckpointError, 0
			switch mode {
			case "missing store":
				opts.Checkpoints = nil
				want, reason = reins.ErrApprovalRequired, trace.CheckError
			case "step":
				opts.CheckTool = nil
				opts.PauseAfterStep = true
				count = 2
			}
			result, err := agent.RunWith(context.Background(), "request", opts)
			if !errors.Is(err, want) || result.Trace.StopReason != reason || result.Pause != nil || writes != count ||
				len(result.Messages) != 4 || (count == 0 && result.Messages[3].Result.ErrorKind != "not_executed") {
				t.Fatalf("bad failure: %+v %v", result, err)
			}
		})
	}
}

func TestCancelOnResume(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writes := 0
	agent := approvalAgent(t, &writes, "script")
	opts := reins.RunOptions{Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}, CheckTool: requireApproval,
		Observe: func(_ context.Context, e reins.Event) {
			if e.Kind == reins.RunResumed {
				cancel()
			}
		},
	}
	first, err := agent.RunWith(ctx, "request", opts)
	if err != nil || first.Pause == nil {
		t.Fatal(err)
	}
	result, err := agent.Resume(ctx, first.Pause.ID, reins.Approve, opts)
	if !errors.Is(err, context.Canceled) || result.Trace.StopReason != trace.ContextCanceled ||
		len(result.Messages) != 4 || writes != 0 || result.Messages[2].Result.ErrorKind != "not_executed" || result.Messages[3].Result.ErrorKind != "not_executed" {
		t.Fatalf("bad cancellation: %+v, %v", result, err)
	}
}

func TestCheckpointRejectsLossyIdentities(t *testing.T) {
	ctx := context.Background()
	opts := reins.RunOptions{MaxSteps: 1, CheckTool: requireApproval, Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}}
	model := reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
			{ID: "a", Name: "write\xff", Arguments: json.RawMessage("{}")},
		}}, nil
	}}
	tool := func(name string) reins.Tool {
		return reins.Tool{Definition: reins.ToolDefinition{Name: name}, Execute: func(context.Context, json.RawMessage) (string, error) {
			t.Fatal("unexpected dispatch")
			return "", nil
		}}
	}
	agent, err := reins.New(model, tool("write\xff"), tool("write�"))
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.RunWith(ctx, "request", opts)
	if !errors.Is(err, reins.ErrInvalidCheckpoint) || result.Pause != nil || result.Trace.StopReason != trace.CheckpointError {
		t.Fatalf("lossy tool identity was saved: pause %v, error %v", result.Pause, err)
	}
}

func TestCheckpointBindsToolSchemas(t *testing.T) {
	ctx := context.Background()
	opts := reins.RunOptions{MaxSteps: 1, CheckTool: requireApproval, Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}}
	model := reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
			{ID: "a", Name: "write", Arguments: json.RawMessage("{}")},
		}}, nil
	}}
	agent := func(schema json.RawMessage) *reins.Agent {
		a, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "write", Parameters: schema}, Execute: func(context.Context, json.RawMessage) (string, error) {
			return "written", nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first, err := agent(nil).RunWith(ctx, "request", opts)
	if err != nil || first.Pause == nil {
		t.Fatal(err)
	}
	if _, err := agent(json.RawMessage("null")).Resume(ctx, first.Pause.ID, reins.Approve, opts); !errors.Is(err, reins.ErrInvalidCheckpoint) {
		t.Fatalf("changed schema was accepted: %v", err)
	}
	if _, err := agent(nil).Resume(ctx, first.Pause.ID, reins.Reject, opts); err != nil {
		t.Fatal(err)
	}
}
