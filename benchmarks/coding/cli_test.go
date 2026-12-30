package coding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
)

func cliFixture(t *testing.T) string {
	t.Helper()
	repo := batchFixture(t, "probe").repo
	const git = `#!/bin/sh
case "$1" in
    archive) cat "$PROBE_DIR/source.tar" ;;
    show) echo "${REPAIR:-fixed}" ;;
    *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(repo, "git"), []byte(git), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REPAIR", "fixed")
	return repo
}

func TestCodingCLI(t *testing.T) {
	ctx := context.Background()
	repo := cliFixture(t)
	run := func(args ...string) string {
		t.Helper()
		var b bytes.Buffer
		if err := RunCLI(ctx, repo, args, &b); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, b.String())
		}
		return b.String()
	}
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	base := filepath.Join(dir, "out", "base.json")
	candidate := filepath.Join(dir, "candidate.json")
	if err := writeNewFile(config, `{"scripted":"reference","repeats":2,"parallelism":1,"maxSteps":8,"timeout":"1m"}`); err != nil {
		t.Fatal(err)
	}
	args := []string{"run", "-config", config, "-out", base}
	summary := run(args...)
	if !strings.Contains(summary, "planned=2 covered=2 passed=2 failed=0 unknown=0") {
		t.Fatal(summary)
	}
	raw := read(t, base)
	if bytes.Contains(raw, []byte("TestHidden")) || bytes.Contains(raw, []byte(`"inputs"`)) ||
		bytes.Contains(raw, []byte("eval/check.go")) || bytes.Contains(raw, []byte("old_text")) {
		t.Fatal("private evidence persisted by default")
	}
	if strings.Count(summary, "workspace_version=1 repeated_tests=0 read_bytes=13 repeated_read_bytes=0 first_public_pass_step=3 steps_after_public_pass=1 read_calls=1 rereads=0 exact_rereads=0") != 2 {
		t.Fatalf("missing per-round diagnostics: %s", summary)
	}
	if err := RunCLI(ctx, repo, args, io.Discard); !errors.Is(err, os.ErrExist) || !bytes.Equal(raw, read(t, base)) {
		t.Fatalf("overwrote archive: %v", err)
	}
	t.Setenv("REPAIR", "broken")
	run("run", "-config", config, "-out", candidate, "-inputs")
	info, err := os.Stat(candidate)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("archive permissions: %v %v", info, err)
	}
	var a experimentArchive
	if err := readJSON(candidate, &a); err != nil || len(a.Inputs) != 2 || a.Config.MaxSteps != 8 || a.Config.Timeout != "1m" {
		t.Fatalf("missing inputs or configuration: %v", err)
	}
	for _, sample := range a.Batch.Samples {
		in := a.Inputs[sample.RunID]
		if in == nil || len(in.Evidence) != 2 || len(in.Trace.Steps) == 0 || in.Case.Input != "probe" {
			t.Fatal("missing private observations")
		}
	}

	// Offline commands must work without the project, Git or Docker.
	repo = filepath.Join(dir, "absent")
	t.Setenv("PATH", repo)
	if got := run("summary", base); got != summary {
		t.Fatalf("different restored summary: %s", got)
	}
	var stats batch.Summary
	if err := json.Unmarshal([]byte(run("summary", "-json", candidate)), &stats); err != nil || stats.Totals.Failed != 2 {
		t.Fatalf("summary: %+v %v", stats, err)
	}
	if got := run("compare", base, candidate); strings.Count(got, "change=regressed public_tests=pass->fail") != 2 || strings.Contains(got, "model_calls=") {
		t.Fatal(got)
	}
	var diff batch.Comparison
	if err := json.Unmarshal([]byte(run("compare", "-json", base, candidate)), &diff); err != nil || diff.Rates.Pairs != 2 || diff.Totals.Regressed != 2 {
		t.Fatalf("comparison: %+v %v", diff.Totals, err)
	}
	if err := RunCLI(ctx, repo, []string{"compare", base, base}, io.Discard); !errors.Is(err, eval.ErrInvalidInput) {
		t.Fatalf("compared a batch to itself: %v", err)
	}
}

func TestCodingCLIIncomplete(t *testing.T) {
	repo := cliFixture(t)
	t.Setenv("REPAIR", "unavailable")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, tc := range []struct{ name, want string }{
		{"partial", "error_stage=collect"},
		{"canceled", "status=not_started"},
	} {
		path := filepath.Join(repo, tc.name+".json")
		if tc.name == "canceled" {
			cancel()
		}
		var out bytes.Buffer
		err := RunCLI(ctx, repo, []string{"run", "-config", "configs/reference.json", "-out", path, "-inputs"}, &out)
		if err == nil || (ctx.Err() != nil && !errors.Is(err, context.Canceled)) || !strings.Contains(out.String(), tc.want) {
			t.Fatalf("expected partial batch: %s %v", out.String(), err)
		}
		got, err := loadExperiment(path)
		if err != nil || len(got.Samples) != 1 || got.Samples[0].Outcome != eval.CaseUnknown {
			t.Fatalf("missing interrupted plan: %+v %v", got, err)
		}
		if tc.name == "partial" {
			var a experimentArchive
			if err := readJSON(path, &a); err != nil || len(a.Inputs[got.Samples[0].RunID].Evidence) != 1 {
				t.Fatalf("missing public test evidence: %v", err)
			}
		}
	}
}

func TestCodingCLIValidation(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	path := filepath.Join(dir, "out.json")
	template := string(read(t, "configs/reference.json"))
	for _, body := range []string{
		template + "{}",
		strings.Replace(template, "{", `{"apiKey":"secret",`, 1),
		strings.Replace(template, "{", `{"repeats":2,`, 1),
		strings.Replace(template, "reference", "unknown", 1),
		strings.Replace(template, `"repeats": 1`, `"repeats": null`, 1),
		strings.Replace(template, "5m", "0s", 1),
	} {
		if err := os.WriteFile(config, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		err := RunCLI(context.Background(), dir, []string{"run", "-config", config, "-out", path}, io.Discard)
		if err == nil || strings.Contains(err.Error(), "testdata") || strings.Contains(err.Error(), "secret") {
			t.Fatalf("invalid config reached the runner or exposed contents: %v", err)
		}
	}
	for _, args := range [][]string{nil, {"run"}, {"run", "-config", config}, {"summary", "-inputs", path}, {"compare", path}, {"live"}} {
		if err := RunCLI(context.Background(), dir, args, io.Discard); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid input created an archive: %v", err)
	}
}
