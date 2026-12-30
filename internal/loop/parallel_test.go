package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func batchAgent(t *testing.T, names []string, execute func(context.Context, json.RawMessage) (string, error)) *reins.Agent {
	t.Helper()
	a, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if len(req.Messages) == 1 {
			var calls []reins.ToolCall
			for i, name := range names {
				id := string(rune('A' + i))
				calls = append(calls, reins.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(fmt.Sprintf("%q", id))})
			}
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: calls}, nil
		}
		var value string
		for _, m := range req.Messages[2:] {
			if m.Result == nil || m.Result.CallID != m.Result.Content {
				return reins.Reply{}, fmt.Errorf("unpaired result: %+v", m)
			}
			value += m.Result.Content
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: value}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: execute}, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: execute})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestParallelToolsOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var active, peak atomic.Int32
	var written atomic.Bool
	entered, second := make(chan struct{}), make(chan struct{})
	a := batchAgent(t, []string{"read", "read", "write", "read", "read", "read"}, func(ctx context.Context, raw json.RawMessage) (string, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); old < n; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		id := string(raw[1])
		switch id {
		case "A":
			close(entered)
			select {
			case <-second:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		case "B":
			select {
			case <-entered:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			defer close(second)
		case "C":
			if n != 1 {
				t.Error("write overlapped")
			}
			written.Store(true)
		default:
			if !written.Load() {
				t.Error("read passed write")
			}
		}
		return id, nil
	})
	result, err := a.RunWith(ctx, "batch", reins.RunOptions{ToolParallelism: 2, ParallelTools: []string{"read"}})
	if err != nil || result.Output != "ABCDEF" || peak.Load() != 2 || active.Load() != 0 {
		t.Fatalf("output=%s peak=%d err=%v", result.Output, peak.Load(), err)
	}
}

func TestParallelToolsStop(t *testing.T) {
	for _, mode := range []string{"pause", "failure", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ready := make(chan struct{})
			var active, started atomic.Int32
			a := batchAgent(t, []string{"read", "read", "read", "read"}, func(ctx context.Context, raw json.RawMessage) (string, error) {
				active.Add(1)
				defer active.Add(-1)
				started.Add(1)
				if mode == "cancel" {
					if raw[1] == 'A' {
						close(ready)
						<-ctx.Done()
						return "", ctx.Err()
					}
					select {
					case <-ready:
						cancel()
					case <-ctx.Done():
					}
				}
				return string(raw[1]), nil
			})
			failure := errors.New("policy")
			opts := reins.RunOptions{ToolParallelism: 2, ParallelTools: []string{"read"}, MaxSteps: 1, Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}, CheckTool: func(_ context.Context, c reins.ToolCall) (bool, error) {
				if c.ID == "B" {
					if mode == "pause" {
						return false, reins.ErrApprovalRequired
					}
					if mode == "failure" {
						return false, failure
					}
				}
				return true, nil
			}}
			result, err := a.RunWith(ctx, "batch", opts)
			if active.Load() != 0 {
				t.Fatal("tool still running")
			}
			switch mode {
			case "pause":
				if err != nil || result.Pause == nil || result.Pause.Call.ID != "B" || started.Load() != 1 {
					t.Fatalf("pause %+v %v", result, err)
				}
				result, err = a.Resume(ctx, result.Pause.ID, reins.Approve, opts)
				if err != nil || started.Load() != 4 || len(result.Messages) != 6 || result.Messages[2].Result.Content != "A" {
					t.Fatalf("resume %+v %v", result, err)
				}
			case "failure":
				if !errors.Is(err, failure) || started.Load() != 1 || result.Trace.StopReason != trace.CheckError || result.Messages[2].Result.Content != "A" || result.Messages[3].Result.ErrorKind != "check_error" || result.Messages[4].Result.ErrorKind != "not_executed" {
					t.Fatalf("failure %+v %v", result, err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) || started.Load() != 2 || result.Messages[2].Result.ErrorKind != "outcome_unknown" || result.Messages[3].Result.Content != "B" || result.Messages[4].Result.ErrorKind != "not_executed" || result.Messages[5].Result.ErrorKind != "not_executed" {
					t.Fatalf("cancel %+v %v", result, err)
				}
			}
		})
	}
}

type mutatingClaim struct {
	reins.CheckpointStore
	names []string
}

func (s mutatingClaim) Claim(ctx context.Context, id string) error {
	s.names[0] = "write"
	return s.CheckpointStore.Claim(ctx, id)
}

func TestParallelOptionsSnapshot(t *testing.T) {
	names := []string{"read"}
	opts := reins.RunOptions{ToolParallelism: 2, ParallelTools: names, Checkpoints: mutatingClaim{reins.FileCheckpoints{Dir: t.TempDir()}, names}, MaxSteps: 1, CheckTool: func(_ context.Context, c reins.ToolCall) (bool, error) {
		if c.ID == "A" {
			return false, reins.ErrApprovalRequired
		}
		return true, nil
	}}
	a := batchAgent(t, []string{"write", "write"}, func(_ context.Context, raw json.RawMessage) (string, error) { return string(raw[1]), nil })
	ctx := context.Background()
	wait, err := a.RunWith(ctx, "batch", opts)
	if err != nil || wait.Pause == nil {
		t.Fatal(err)
	}
	var order string
	opts.Observe = func(_ context.Context, e reins.Event) {
		if e.Kind == reins.ToolStarting || e.Kind == reins.ToolFinished {
			order += e.CallID
		}
	}
	if _, err := a.Resume(ctx, wait.Pause.ID, reins.Approve, opts); err != nil || order != "AABB" {
		t.Fatalf("unexpected order %s, err %v", order, err)
	}
}

func TestParallelCancellationErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	toolErr, checkErr := errors.New("tool failed"), errors.New("check failed")
	a := batchAgent(t, []string{"read", "read"}, func(ctx context.Context, _ json.RawMessage) (string, error) {
		close(started)
		<-ctx.Done()
		return "", toolErr
	})
	_, err := a.RunWith(ctx, "batch", reins.RunOptions{ToolParallelism: 2, ParallelTools: []string{"read"}, CheckTool: func(ctx context.Context, c reins.ToolCall) (bool, error) {
		if c.ID == "A" {
			return true, nil
		}
		select {
		case <-started:
			cancel()
		case <-ctx.Done():
		}
		return false, checkErr
	}})
	if !errors.Is(err, toolErr) || !errors.Is(err, checkErr) || !errors.Is(err, context.Canceled) {
		t.Fatalf("lost error: %v", err)
	}
}
