package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	blockFirst := func(file string) reins.Model {
		m := scripted(file)
		next := m.Generate
		m.Generate = func(ctx context.Context, r reins.Request) (reins.Reply, error) {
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
	for _, path := range paths {
		var a archive
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &a) != nil || a.Report.RunID != a.Input.Trace.ID || filepath.Base(path) != a.Report.RunID+".json" || !strings.Contains(s, path) {
			t.Fatalf("wrong archive association for %s", path)
		}
	}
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
	err := runCases(context.Background(), "", &summary, &progress, scenario{"case", m, false, eval.Pass})
	if !errors.Is(err, fail) || !strings.Contains(summary.String(), "stop=model_error") ||
		strings.Contains(progress.String(), "independent tests") || strings.Contains(summary.String()+progress.String(), "private") {
		t.Fatalf("unexpected diagnostics: %v %s %s", err, summary.String(), progress.String())
	}
}
