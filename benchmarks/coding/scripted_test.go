package coding

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
)

func TestScriptedModel(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROBE_GIT", git)
	t.Setenv("PATH", repo+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(repo, "git"), []byte(`#!/bin/sh
if [ "$1" = show ]; then
    test "$2" = "fix:eval/check.go" || exit 1
    echo reference
else
    exec "$PROBE_GIT" "$@"
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	spec := task{ID: "probe", Prompt: "repair", Fix: "fix", Package: "eval", ReferenceFiles: []string{"check.go"}}
	patch := filepath.Join(repo, "benchmarks", "coding", "testdata", spec.ID, "regression.patch")
	if err := writeNewFile(patch, `--- a/eval/check.go
+++ b/eval/check.go
@@ -1 +1 @@
-original
+regression
`); err != nil {
		t.Fatal(err)
	}
	const path = "eval/check.go"
	w := &workspace{pkg: "eval", files: map[string]string{path: "original\n"}}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := scriptedModel(canceled, repo, spec, w, "reference"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled preparation: %v", err)
	}
	for _, variant := range []string{"reference", "regression"} {
		model, err := scriptedModel(ctx, repo, spec, w, variant)
		if err != nil || w.files[path] != "original\n" {
			t.Fatalf("%s: workspace=%v err=%v", variant, w.files, err)
		}
		req := reins.Request{Messages: []reins.Message{{Text: spec.Prompt}}}
		if _, err := model.Generate(canceled, req); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled generation: %v", err)
		}
		for _, name := range []string{"read_file", "edit_file", "run_tests"} {
			reply, err := model.Generate(ctx, req)
			if err != nil || len(reply.Calls) != 1 || reply.Calls[0].Name != name {
				t.Fatalf("%s: reply=%+v err=%v", variant, reply, err)
			}
			call := reply.Calls[0]
			if name == "run_tests" {
				// A failing test is a valid measurement of the scripted edit.
				req.Messages = append(req.Messages, reins.Message{Result: &reins.ToolResult{
					CallID: call.ID, Content: "Tests failed.", ErrorKind: "tool_error",
				}})
				last, err := model.Generate(ctx, req)
				if err != nil || last.FinishReason != reins.FinishStop || last.Text != "Tests failed." {
					t.Fatalf("failed test became a model error: %+v %v", last, err)
				}
				break
			}
			content, err := executeFileTool(ctx, w, name, string(call.Arguments))
			if err != nil {
				t.Fatal(err)
			}
			req.Messages = append(req.Messages, reins.Message{Result: &reins.ToolResult{CallID: call.ID, Content: content}})
		}
		if w.files[path] != variant+"\n" {
			t.Fatalf("unexpected edit: %v", w.files)
		}
		w.files[path] = "original\n"
	}
	if err := os.WriteFile(patch, []byte("invalid patch"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := scriptedModel(ctx, repo, spec, w, "regression"); err == nil {
		t.Fatal("accepted invalid patch")
	}
	entries, err := os.ReadDir(scratch)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "reins-coding-") {
			t.Fatalf("temporary copy left behind: %s", entry.Name())
		}
	}
}
