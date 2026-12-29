package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/eval"
)

func TestParallelReports(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var calls atomic.Int32
	blockFirst := func(file string) reins.Model {
		m := scripted(file)
		next := m.Generate
		m.Generate = func(ctx context.Context, r reins.Request) (reins.Reply, error) {
			calls.Add(1)
			if len(r.Messages) == 1 {
				started <- struct{}{}
				select {
				case <-release:
				case <-ctx.Done():
					return reins.Reply{}, ctx.Err()
				}
			}
			return next(ctx, r)
		}
		return m
	}
	var summary, progress bytes.Buffer
	dir := t.TempDir()
	t.Setenv("TMPDIR", t.TempDir())
	done := make(chan error, 1)
	go func() {
		done <- runCases(ctx, dir, &summary, &progress,
			scenario{"compatible", blockFirst("fixed.go"), false, eval.Pass},
			scenario{"regression", blockFirst("broken.go"), false, eval.Fail})
	}()
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("projects did not start concurrently")
		}
	}
	// Both workers are blocked inside their first model call.
	if summary.Len() != 0 || strings.Count(progress.String(), "step 1 preparing model request") != 2 {
		t.Fatalf("unexpected initial output: %q %q", summary.String(), progress.String())
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if projects, err := filepath.Glob(filepath.Join(os.TempDir(), "reins-csv-*")); err != nil || len(projects) != 0 {
		t.Fatalf("temporary projects still present: %v %v", projects, err)
	}
	s := summary.String()
	if !strings.HasPrefix(s, "[compatible]") || strings.Index(s, "[regression]") < strings.Index(s, "TestCompatibility=pass") ||
		!strings.Contains(s, "first_failure=TestCompatibility") || !strings.Contains(s, "expected regression detected") ||
		strings.Count(s, " acceptance=") != 2 || strings.Count(s, " elapsed=") != 2 || strings.Count(s, "total=") != 1 {
		t.Fatalf("missing or interleaved summaries: %s", s)
	}
	for _, phase := range []string{"preparing run_tests", "run_tests succeeded", "running independent tests", "independent checks finished"} {
		if strings.Count(progress.String(), phase) != 2 {
			t.Fatalf("missing phase %q: %s", phase, progress.String())
		}
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(paths) != 2 {
		t.Fatalf("archives %v: %v", paths, err)
	}
	files := make(map[string][]byte)
	runs := make(map[eval.Status]string)
	for _, path := range paths {
		var a archive
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &a) != nil || a.Report.RunID != a.Input.Trace.ID || filepath.Base(path) != a.Report.RunID+".json" || !strings.Contains(s, path) {
			t.Fatalf("wrong archive association for %s", path)
		}
		files[path] = data
		runs[statuses(a.Report)["TestCompatibility"]] = a.Report.RunID
	}
	index := func(variant string) string {
		t.Helper()
		matches, err := filepath.Glob(filepath.Join(dir, "experiments", variant+"-*.json"))
		if err != nil || len(matches) != 1 {
			t.Fatalf("experiment indexes for %s: %v %v", variant, matches, err)
		}
		data, err := os.ReadFile(matches[0])
		if err != nil {
			t.Fatal(err)
		}
		files[matches[0]] = data
		return matches[0]
	}
	base, candidate := index("compatible"), index("regression")
	// Every successful tool invocation emits a completion line in this fixture.
	log := progress.String()
	if calls.Load() != 8 || strings.Count(log, " succeeded") != 8 {
		t.Fatalf("unexpected model or tool calls: %d %s", calls.Load(), log)
	}
	diff, first := compareSaved(t, base, candidate)
	if _, again := compareSaved(t, base, candidate); first != again {
		t.Fatal("repeated comparison changed")
	}
	csv := diff.Cases[0]
	if csv.CaseID != "csv" || csv.Change != eval.Regressed || csv.Baseline.RunID != runs[eval.Pass] ||
		csv.Candidate.RunID != runs[eval.Fail] || diff.Metrics.InputTokens != (eval.Metric{}) || diff.Metrics.OutputTokens != (eval.Metric{}) {
		t.Fatalf("unexpected CSV comparison: %+v", diff)
	}
	if !slices.Contains(csv.Checks, eval.CheckComparison{
		Name: "TestCompatibility", Required: true, Baseline: eval.CheckPassed, Candidate: eval.CheckFailed,
	}) {
		t.Fatalf("missing compatibility regression: %+v", csv.Checks)
	}
	for _, private := range []string{task, "encoding/csv", "TestCompatibility fail", "model input not captured", "go-test"} {
		if strings.Contains(first, private) {
			t.Fatalf("comparison exposed %q", private)
		}
	}
	reversed, _ := compareSaved(t, candidate, base)
	if reversed.Cases[0].Change != eval.Improved || reversed.Cases[0].Baseline.RunID != runs[eval.Fail] ||
		reversed.Cases[0].Candidate.RunID != runs[eval.Pass] {
		t.Fatalf("unexpected reverse comparison: %+v", reversed)
	}
	if calls.Load() != 8 || progress.String() != log {
		t.Fatal("offline comparison invoked models or tools")
	}
	for path, before := range files {
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("comparison changed %s: %v", path, err)
		}
	}
}

