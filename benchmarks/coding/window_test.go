//go:build !reins_pre_window

package coding

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
	"github.com/neobinary997/reins/window"
)

func TestLongLogWindow(t *testing.T) {
	t.Run("fixture", func(t *testing.T) {
		repo := cliFixture(t)
		dir := filepath.Join(repo, "benchmarks/coding/testdata")
		if err := os.Rename(filepath.Join(dir, "probe"), filepath.Join(dir, longLogSource)); err != nil {
			t.Fatal(err)
		}
		// The fixture's independent check compares the final file byte for byte.
		if err := os.WriteFile(filepath.Join(repo, "expected.go"), []byte("fixed\n"), 0600); err != nil {
			t.Fatal(err)
		}
		checkLongLogWindow(t, repo)
	})
	if os.Getenv("REINS_TEST_HISTORY") == "1" {
		t.Run("historical", func(t *testing.T) {
			useHostLongLogTests(t)
			checkLongLogWindow(t, "../..")
		})
	}
	if os.Getenv("REINS_TEST_DOCKER") == "1" {
		t.Run("docker", func(t *testing.T) { checkLongLogWindow(t, "../..") })
	}
}

func checkLongLogWindow(t *testing.T, repo string) {
	t.Helper()
	ctx := context.Background()
	var cfg experimentConfig
	if err := readJSON("configs/long-log-reference.json", &cfg); err != nil {
		t.Fatal(err)
	}
	opts, err := cfg.options()
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := suiteTasks(filepath.Join(repo, "benchmarks/coding/testdata"), cfg.Suite)
	if err != nil || len(tasks) != 1 || tasks[0].ID != longLogCase {
		t.Fatalf("tasks=%v err=%v", tasks, err)
	}
	spec := tasks[0]
	log := incidentLog()
	policy := incidentWindow()
	lost := func(_ context.Context, req reins.Request) ([]reins.Message, error) {
		if len(req.Messages) == 5 {
			req.Messages[2].Result.Content = log[:1024] + "[omitted]" + log[len(log)-1024:]
		}
		return req.Messages, nil
	}

	var full requestMetrics
	for _, tc := range []struct {
		name    string
		prepare func(context.Context, reins.Request) ([]reins.Message, error)
		calls   int
	}{
		{"full", nil, 5},
		{"lost", lost, 3},
		{"window", policy.Prepare, 5},
	} {
		w, err := spec.workspace(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		model, err := scriptedModel(ctx, repo, spec, w, cfg.Scripted)
		if err != nil {
			t.Fatal(err)
		}
		generate := model.Generate
		var sent int64
		var calls, prepared, logBytes int
		model.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) {
			data, err := json.Marshal(req)
			if err != nil {
				return reins.Reply{}, err
			}
			sent += int64(len(data))
			calls++
			if calls > 1 {
				body := req.Messages[2].Result.Content
				logBytes = len(body)
				switch {
				case calls == 2 || tc.name == "full":
					if body != log {
						t.Errorf("%s: original log changed at call %d", tc.name, calls)
					}
				case tc.name == "lost":
					if hasIncident(req.Messages) {
						t.Error("negative control retained the incident")
					}
				case tc.name == "window":
					if len(body) >= len(log) || !hasIncident(req.Messages) || strings.Count(body, "[... omitted ...]") != 2 {
						t.Errorf("invalid excerpt at call %d: %d bytes", calls, len(body))
					}
				}
			}
			return generate(ctx, req)
		}
		r := codingRunner{repo: repo, suite: cfg.Suite, maxSteps: cfg.MaxSteps,
			diagnostics: make(map[string]sampleDiagnostics),
			newModel:    func(string) reins.Model { return model },
			prepareMessages: func(ctx context.Context, req reins.Request) ([]reins.Message, error) {
				prepared++
				if len(req.Messages) > 1 && req.Messages[2].Result.Content != log {
					t.Errorf("%s: preparation %d lost the original tool result", tc.name, prepared)
				}
				if tc.prepare == nil {
					return req.Messages, nil
				}
				return tc.prepare(ctx, req)
			},
		}
		opts.ID, opts.Variant = tc.name, tc.name
		result, err := r.run(ctx, opts)
		if err != nil || len(result.Samples) != 1 {
			t.Fatalf("%s: err=%v samples=%d", tc.name, err, len(result.Samples))
		}
		s := result.Samples[0]
		d := r.diagnostics[s.RunID]
		if calls != tc.calls || prepared != calls || d.Requests == nil || d.Requests.Calls != calls || d.Requests.After != sent || d.Reads == nil || d.Reads.Calls != 2 {
			t.Fatalf("%s: calls=%d prepared=%d sent=%d diagnostics=%+v", tc.name, calls, prepared, sent, d)
		}
		m := *d.Requests
		t.Logf("%s: %s %s, log=%d bytes, SDK requests=%+v", tc.name, s.StopReason, s.Outcome, logBytes, m)
		if tc.name == "lost" {
			if s.StopReason != trace.ModelError || s.Outcome != eval.CaseUnknown || len(s.Errors) != 1 ||
				!strings.Contains(s.Errors[0].Err.Error(), "incident diagnostic lost before edit") || d.WorkspaceVersion != 0 || m.Changed != 1 {
				t.Fatalf("lost: %+v", s)
			}
			continue
		}
		if s.Status != batch.Completed || s.StopReason != trace.Completed || s.Outcome != eval.CasePassed ||
			s.Report == nil || len(s.Report.Results) != 3 || s.Report.Results[1].Status != eval.Pass ||
			s.Report.Results[2].Status != eval.Pass || d.WorkspaceVersion != 1 || s.Report.Summary.ToolsStarted != 4 {
			t.Fatalf("%s: sample=%+v report=%+v", tc.name, s, s.Report)
		}
		if tc.name == "full" {
			full = m
			if m.Changed != 0 || m.Before != m.After {
				t.Fatalf("full: %+v", m)
			}
		} else if m.Changed != 3 || m.After >= m.Before || m.After >= full.After {
			t.Fatalf("window=%+v full=%+v", m, full)
		}
	}
}

func incidentWindow() window.Policy {
	excerpt := window.Excerpt(1, func(line string) bool { return strings.Contains(line, "ERROR") })
	return window.Policy{Limit: 16 << 10, Reserve: 1024, Tools: map[string]window.Reducer{
		"read_file": func(ctx context.Context, r window.Result) (string, error) {
			if string(r.Call.Arguments) != `{"path":"incident.log"}` {
				return "", nil
			}
			return excerpt(ctx, r)
		},
	}}
}
