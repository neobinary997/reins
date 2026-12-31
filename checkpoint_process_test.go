package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/neobinary997/reins"
)

func TestCheckpointResumeAcrossProcesses(t *testing.T) {
	const childDir = "REINS_TEST_RESUME_DIR"
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dir := os.Getenv(childDir)
	if dir == "" {
		dir = t.TempDir()
	}
	// An exclusive directory records each effect across processes and rejects repeats.
	record := func(name string) error {
		return os.Mkdir(filepath.Join(dir, name), 0700)
	}
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		n := int64(1)
		attempts := []reins.Attempt{{InputTokens: &n, OutputTokens: &n}}
		if last := req.Messages[len(req.Messages)-1]; last.Result != nil {
			return reins.Reply{Attempts: attempts, Text: last.Result.Content, FinishReason: reins.FinishStop}, record("final")
		}
		return reins.Reply{Attempts: attempts, FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
			{ID: "1", Name: "first", Arguments: json.RawMessage("{}")},
			{ID: "2", Name: "second", Arguments: json.RawMessage("{}")},
		}}, record("initial")
	}}
	tool := func(name string) reins.Tool {
		return reins.Tool{Definition: reins.ToolDefinition{Name: name}, Execute: func(context.Context, json.RawMessage) (string, error) {
			if err := record(name); err != nil {
				t.Fatalf("duplicate or failed side effect %s: %v", name, err)
			}
			return name, nil
		}}
	}
	agent, err := reins.New(model, tool("first"), tool("second"))
	if err != nil {
		t.Fatal(err)
	}
	opts := reins.RunOptions{
		Checkpoints: reins.FileCheckpoints{Dir: filepath.Join(dir, "checkpoints")},
		CheckTool: func(_ context.Context, call reins.ToolCall) (bool, error) {
			if call.Name == "second" {
				return false, reins.ErrApprovalRequired
			}
			return true, nil
		},
	}
	if os.Getenv(childDir) != "" {
		// Both children wait for the parent to release them.
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		result, err := agent.Resume(ctx, os.Getenv("REINS_TEST_CHECKPOINT"), reins.Approve, opts)
		outcome := "completed"
		if errors.Is(err, reins.ErrCheckpointUnavailable) {
			outcome = "unavailable"
		} else if err != nil || result.Pause != nil || result.Output != "second" || result.Trace.MaxTokens != 4 || result.Usage.InputTokens != 2 || result.Usage.OutputTokens != 2 || result.Trace.ID != os.Getenv("REINS_TEST_RUN") {
			t.Fatalf("resume: %+v, %v", result, err)
		}
		if err := record(outcome); err != nil {
			t.Fatal(err)
		}
		return
	}

	opts.MaxTokens = 4 // Child processes inherit the limit from the saved run.
	first, err := agent.RunWith(ctx, "run both tools", opts)
	if err != nil || first.Pause == nil || first.Pause.Call == nil || first.Pause.Call.Name != "second" {
		t.Fatalf("pause: %+v, %v", first, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "first")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "second")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("second tool before approval: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	reader, release, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer release.Close()
	var children []*exec.Cmd
	for range 2 {
		cmd := exec.CommandContext(ctx, exe, "-test.run=^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), childDir+"="+dir, "REINS_TEST_CHECKPOINT="+first.Pause.ID, "REINS_TEST_RUN="+first.Trace.ID)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = reader, os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			t.Error(err)
			break
		}
		children = append(children, cmd)
	}
	if err := release.Close(); err != nil {
		t.Error(err)
	}
	for _, cmd := range children {
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}
	for _, name := range []string{"initial", "second", "final", "completed", "unavailable"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
}
