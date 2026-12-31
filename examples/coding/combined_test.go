//go:build !reins_pre_repeat && !reins_pre_window

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/repeat"
	"github.com/neobinary997/reins/trace"
	"github.com/neobinary997/reins/window"
)

const combinedDiagnostic = "ERROR TestCSV: quoted comma split the customer name"

// The receiver reports ten synthetic tokens per request. The only change
// between the two runs is whether the summary still fits the run budget.
func TestCombinedPolicies(t *testing.T) {
	cache := t.TempDir()
	var prefix []string
	for _, tc := range []struct {
		name     string
		budget   int64
		stop     trace.StopReason
		requests int
	}{
		{"summary", 70, trace.Completed, 7},
		{"exhausted", 60, trace.TokenLimit, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, timeout := context.WithTimeout(context.Background(), 5*time.Minute)
			defer timeout()
			ctx, abort := context.WithCancelCause(ctx)
			defer abort(nil)
			p, err := prepare(t.TempDir(), os.Getenv("REINS_TEST_DOCKER") == "1")
			if err != nil {
				t.Fatal(err)
			}
			if p.isolated {
				p.warmCache(ctx, cache)
				if err := p.preflight(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := seedContextFile(p, "revision"); err != nil {
				t.Fatal(err)
			}
			source := func() string {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(p.dir, "parser.go"))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			original := source()
			fixed, err := fixture.ReadFile("testdata/fixed.go")
			if err != nil {
				t.Fatal(err)
			}
			updated := string(fixed) + `// Example: client-409,"Lo, Ari"` + "\n"
			noise := strings.Repeat("INFO checking another input record with no reported failure\n", 200)
			log := noise + combinedDiagnostic + "\n" + noise
			model, received := combinedModel(t, original, log, updated)
			requests := func() int { return len(received()) }

			// Record real invocations separately from the trace. Only the pinned
			// repair may be written to the temporary project and executed locally.
			store := newSnapshotStore(256)
			tools := append(p.tools(abort), store.tool(), reins.Tool{
				Definition: reins.ToolDefinition{Name: "read_log", Description: "Read the original CSV failure log.", Parameters: json.RawMessage(`{"type":"object"}`)},
				Execute:    func(context.Context, json.RawMessage) (string, error) { return log, nil },
			})
			var invoked []string
			for i, tool := range tools {
				tools[i].Execute = func(ctx context.Context, args json.RawMessage) (string, error) {
					name := tool.Definition.Name
					invoked = append(invoked, name)
					if name == "run_tests" && source() != updated {
						t.Fatal("tested an unexpected source version")
					}
					return tool.Execute(ctx, args)
				}
			}
			agent, err := reins.New(model, tools...)
			if err != nil {
				t.Fatal(err)
			}
			var reports []window.Report
			trim := window.Policy{Limit: 18 << 10, Reserve: 1024,
				Tools:   map[string]window.Reducer{"read_log": window.Excerpt(1, func(line string) bool { return strings.Contains(line, "ERROR") })},
				Observe: func(r window.Report) { reports = append(reports, r) },
			}
			// Every test is checked against exactly the same approved source above.
			repeats := repeat.Policy{Classify: func(r repeat.Result) repeat.Fact {
				if r.Call.Name != "run_tests" {
					return repeat.Fact{}
				}
				return repeat.Fact{Operation: "package tests", Outcome: r.Content, Progress: "approved repair"}
			}}
			hints := 0
			opts := reins.RunOptions{
				System: combinedSystem, MaxSteps: 8, MaxTokens: tc.budget, Revision: "csv-combined-v1",
				Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()},
				CheckTool: func(_ context.Context, c reins.ToolCall) (bool, error) {
					if c.Name != "write_file" {
						return true, nil
					}
					var a struct{ Content string }
					if json.Unmarshal(c.Arguments, &a) != nil || a.Content != updated {
						return false, errors.New("unexpected repair")
					}
					return false, reins.ErrApprovalRequired
				},
				PrepareMessages: trim.Prepare,
				DecisionHint: func(ctx context.Context, d reins.DecisionInput) string {
					if len(d.Messages) > 4 && d.Messages[4].Result.Content != log {
						t.Fatal("detector received an excerpt")
					}
					hint := repeats.Hint(ctx, d)
					if hint != "" {
						hints++
					}
					return hint
				},
			}
			s := agent.NewSession()
			paused, err := s.RunWith(ctx, task, opts)
			if err != nil || paused.Pause == nil || paused.Pause.Call == nil || paused.Pause.Call.Name != "write_file" ||
				paused.Trace.StopReason != trace.AwaitingApproval || paused.Trace.Status != trace.Paused || paused.Trace.Summary().ToolsStarted != 2 ||
				paused.Usage.InputTokens != 24 || paused.Usage.OutputTokens != 6 || requests() != 3 || !slices.Equal(invoked, []string{"read_file", "read_log"}) ||
				source() != original || len(s.History()) != 0 {
				t.Fatalf("before approval: requests=%d tools=%v stop=%s err=%v", requests(), invoked, paused.Trace.StopReason, err)
			}

			// Use an empty session and inherit the limits from the file checkpoint.
			s = agent.NewSession()
			opts.MaxTokens, opts.MaxSteps = 0, 0
			done, err := s.Resume(ctx, paused.Pause.ID, reins.Approve, opts)
			if err != nil || done.Pause != nil || done.Trace.ID != paused.Trace.ID || done.Trace.StopReason != tc.stop ||
				done.Trace.MaxTokens != tc.budget || requests() != tc.requests || len(reports) != tc.requests || hints != tc.requests-6 || source() != updated {
				t.Fatalf("resume: stop=%s requests=%d hints=%d err=%v", done.Trace.StopReason, requests(), hints, err)
			}
			expected := []string{"read_file", "read_log", "write_file", "run_tests", "run_tests", "run_tests"}
			if !slices.Equal(invoked, expected) {
				t.Fatalf("tool executions %v", invoked)
			}
			checkCombinedTrace(t, done, tc.requests, expected)
			// The budget must not change any request before the extra decision.
			if tc.stop == trace.Completed {
				prefix = received()[:6]
			} else if prefix != nil && !slices.Equal(prefix, received()) {
				t.Fatal("the two budgets produced different requests before the cutoff")
			}
			// The log must reach the decision immediately after its read in full.
			// From the first post-edit decision on, its excerpt must fit the target.
			for i, r := range reports {
				if i < 3 && r.Changed != 0 || i == 2 && r.After <= r.Target || i >= 3 && (r.Changed != 1 || r.After > r.Target || r.Before-r.After < len(noise)) {
					t.Fatalf("window at step %d: %+v", i+1, r)
				}
			}
			turns := s.History()
			if len(turns) != 1 || turns[0].RunID != done.Trace.ID || !reflect.DeepEqual(turns[0].Messages, done.Messages) ||
				done.Messages[2].Result.Content != original || done.Messages[4].Result.Content != log {
				t.Fatal("lost original history after approval")
			}
			if tc.stop == trace.Completed {
				if done.Trace.Status != trace.Succeeded || done.Output != combinedSummary {
					t.Fatal("missing final summary")
				}
			} else if done.Trace.Status != trace.Stopped || done.Output != "" || done.Messages[len(done.Messages)-1].Role != reins.RoleTool {
				t.Fatal("budget stop did not end on a completed tool batch")
			}

			// A new run has its own budget. Keep both the log excerpt and a scoped
			// reference in the request, never re-execute a historical read or write.
			trim.Tools["read_file"] = store.archiveFirstTurn(turns[0])
			trim.Strict = true
			follow, err := s.RunWith(ctx, revisionTask, reins.RunOptions{
				System: combinedSystem, MaxSteps: 2, MaxTokens: 20, PrepareMessages: trim.Prepare, DecisionHint: repeats.Hint,
				CheckTool: func(_ context.Context, c reins.ToolCall) (bool, error) { return c.Name == "read_snapshot", nil },
			})
			if err != nil || follow.Trace.ID == done.Trace.ID || follow.Trace.StopReason != trace.Completed || follow.Trace.MaxTokens != 20 ||
				requests() != tc.requests+2 || !slices.Equal(invoked, append(expected, "read_snapshot")) || source() != updated {
				t.Fatalf("follow-up: stop=%s requests=%d tools=%v err=%v", follow.Trace.StopReason, requests(), invoked, err)
			}
			if follow.Output != revisionAnswer {
				t.Fatal("incorrect CSV records or chronological order")
			}
			checkCombinedTrace(t, follow, 2, []string{"read_snapshot"})
			for _, body := range received()[tc.requests:] {
				if strings.Contains(body, combinedSummary) != (tc.stop == trace.Completed) {
					t.Fatal("follow-up lost or invented the summary")
				}
			}
			if len(reports) != tc.requests+2 || reports[tc.requests].Changed != 2 || reports[tc.requests+1].Changed != 2 {
				t.Fatal("expected an archived read and a log excerpt in both follow-up requests")
			}
			history := s.History()
			if len(history) != 2 || !reflect.DeepEqual(history[0], turns[0]) || history[1].RunID != follow.Trace.ID ||
				!successfulResult(follow.Messages[2].Result) || follow.Messages[2].Result.Content != oldExample {
				t.Fatal("incorrect snapshot or committed history")
			}

			evidence, err := collectCSV(ctx, p, done.Trace.ID)
			if err != nil {
				t.Fatal(err)
			}
			report, err := evaluate(ctx, eval.Input{Case: eval.Case{ID: "combined", Input: task}, Trace: done.Trace, Evidence: evidence})
			if err != nil || !matchesAcceptance(report, eval.Pass) {
				t.Fatalf("final file acceptance: %v %v", statuses(report), err)
			}
			t.Logf("stop=%s requests=%d tokens=%d+%d tools=%d hints=%d follow-up requests=2 TestCSV=pass TestCompatibility=pass", done.Trace.StopReason, tc.requests, done.Usage.InputTokens, done.Usage.OutputTokens, len(expected), hints)
		})
	}
}

