//go:build !reins_pre_repeat

package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/repeat"
	"github.com/neobinary997/reins/trace"
)

func classifyWorkspaceResult(r repeat.Result, version int) repeat.Fact {
	fact := repeat.Fact{Progress: fmt.Sprint(version), Outcome: r.Content}
	switch r.Call.Name {
	case "read_file":
		// Compare returned ranges, including clipped end lines.
		var path string
		start, end := 1, 0
		if arguments(r.Call.Arguments, map[string]any{"path": &path, "start_line": &start, "end_line": &end}) != nil || r.Content == "" {
			return repeat.Fact{}
		}
		lines := strings.Count(strings.TrimSuffix(r.Content, "\n"), "\n") + 1
		fact.Operation = fmt.Sprintf("read %s %d-%d", path, start, start+lines-1)
	case "run_tests":
		var filter string
		if arguments(r.Call.Arguments, map[string]any{"test": &filter}) != nil {
			return repeat.Fact{}
		}
		fact.Operation = "test " + filter
	}
	return fact
}

func installRepeatTestReports(t *testing.T) {
	t.Helper()
	fakeDocker(t, `
name=TestPublic
status=pass
case "$*" in
    *TestFocused*) name=TestFocused ;;
    *TestFailure*) name=TestFailure; status=fail ;;
esac
echo '{"Action":"start","Package":"local/src"}'
printf '{"Action":"run","Package":"local/src","Test":"%s"}\n' "$name"
printf '{"Action":"%s","Package":"local/src","Test":"%s"}\n' "$status" "$name"
printf '{"Action":"%s","Package":"local/src"}\n' "$status"
test "$status" = pass`)
}

func TestRepeatDiagnostics(t *testing.T) {
	installRepeatTestReports(t)
	read := func(args string) reins.Reply { return toolCall("r", "read_file", args) }
	partial := read(`{"path":"src/a.go","end_line":2}`)
	overlap := read(`{"path":"src/a.go","start_line":2}`)
	whole := read(`{"path":"src/a.go"}`)
	clipped := read(`{"path":"src/a.go","end_line":99}`)
	edit := toolCall("r", "edit_file", `{"path":"src/b.go","old_text":"猫","new_text":"dog"}`)
	change := toolCall("r", "edit_file", `{"path":"src/b.go","old_text":"dog","new_text":"cat"}`)
	focused := toolCall("r", "run_tests", `{"test":"TestFocused"}`)
	full := toolCall("r", "run_tests", "{}")
	failure := toolCall("r", "run_tests", `{"test":"TestFailure"}`)
	steps := []struct {
		reply  reins.Reply
		repeat bool
		passed bool
	}{
		{partial, false, false}, {partial, false, false}, {overlap, false, false},
		{whole, false, false}, {clipped, false, false}, {whole, true, false}, {whole, false, false},
		{edit, false, false}, {whole, false, false}, {whole, false, false},
		{focused, false, false}, {focused, false, false}, {focused, true, false},
		{full, false, true}, {full, false, true}, {full, true, true},
		{failure, false, false}, {focused, false, false},
		{full, false, true}, {full, false, true}, {full, true, true},
		{change, false, false}, {full, false, true}, {full, false, true},
	}

	type runEvidence struct {
		requests [][]byte
		files    map[string]string
		counts   toolDiagnostics
	}
	run := func(observe bool) runEvidence {
		t.Helper()
		w := sampleFiles()
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		var versions []int
		var requests [][]byte
		model := reins.Model{Name: "probe", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			completed := len(requests)
			if len(versions) != completed || len(req.Messages) != 1+2*completed {
				t.Fatalf("step %d: missing completed results", completed)
			}
			data, err := json.Marshal(req)
			if err != nil {
				return reins.Reply{}, err
			}
			requests = append(requests, data)
			if completed == len(steps) {
				return reins.Reply{FinishReason: reins.FinishStop, Text: "done"}, nil
			}
			return steps[completed].reply, nil
		}}
		agent, err := reins.New(model, w.tools("TestPublic", cancel)...)
		if err != nil {
			t.Fatal(err)
		}
		opts := reins.RunOptions{
			MaxSteps: len(steps) + 1, System: codingPrompt,
			Observe: func(_ context.Context, e reins.Event) {
				switch e.Kind {
				case reins.StepStarted:
					w.progress.step++
				case reins.ToolFinished:
					// One serial call per step. Keep its version at completion,
					// even when a later edit changes the current workspace.
					versions = append(versions, w.progress.counts.WorkspaceVersion)
				}
			},
		}
		if observe {
			policy := repeat.Policy{Classify: func(r repeat.Result) repeat.Fact {
				return classifyWorkspaceResult(r, versions[r.Step-1])
			}}
			opts.PrepareMessages = func(_ context.Context, req reins.Request) ([]reins.Message, error) {
				completed := len(versions)
				signal, found := policy.Detect(req.Messages)
				if completed == 0 {
					if found {
						t.Fatal("signal before any tool was executed")
					}
					return req.Messages, nil
				}
				want := steps[completed-1]
				if found != want.repeat || (found && (!signal.Confirmed || signal.Period != 1 || signal.Count != 3)) {
					t.Fatalf("step %d: signal=%+v found=%t", completed, signal, found)
				}
				// A repeated focused test alone cannot justify a package summary.
				if got := strings.Contains(w.progress.finishHint(2), finishAdvice); got != want.passed {
					t.Fatalf("step %d: package verification status %d", completed, w.progress.verification)
				}
				return req.Messages, nil
			}
		}
		result, err := agent.RunWith(ctx, "verify", opts)
		if err != nil || result.Trace.StopReason != trace.Completed || result.Trace.Summary().ToolsStarted != len(steps) || len(requests) != len(steps)+1 {
			t.Fatalf("run: %v, stop=%s, requests=%d", err, result.Trace.StopReason, len(requests))
		}
		counts := w.progress.snapshot()
		if counts.WorkspaceVersion != 2 || counts.FirstPublicPassStep != 14 || counts.RepeatedTests != 9 ||
			*counts.Reads != (readCounts{Calls: 9, Rereads: 8, ExactRereads: 6}) || w.files["src/b.go"] != "cat.a\n" {
			t.Fatalf("workspace evidence: %+v, reads=%+v", counts, counts.Reads)
		}
		raw, err := json.Marshal(result.Trace)
		if err != nil || strings.Contains(string(raw), "src/a.go") || strings.Contains(string(raw), "猫") || strings.Contains(string(raw), "Tests passed.") {
			t.Fatal("tool parameters or results in default trace")
		}
		return runEvidence{requests, w.files, counts}
	}
	baseline, observed := run(false), run(true)
	if !reflect.DeepEqual(observed, baseline) {
		t.Fatal("observation changed requests, workspace or diagnostics")
	}
}

