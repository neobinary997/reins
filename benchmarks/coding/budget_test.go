package coding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestBudgetCLIStopsBeforeNextRequest(t *testing.T) {
	for _, tc := range []struct {
		name, limit, output string
		calls               int
		reason              error
	}{
		{"exact", "10", "1", 2, errBudgetExhausted},
		{"overshoot", "4", "1", 1, errBudgetExhausted},
		{"partial usage", "50", "null", 1, errUsageUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				n := calls.Add(1)
				if int(n) > tc.calls {
					t.Error("unexpected downstream request")
					http.Error(w, "unexpected", 500)
					return
				}
				fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"read-%d","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"eval/check.go\"}"}}]}}],"usage":{"prompt_tokens":4,"completion_tokens":%s}}`, n, tc.output)
			}))
			defer server.Close()
			t.Setenv("DASHSCOPE_BASE_URL", server.URL)
			t.Setenv("DASHSCOPE_API_KEY", liveTestKey)
			repo := batchFixture(t, "one", "two").repo
			config, path := filepath.Join(repo, "config.json"), filepath.Join(repo, "batch.json")
			if err := writeNewFile(config, liveTestConfig); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			err := runCLI(context.Background(), repo, []string{"run", "-live", "-max-tokens", tc.limit, "-config", config, "-out", path, "-json", "-inputs"}, &stdout, &stderr)
			if !errors.Is(err, tc.reason) || int(calls.Load()) != tc.calls {
				t.Fatalf("calls=%d err=%v stderr=%s", calls.Load(), err, stderr.String())
			}
			var stats batch.Summary
			if err := json.Unmarshal(stdout.Bytes(), &stats); err != nil || stats.Totals.Unknown != 2 || stats.Totals.Covered != 0 ||
				!strings.Contains(stderr.String(), "planned=2 max_decisions=16") || strings.Count(stderr.String(), "attempts=1") != tc.calls ||
				!strings.Contains(stderr.String(), "budget_event="+tc.reason.Error()) {
				t.Fatalf("stdout=%s stderr=%s", stdout.String(), stderr.String())
			}
			var a experimentArchive
			r, err := a.load(path)
			if err != nil || len(r.Samples) != 2 || r.Samples[1].Status != batch.NotStarted || len(a.Diagnostics) != 1 || len(a.Inputs) != 1 {
				t.Fatalf("unexpected partial plan: %+v %v", r, err)
			}
			s := r.Samples[0]
			d := a.Diagnostics[s.RunID]
			in := a.Inputs[s.RunID]
			if s.Outcome != eval.CaseUnknown || s.StopReason != trace.ContextCanceled || s.Report == nil || in == nil || len(in.Evidence) != 0 {
				t.Fatalf("unexpected interrupted run: %+v", s)
			}
			// JSON timestamps omit the monotonic clock used for live duration.
			for _, summary := range []trace.Summary{in.Trace.Summary(), s.Report.Summary} {
				if summary.Attempts != tc.calls || summary.Steps != tc.calls || summary.ModelCalls != tc.calls ||
					summary.ToolsStarted != tc.calls || summary.Usage != a.Budget.Usage {
					t.Fatalf("calls=%d summary=%+v", tc.calls, summary)
				}
			}
			if d.BudgetEvent != tc.reason.Error() || d.ReadBytes != int64(tc.calls*13) ||
				d.RepeatedReadBytes != int64((tc.calls-1)*13) ||
				a.Budget.InputTokens != int64(tc.calls*4) || !a.Budget.InputComplete || a.Budget.OutputComplete != (tc.output != "null") {
				t.Fatalf("lost evidence: %+v diagnostics=%+v budget=%+v", s, d, a.Budget)
			}
			raw := string(read(t, path))
			for _, secret := range []string{liveTestKey, server.URL, "eval/check.go"} {
				if strings.Contains(raw+stderr.String(), secret) {
					t.Fatalf("leaked %q", secret)
				}
			}
		})
	}
}

func attemptWithUsage(in, out int64) reins.Attempt {
	return reins.Attempt{InputTokens: &in, OutputTokens: &out}
}

func TestBudgetAttempts(t *testing.T) {
	failed := attemptWithUsage(3, 1)
	failed.Err = errors.New("provider failed")
	for _, tc := range []struct {
		name     string
		attempts []reins.Attempt
		err      error
		want     trace.Usage
		reason   error
	}{
		{"retry", []reins.Attempt{failed, attemptWithUsage(4, 2)}, nil, trace.Usage{InputTokens: 7, OutputTokens: 3, InputComplete: true, OutputComplete: true}, errBudgetExhausted},
		{"failed call", []reins.Attempt{failed}, failed.Err, trace.Usage{InputTokens: 3, OutputTokens: 1, InputComplete: true, OutputComplete: true}, nil},
		{"missing successful attempt", []reins.Attempt{failed}, nil, trace.Usage{InputTokens: 3, OutputTokens: 1}, errUsageUnknown},
		{"zero", []reins.Attempt{attemptWithUsage(0, 0)}, nil, trace.Usage{InputComplete: true, OutputComplete: true}, nil},
		{"no attempts", nil, nil, trace.Usage{}, errUsageUnknown},
		{"missing input", []reins.Attempt{{OutputTokens: failed.OutputTokens}, attemptWithUsage(2, 0)}, nil, trace.Usage{InputTokens: 2, OutputTokens: 1, OutputComplete: true}, errUsageUnknown},
		{"negative", []reins.Attempt{failed, attemptWithUsage(1, -2)}, nil, trace.Usage{InputTokens: 4, OutputTokens: 1, InputComplete: true}, errUsageUnknown},
		{"overflow", []reins.Attempt{failed, attemptWithUsage(math.MaxInt64, 1)}, nil, trace.Usage{InputTokens: math.MaxInt64, OutputTokens: 2, OutputComplete: true}, errUsageUnknown},
		{"sum overflow", []reins.Attempt{attemptWithUsage(1, math.MaxInt64)}, nil, trace.Usage{InputTokens: 1, OutputTokens: math.MaxInt64, InputComplete: true, OutputComplete: true}, errUsageUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBudget(10, io.Discard)
			calls := 0
			m := b.wrap(reins.Model{Generate: func(context.Context, reins.Request) (reins.Reply, error) {
				calls++
				return reins.Reply{Attempts: tc.attempts}, tc.err
			}}, &sampleProgress{step: 1}, &sampleDiagnostics{})
			reply, err := m.Generate(context.Background(), reins.Request{})
			if !errors.Is(err, tc.err) || len(reply.Attempts) != len(tc.attempts) || b.Usage != tc.want || b.stop() != tc.reason {
				t.Fatalf("err=%v usage=%+v reason=%v", err, b.Usage, b.stop())
			}
			if tc.reason != nil {
				reply, err = m.Generate(context.Background(), reins.Request{})
				if !errors.Is(err, tc.reason) || calls != 1 || len(reply.Attempts) != 0 {
					t.Fatalf("calls=%d err=%v reply=%+v", calls, err, reply)
				}
			}
		})
	}
}

func TestBudgetBatchBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name           string
		repeats, calls int
		tools          bool
		want           eval.Outcome
	}{
		{"final answer", 2, 2, false, eval.CasePassed},
		{"unstarted round", 3, 2, false, eval.CasePassed},
		{"step limit", 1, 1, true, eval.CaseFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := batchFixture(t, "one")
			r.maxSteps = 1
			var progress bytes.Buffer
			r.budget = newBudget(10, &progress)
			r.diagnostics = make(map[string]sampleDiagnostics)
			calls := 0
			r.newModel = func(string) reins.Model {
				return reins.Model{Name: "probe", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
					calls++
					reply := reins.Reply{FinishReason: reins.FinishStop, Text: "done"}
					if tc.tools {
						reply = toolCall("files", "list_files", "{}")
					}
					n := int64(8)
					if tc.tools {
						n = 10
					} else if calls > 1 {
						n = 2
					}
					reply.Attempts = []reins.Attempt{attemptWithUsage(n, 0)}
					return reply, nil
				}}
			}
			result, err := r.run(context.Background(), batch.Options{ID: "test", Variant: "test", Repeats: tc.repeats})
			if (tc.calls == tc.repeats && err != nil) || (tc.calls < tc.repeats && !errors.Is(err, errBudgetExhausted)) ||
				calls != tc.calls || len(result.Samples) != tc.repeats || strings.Count(progress.String(), "80%") != 1 ||
				r.diagnostics[result.Samples[0].RunID].WarningStep != 1 {
				t.Fatalf("err=%v calls=%d progress=%s", err, calls, progress.String())
			}
			for i, s := range result.Samples {
				if i >= tc.calls {
					if s.Status != batch.NotStarted || s.RunID != "" {
						t.Fatalf("unexpected start: %+v", s)
					}
					continue
				}
				if s.Status != batch.Completed || s.Outcome != tc.want || s.Report == nil || len(s.Input.Evidence) != 2 ||
					s.Report.Results[1].Status != eval.Pass || s.Report.Results[2].Status != eval.Pass || (tc.tools && s.StopReason != trace.StepLimit) {
					t.Fatalf("missing final tests or wrong outcome: %+v", s)
				}
			}
		})
	}
}

func TestBudgetPlanFromPinnedArchive(t *testing.T) {
	var cfg experimentConfig
	if err := readJSON("configs/deepseek.json", &cfg); err != nil {
		t.Fatal(err)
	}
	opts, err := cfg.options()
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := loadTasks("testdata")
	if err != nil {
		t.Fatal(err)
	}
	var suite batch.Suite
	for _, spec := range tasks {
		suite.Cases = append(suite.Cases, batch.Case{Task: eval.Case{ID: spec.ID}})
	}
	var out bytes.Buffer
	b := newBudget(700000, &out)
	if err := b.plan("../..", cfg.Model, suite, opts, cfg.MaxSteps); err != nil ||
		!strings.Contains(out.String(), "planned=3 max_decisions=60") || !strings.Contains(out.String(), "historical_tokens=702565") ||
		!strings.Contains(out.String(), "may stop early") {
		t.Fatalf("%s %v", out.String(), err)
	}
	if _, ok := historicalUsage("../..", cfg.Model, suite, opts, cfg.MaxSteps+1); ok {
		t.Fatal("matched different step limit")
	}
	suite.Cases[0].Task.ID = "other"
	if _, ok := historicalUsage("../..", cfg.Model, suite, opts, cfg.MaxSteps); ok {
		t.Fatal("matched different tasks")
	}
}

func TestBudgetCLIValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.json")
	cfg := filepath.Join(dir, "config.json")
	t.Setenv("DASHSCOPE_API_KEY", "")
	for _, flags := range [][]string{
		{"-live"}, {"-max-tokens", "1"},
		{"-live", "-max-tokens", "0"}, {"-live", "-max-tokens", "-1"},
		{"-live", "-max-tokens", "10", "-max-tokens", "20"},
		{"-live", "-max-tokens", "9223372036854775808"},
	} {
		args := append([]string{"run", "-config", cfg, "-out", path}, flags...)
		if err := RunCLI(context.Background(), dir, args, io.Discard); err == nil || !strings.Contains(err.Error(), "max-tokens") {
			t.Fatalf("%v: %v", flags, err)
		}
	}
	body := strings.Replace(liveTestConfig, `"parallelism":1`, `"parallelism":2`, 1)
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"run", "-config", cfg, "-out", path, "-live", "-max-tokens", "10"}
	if err := RunCLI(context.Background(), dir, args, io.Discard); err == nil || !strings.Contains(err.Error(), "parallelism") {
		t.Fatalf("expected serial validation before credentials: %v", err)
	}
}

func TestBudgetArchiveAfterProviderError(t *testing.T) {
	r := batchFixture(t, "failed", "last")
	var cfg experimentConfig
	if err := json.Unmarshal([]byte(liveTestConfig), &cfg); err != nil {
		t.Fatal(err)
	}
	opts, err := cfg.options()
	if err != nil {
		t.Fatal(err)
	}
	r.maxSteps = cfg.MaxSteps
	fail := errors.New("private provider message")
	r.newModel = func(id string) reins.Model {
		return reins.Model{Name: "probe", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
			a := attemptWithUsage(3, 0)
			if id == "failed" {
				a.Err = fail
				return reins.Reply{Attempts: []reins.Attempt{a}}, fail
			}
			reply := toolCall("read", "read_file", `{"path":"eval/check.go"}`)
			reply.Attempts = []reins.Attempt{a}
			return reply, nil
		}}
	}
	run := func(limit int64) (batch.Result, string) {
		t.Helper()
		opts.ID = fmt.Sprintf("batch-%d", limit)
		r.budget = newBudget(limit, io.Discard)
		r.diagnostics = make(map[string]sampleDiagnostics)
		result, err := r.run(context.Background(), opts)
		if !errors.Is(err, errBudgetExhausted) || len(result.Samples) != 2 || !errors.Is(result.Samples[0].Errors[0].Err, fail) ||
			result.Samples[1].Outcome != eval.CaseUnknown || result.Samples[1].Report.Summary.Attempts != 1 {
			t.Fatalf("provider failure or last interruption lost: %+v %v", result.Samples, err)
		}
		path := filepath.Join(r.repo, opts.ID+".json")
		a := experimentArchive{Config: cfg, Budget: r.budget, Diagnostics: r.diagnostics}
		if err := a.save(path, result, false); err != nil {
			t.Fatal(err)
		}
		var restored experimentArchive
		got, err := restored.load(path)
		if err != nil || restored.Budget.InputTokens != 6 || !restored.Budget.OutputComplete || restored.Budget.OutputTokens != 0 ||
			strings.Contains(string(read(t, path)), fail.Error()) {
			t.Fatalf("restored budget=%+v err=%v", restored.Budget, err)
		}
		return got, path
	}
	one, path := run(6)
	two, _ := run(5)
	if _, err := batch.Compare(one, two); !errors.Is(err, eval.ErrInvalidInput) {
		t.Fatalf("compared different budgets: %v", err)
	}
	raw := string(read(t, path))
	for _, change := range [][2]string{
		{`"maxTokens": 6`, `"maxTokens": 7`},
		{`"InputTokens": 6`, `"InputTokens": 7`},
		{`"OutputTokens": 0`, `"OutputTokens": null`},
		{`"OutputTokens": 0,`, ""},
		{`"budgetEvent": "budget_exhausted"`, `"budgetEvent": "usage_unknown"`},
		{`"warningStep": 1`, `"warningStep": 2`},
	} {
		bad := strings.Replace(raw, change[0], change[1], 1)
		if bad == raw {
			t.Fatal("no matching field", change[0])
		}
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadExperiment(path); err == nil {
			t.Fatalf("accepted %v", change)
		}
	}
}
