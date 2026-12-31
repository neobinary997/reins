package repeat_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/repeat"
	"github.com/neobinary997/reins/trace"
)

func TestRepeatResumeAcrossProcesses(t *testing.T) {
	const child = "REINS_TEST_REPEAT_CHECKPOINT"
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if id := os.Getenv(child); id != "" {
		step, err := strconv.Atoi(os.Getenv("REINS_TEST_REPEAT_STEP"))
		if err != nil {
			t.Fatal(err)
		}
		runRepeatedQueries(t, ctx, os.Getenv("REINS_TEST_REPEAT_DIR"), step, id, os.Getenv("REINS_TEST_REPEAT_RUN"))
		return
	}
	run := func(pauseAt int) []byte {
		t.Helper()
		dir := t.TempDir()
		first := runRepeatedQueries(t, ctx, dir, pauseAt, "", "")
		if pauseAt != 0 {
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestRepeatResumeAcrossProcesses$")
			cmd.Env = append(os.Environ(), child+"="+first.Pause.ID,
				"REINS_TEST_REPEAT_DIR="+dir, "REINS_TEST_REPEAT_STEP="+strconv.Itoa(pauseAt),
				"REINS_TEST_REPEAT_RUN="+first.Trace.ID)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("resume at step %d: %v\n%s", pauseAt, err, out)
			}
		}
		log, err := os.ReadFile(filepath.Join(dir, "calls"))
		if err != nil {
			t.Fatal(err)
		}
		return log
	}
	continuous := run(0)
	for _, step := range []int{4, 5} {
		if got := run(step); !bytes.Equal(got, continuous) {
			t.Errorf("step %d: model requests or executed tools differ from continuous run", step)
		}
	}
}

func runRepeatedQueries(t *testing.T, ctx context.Context, dir string, pauseAt int, checkpoint, runID string) reins.Result {
	t.Helper()
	// Record actual model inputs and tool executions in one ordered log.
	log, err := os.OpenFile(filepath.Join(dir, "calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	record := json.NewEncoder(log)
	const keys = "ABABAB"
	want := queries(keys)
	policy := repeat.Policy{Classify: classify}
	hint := policy.Hint(ctx, reins.DecisionInput{Messages: queries("ABAB"), RemainingSteps: 3})
	if hint == "" {
		t.Fatal("missing repetition hint")
	}
	var step int
	model := reins.Model{Name: "catalog", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		step = (len(req.Messages) + 1) / 2
		if step < 1 || step > len(keys)+1 || !reflect.DeepEqual(req.Messages, want[:2*step-1]) {
			t.Fatalf("step %d: unexpected history", step)
		}
		if (step == 5 && req.System != hint) || (step != 5 && req.System != "") {
			t.Fatalf("step %d: unexpected hint %q", step, req.System)
		}
		if err := record.Encode(req); err != nil {
			return reins.Reply{}, err
		}
		if step > len(keys) {
			return reins.Reply{FinishReason: reins.FinishStop, Text: "done"}, nil
		}
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: want[2*step-1].Calls}, nil
	}}
	tool := reins.Tool{Definition: reins.ToolDefinition{Name: "lookup"}, Execute: func(_ context.Context, args json.RawMessage) (string, error) {
		if err := record.Encode(args); err != nil {
			return "", err
		}
		var key string
		if err := json.Unmarshal(args, &key); err != nil {
			return "", err
		}
		return "answer " + key, nil
	}}
	a, err := reins.New(model, tool)
	if err != nil {
		t.Fatal(err)
	}
	opts := reins.RunOptions{
		MaxSteps: len(keys) + 1, Revision: "catalog-v1", DecisionHint: policy.Hint,
		Checkpoints: reins.FileCheckpoints{Dir: filepath.Join(dir, "checkpoints")},
		CheckTool: func(context.Context, reins.ToolCall) (bool, error) {
			if step == pauseAt {
				return false, reins.ErrApprovalRequired
			}
			return true, nil
		},
	}
	var result reins.Result
	if checkpoint == "" {
		result, err = a.RunWith(ctx, want[0].Text, opts)
	} else {
		step = pauseAt
		result, err = a.Resume(ctx, checkpoint, reins.Approve, opts)
	}
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(result.Trace)
	if err != nil || bytes.Contains(raw, []byte("answer ")) || bytes.Contains(raw, []byte(want[0].Text)) || bytes.Contains(raw, []byte(hint)) {
		t.Fatal("default trace disclosed request or tool content")
	}
	if checkpoint == "" && pauseAt != 0 {
		if result.Pause == nil || result.Pause.Call == nil || result.Trace.StopReason != trace.AwaitingApproval ||
			len(result.Trace.Steps) != pauseAt || result.Trace.Summary().ToolsStarted != pauseAt-1 {
			t.Fatalf("step %d: unexpected pause", pauseAt)
		}
		return result
	}
	want = append(want, reins.Message{Role: reins.RoleAssistant, Text: "done"})
	summary := result.Trace.Summary()
	if result.Pause != nil || result.Trace.StopReason != trace.Completed || result.Output != "done" ||
		(runID != "" && result.Trace.ID != runID) || summary.ModelCalls != len(keys)+1 ||
		summary.ToolsStarted != len(keys) || !reflect.DeepEqual(result.Messages, want) {
		t.Fatalf("unexpected completion: %s, %+v", result.Trace.StopReason, summary)
	}
	return result
}