// Keep the initial prompt, model, tools and budget fixed. The model finishes
// only when the request carries both a repetition and a current package pass.
func TestRepeatFinish(t *testing.T) {
	installRepeatTestReports(t)
	var baseline map[string]string
	for _, enabled := range []bool{false, true} {
		w := sampleFiles()
		ctx, cancel := context.WithCancelCause(context.Background())
		var versions []int
		var hints []int
		model := reins.Model{Name: "probe", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			if len(req.Messages) == 1 {
				return toolCall("edit", "edit_file", `{"path":"src/a.go","old_text":"aaa","new_text":"fix"}`), nil
			}
			last := req.Messages[len(req.Messages)-1].Result
			if last == nil || last.ErrorKind != "" {
				return reins.Reply{}, fmt.Errorf("missing successful tool result")
			}
			if req.System != codingPrompt {
				hints = append(hints, w.progress.step)
				if last.Content != "Tests passed." || !strings.Contains(req.System, "3 times") || !strings.Contains(req.System, finishAdvice) {
					return reins.Reply{}, fmt.Errorf("unexpected guidance")
				}
				return reins.Reply{FinishReason: reins.FinishStop, Text: "Edited and tested."}, nil
			}
			return toolCall("test", "run_tests", "{}"), nil
		}}
		agent, err := reins.New(model, w.tools("TestPublic", cancel)...)
		if err != nil {
			cancel(err)
			t.Fatal(err)
		}
		policy := repeat.Policy{Classify: func(r repeat.Result) repeat.Fact { return classifyWorkspaceResult(r, versions[r.Step-1]) }}
		opts := reins.RunOptions{System: codingPrompt, MaxSteps: 6, Observe: func(_ context.Context, e reins.Event) {
			switch e.Kind {
			case reins.StepStarted:
				w.progress.step++
			case reins.ToolFinished:
				versions = append(versions, w.progress.counts.WorkspaceVersion)
			}
		}}
		if enabled {
			opts.DecisionHint = func(ctx context.Context, d reins.DecisionInput) string {
				hint := policy.Hint(ctx, d)
				if hint != "" && w.progress.verification == packagePassed && w.progress.counts.WorkspaceVersion > 0 {
					hint += " " + w.progress.finishHint(d.RemainingSteps)
				}
				return hint
			}
		}
		result, err := agent.RunWith(ctx, "edit and test", opts)
		cancel(nil)
		counts, summary := w.progress.snapshot(), result.Trace.Summary()
		if err != nil || counts.WorkspaceVersion != 1 || counts.FirstPublicPassStep != 2 || w.files["src/a.go"] != "fix\r\n猫.a\nthird" {
			t.Fatalf("enabled=%v workspace=%+v err=%v", enabled, counts, err)
		}
		t.Logf("enabled=%v model=%d tools=%d repeats=%d hints=%v stop=%s", enabled, summary.ModelCalls, summary.ToolsStarted, counts.RepeatedTests, hints, result.Trace.StopReason)
		if !enabled {
			baseline = w.files
			if result.Trace.StopReason != trace.StepLimit || summary.ModelCalls != 6 || summary.ToolsStarted != 6 || counts.RepeatedTests != 4 || len(hints) != 0 {
				t.Fatal("unexpected control")
			}
		} else if result.Trace.StopReason != trace.Completed || summary.ModelCalls != 5 || summary.ToolsStarted != 4 || counts.RepeatedTests != 2 ||
			!reflect.DeepEqual(hints, []int{5}) || !reflect.DeepEqual(w.files, baseline) {
			t.Fatal("changed final files or unexpected decisions")
		}
	}
}
