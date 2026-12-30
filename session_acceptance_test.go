package reins_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

// The same approval flow works for edits and reservations.
func controlledSession(dir, name, reason string, write func() error) (string, error) {
	ctx := context.Background()
	requests := 0
	a, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		requests++
		m := req.Messages
		if len(m) < 3 || m[0].Text != "prior" || m[1].Text != "noted" || m[2].Text != "change" {
			return reins.Reply{}, fmt.Errorf("missing conversation")
		}
		switch len(m) {
		case 3:
		case 5, 8:
			if m[4].Result == nil || m[4].Result.CallID != "1" || m[4].Result.ErrorKind != "rejected" || m[4].Result.Content != reason {
				return reins.Reply{}, fmt.Errorf("lost rejection")
			}
			if len(m) == 8 {
				if m[6].Result == nil || m[6].Result.CallID != "2" || m[6].Result.ErrorKind != "not_executed" || m[7].Text != "status" {
					return reins.Reply{}, fmt.Errorf("lost cancellation")
				}
				return reins.Reply{FinishReason: reins.FinishStop, Text: m[4].Result.Content + " / " + m[6].Result.ErrorKind}, nil
			}
		default:
			return reins.Reply{}, fmt.Errorf("unexpected history length %d", len(m))
		}
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: fmt.Sprint(requests), Name: name, Arguments: json.RawMessage("{}")}}}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: name}, Execute: func(context.Context, json.RawMessage) (string, error) { return "changed", write() }})
	if err != nil {
		return "", err
	}
	s, err := a.RestoreSession([]reins.Turn{{RunID: "old", Messages: []reins.Message{{Role: reins.RoleUser, Text: "prior"}, {Role: reins.RoleAssistant, Text: "noted"}}}})
	if err != nil {
		return "", err
	}
	opts := reins.RunOptions{Checkpoints: reins.FileCheckpoints{Dir: dir}, CheckTool: requireApproval}
	first, err := s.RunWith(ctx, "change", opts)
	if err != nil || first.Pause == nil || first.Pause.Call.ID != "1" {
		return "", fmt.Errorf("first pause: %v", err)
	}
	opts.RejectionReason = func(_ context.Context, c reins.ToolCall, manual bool) string {
		if manual && c.ID == first.Pause.Call.ID {
			return reason
		}
		return ""
	}
	second, err := s.Resume(ctx, first.Pause.ID, reins.Reject, opts)
	if err != nil || second.Pause == nil || second.Pause.Call.ID != "2" || len(s.History()) != 1 {
		return "", fmt.Errorf("second pause: %v", err)
	}
	end, err := s.Resume(ctx, second.Pause.ID, reins.Cancel, opts)
	if err != nil || end.Trace.ID != first.Trace.ID || end.Trace.Status != trace.Canceled || end.Trace.StopReason != trace.ContextCanceled || end.Trace.Summary().ToolsStarted != 0 || requests != 2 || len(s.History()) != 2 {
		return "", fmt.Errorf("unexpected terminal state: %v", err)
	}
	raw, err := json.Marshal(end.Trace)
	if err != nil || strings.Contains(string(raw), reason) || end.Trace.Steps[0].ToolCalls[0].Approval != "rejected" || end.Trace.Steps[1].ToolCalls[0].Approval != "" {
		return "", fmt.Errorf("invalid approval trace")
	}
	follow, err := s.Run(ctx, "status")
	if err != nil || follow.Trace.ID == end.Trace.ID || follow.Trace.StopReason != trace.Completed || len(s.History()) != 3 || requests != 3 {
		return "", fmt.Errorf("follow-up: %v", err)
	}
	return follow.Output, nil
}

func ExampleSession_Resume_controlled() {
	dir, err := os.MkdirTemp("", "reservation-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	count := 0
	answer, err := controlledSession(dir, "reserve", "Show availability only", func() error { count++; return nil })
	if err != nil {
		panic(err)
	}
	fmt.Println(answer, count)
	// Output: Show availability only / not_executed 0
}

func TestControlledEditSession(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "source.go")
	if err := os.WriteFile(path, []byte("package original"), 0600); err != nil {
		t.Fatal(err)
	}
	writes := 0
	answer, err := controlledSession(t.TempDir(), "edit", "Tests only", func() error { writes++; return os.WriteFile(path, []byte("package changed"), 0600) })
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || writes != 0 || string(data) != "package original" || answer != "Tests only / not_executed" {
		t.Fatalf("answer %q writes %d file %q err %v", answer, writes, data, err)
	}
}
