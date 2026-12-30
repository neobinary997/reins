package coding

import (
	"archive/tar"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

// Substitute only the external commands. Exercise the real loader, tool
// loop, final collection, report parser and batch scheduler without Docker.
func batchFixture(t *testing.T, ids ...string) codingRunner {
	t.Helper()
	dir := fakeDocker(t, `
while [ "$1" != --mount ]; do shift; done
src=${2#type=bind,source=}
src=${src%,target=/src,readonly}
body=$(cat "$src/eval/check.go")
name=TestPublic
status=pass
case "$*" in
    *TestOffline*) exit 125 ;;
    *TestFailure*) name=TestFailure; status=fail ;;
    *TestHidden*)
        test -f "$src/eval/hidden_test.go"
        if [ "$body" = unavailable ]; then exit 125; fi
        if [ "$body" = regression ]; then status=fail; fi
        if [ -f "$PROBE_DIR/expected.go" ]; then
            cmp -s "$src/eval/check.go" "$PROBE_DIR/expected.go" || status=fail
        fi
        name=TestHidden ;;
    *)
        test ! -e "$src/eval/hidden_test.go"
        if [ "$body" = broken ]; then status=fail; fi ;;
esac
pkg=github.com/neobinary997/reins/eval
printf '{"Package":"%s","Action":"start"}\n' "$pkg"
printf '{"Package":"%s","Action":"run","Test":"%s"}\n' "$pkg" "$name"
printf '{"Package":"%s","Action":"%s","Test":"%s"}\n' "$pkg" "$status" "$name"
printf '{"Package":"%s","Action":"%s"}\n' "$pkg" "$status"
test "$status" = pass`)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\ntest \"$1\" = archive && cat \"$PROBE_DIR/source.tar\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source.tar"), fixtureArchive(t, tar.Header{}), 0600); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		for name, body := range map[string]string{
			"task.json": `{"fix":"d650177ab104810afeeced0d7ba509c66de782df","package":"eval","paths":["eval"],
				"referenceFiles":["check.go"],"publicTest":"TestPublic","acceptanceTest":"TestHidden","failure":"mismatch"}`,
			"prompt.md": id, "regression.patch": "unused", "acceptance/hidden_test.go": "package eval",
		} {
			if err := writeNewFile(filepath.Join(dir, "benchmarks/coding/testdata", id, name), body); err != nil {
				t.Fatal(err)
			}
		}
	}
	return codingRunner{repo: dir}
}

func TestCodingBatchFinalFiles(t *testing.T) {
	runner := batchFixture(t, "broken", "fixed")
	runner.diagnostics = make(map[string]sampleDiagnostics)
	runner.system = "only change the implementation"
	runner.newModel = func(id string) reins.Model {
		step := 0
		return reins.Model{Name: "probe", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			step++
			last := req.Messages[len(req.Messages)-1]
			if step == 1 {
				if req.System != runner.system || last.Text != id || len(req.Tools) != 5 {
					return reins.Reply{}, errors.New("wrong sample")
				}
				return toolCall("public", "run_tests", "{}"), nil
			}
			if last.Result == nil || last.Result.ErrorKind != "" {
				return reins.Reply{}, errors.New("workspace not reset or intermediate tests failed")
			}
			if step == 2 {
				return toolCall("edit", "edit_file", `{"path":"eval/check.go","old_text":"eval/check.go","new_text":"`+id+`"}`), nil
			}
			return reins.Reply{FinishReason: reins.FinishStop, Text: "All tests passed."}, nil
		}}
	}
	opts := batch.Options{ID: "final", Variant: "probe", Repeats: 2, Parallelism: 2}
	result, err := runner.run(context.Background(), opts)
	if err != nil || len(result.Samples) != 4 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	for i, s := range result.Samples {
		d := runner.diagnostics[s.RunID]
		if !d.matches(s) || d.WorkspaceVersion != 1 || d.FirstPublicPassStep != 0 {
			t.Fatalf("unexpected diagnostics for %s: %+v", s.RunID, d)
		}
		want := eval.CasePassed
		if i%2 == 0 {
			want = eval.CaseFailed
		}
		if s.Round != i/2+1 || s.Status != batch.Completed || s.Outcome != want || s.StopReason != trace.Completed ||
			s.Report == nil || len(s.Report.Results) != 3 || s.Report.Results[2].Status != eval.Pass ||
			s.Report.Summary.ToolsStarted != 2 || s.Input == nil || len(s.Input.Evidence) != 2 {
			t.Fatalf("unexpected sample: %+v, report=%+v", s, s.Report)
		}
	}
	summary, err := result.Summary()
	if err != nil || summary.Totals.Passed != 2 || summary.Totals.Failed != 2 || summary.Totals.Unknown != 0 {
		t.Fatalf("summary: %+v, %v", summary, err)
	}
}