func compareSaved(t *testing.T, base, candidate string) (eval.Comparison, string) {
	t.Helper()
	var out bytes.Buffer
	if err := compareArchives(&out, base, candidate, false); err != nil {
		t.Fatal(err)
	}
	var diff eval.Comparison
	if err := json.Unmarshal(out.Bytes(), &diff); err != nil || len(diff.Cases) != 1 {
		t.Fatalf("unexpected comparison: %s %v", out.String(), err)
	}
	return diff, out.String()
}

func TestFailedRunProgress(t *testing.T) {
	var summary, progress bytes.Buffer
	fail := errors.New("failed model")
	m := reins.Model{Name: "scripted", Generate: func(_ context.Context, r reins.Request) (reins.Reply, error) {
		if len(r.Messages) > 1 {
			return reins.Reply{}, fail
		}
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "private", Name: "private\n", Arguments: json.RawMessage("{}")}}}, nil
	}}
	dir := t.TempDir()
	err := runCases(context.Background(), dir, &summary, &progress, scenario{"case", m, false, eval.Pass})
	if !errors.Is(err, fail) || !strings.Contains(summary.String(), "stop=model_error") ||
		strings.Contains(progress.String(), "independent tests") || strings.Contains(summary.String()+progress.String(), "private") {
		t.Fatalf("unexpected diagnostics: %v %s %s", err, summary.String(), progress.String())
	}
	if err := runCases(context.Background(), dir, &summary, &progress, scenario{"case", m, false, eval.Pass}); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	indexes, err := filepath.Glob(filepath.Join(dir, "experiments", "case-*.json"))
	if err != nil || len(indexes) != 2 {
		t.Fatalf("interrupted experiment indexes: %v %v", indexes, err)
	}
	for _, path := range indexes {
		data, err := os.ReadFile(path)
		var index struct {
			Runs []struct{ RunID string }
		}
		if err != nil || json.Unmarshal(data, &index) != nil || len(index.Runs) != 1 || index.Runs[0].RunID == "" ||
			!strings.Contains(summary.String(), index.Runs[0].RunID) {
			t.Fatalf("missing interrupted run in %s: %s %v", path, data, err)
		}
	}
	diff, _ := compareSaved(t, indexes[0], indexes[1])
	csv := diff.Cases[0]
	if csv.Change != eval.Inconclusive || len(csv.Checks) == 0 ||
		csv.Checks[0].Baseline != eval.MissingReport || csv.Checks[0].Candidate != eval.MissingReport {
		t.Fatalf("unexpected interrupted comparison: %+v", csv)
	}
}