func checkCombinedTrace(t *testing.T, r reins.Result, calls int, names []string) {
	t.Helper()
	s := r.Trace.Summary()
	if r.Trace.EndedAt.IsZero() || s.ModelCalls != calls || s.Steps != calls || s.Attempts != calls ||
		s.ToolCalls != len(names) || s.ToolsStarted != len(names) || r.Usage != s.Usage || !s.Usage.InputComplete || !s.Usage.OutputComplete ||
		s.Usage.InputTokens != int64(calls*8) || s.Usage.OutputTokens != int64(calls*2) {
		t.Fatalf("summary %+v", s)
	}
	for i, step := range r.Trace.Steps {
		if step.RunID != r.Trace.ID || step.Number != i+1 || step.Status != trace.Succeeded || step.ModelCall.StepID != step.ID ||
			step.ModelCall.Status != trace.Succeeded || len(step.ModelCall.Attempts) != 1 || step.ModelCall.Attempts[0].Status != trace.Succeeded {
			t.Fatalf("incomplete step %d", i+1)
		}
		if i >= len(names) {
			if len(step.ToolCalls) != 0 {
				t.Fatal("unexpected final tool")
			}
			continue
		}
		if len(step.ToolCalls) != 1 {
			t.Fatalf("unexpected tool batch at step %d", i+1)
		}
		c := step.ToolCalls[0]
		approval := ""
		if c.Name == "write_file" {
			approval = "approved"
		}
		if c.Name != names[i] || c.Status != trace.Succeeded || c.StartedAt.IsZero() || c.StepID != step.ID || c.ResultSource != "tool" ||
			c.Approval != approval || c.Arguments.State != trace.NotCaptured || c.Result.State != trace.NotCaptured {
			t.Fatalf("tool trace at step %d: %s %s", i+1, c.Name, c.Status)
		}
	}
	raw, err := json.Marshal(r.Trace)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{combinedSystem, "client-731", "client-409", "ERROR TestCSV", "Tests passed.", "recorded progress", combinedSummary} {
		if strings.Contains(string(raw), v) {
			t.Fatal("default trace contains private content")
		}
	}
}