func TestCodingBatchFailures(t *testing.T) {
	runner := batchFixture(t, "abort", "collect", "model", "next")
	provider := errors.New("provider unavailable")
	runner.newModel = func(id string) reins.Model {
		return reins.Model{Name: "probe", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			switch id {
			case "abort":
				return toolCall("public", "run_tests", `{"test":"TestOffline"}`), nil
			case "collect":
				if len(req.Messages) == 1 {
					return toolCall("edit", "edit_file", `{"path":"eval/check.go","old_text":"eval/check.go","new_text":"unavailable"}`), nil
				}
			case "model":
				return reins.Reply{}, provider
			}
			return reins.Reply{FinishReason: reins.FinishStop, Text: "done"}, nil
		}}
	}
	result, err := runner.run(context.Background(), batch.Options{ID: "faults", Variant: "probe"})
	if err != nil || len(result.Samples) != 4 {
		t.Fatalf("samples=%d err=%v", len(result.Samples), err)
	}
	for i, stage := range []batch.Stage{batch.StageRun, batch.StageCollect, batch.StageRun} {
		s := result.Samples[i]
		if s.Status != batch.Errored || s.Outcome != eval.CaseUnknown || len(s.Errors) != 1 ||
			s.Errors[0].Stage != stage || s.Input == nil || s.RunID == "" || s.Report == nil {
			t.Fatalf("%s: %+v", s.CaseID, s)
		}
		if stage == batch.StageRun && len(s.Input.Evidence) != 0 {
			t.Fatalf("collected tests after run error: %s", s.CaseID)
		}
	}
	abort, collect, model, next := result.Samples[0], result.Samples[1], result.Samples[2], result.Samples[3]
	if abort.StopReason != trace.ContextCanceled || !strings.Contains(abort.Errors[0].Err.Error(), "Docker test failed") ||
		!errors.Is(model.Errors[0].Err, provider) || next.Outcome != eval.CasePassed {
		t.Fatalf("lost cause or canceled other samples: %+v", result.Samples)
	}
	if len(collect.Input.Evidence) != 1 || collect.Input.Evidence[0].Name != "public_tests" ||
		collect.Report.Results[1].Status != eval.Pass || collect.Report.Results[2].Status != eval.InsufficientEvidence {
		t.Fatalf("lost partial results: %+v", collect.Report)
	}
}

func TestCodingBatchBudget(t *testing.T) {
	runner := batchFixture(t, "budget")
	runner.newModel = func(string) reins.Model {
		return reins.Model{Name: "probe", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			if len(req.Messages) == 1 {
				return toolCall("files", "list_files", "{}"), nil
			}
			return reins.Reply{FinishReason: reins.FinishStop, Text: "done"}, nil
		}}
	}
	ctx := context.Background()
	runner.maxSteps = 1
	one, err := runner.run(ctx, batch.Options{ID: "one", Variant: "probe"})
	if err != nil || len(one.Samples) != 1 || one.Samples[0].StopReason != trace.StepLimit || one.Samples[0].Outcome != eval.CaseFailed {
		t.Fatalf("limit: %+v, %v", one, err)
	}
	runner.maxSteps = 2
	two, err := runner.run(ctx, batch.Options{ID: "two", Variant: "probe"})
	if err != nil || len(two.Samples) != 1 || two.Samples[0].Outcome != eval.CasePassed {
		t.Fatalf("completion: %+v, %v", two, err)
	}
	if _, err := batch.Compare(one, two); !errors.Is(err, eval.ErrInvalidInput) {
		t.Fatalf("compared unequal budgets: %v", err)
	}
}
