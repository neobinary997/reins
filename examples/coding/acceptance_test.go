package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func statuses(report eval.Report) map[string]eval.Status {
	got := make(map[string]eval.Status)
	for _, result := range report.Results {
		got[result.Name] = result.Status
	}
	return got
}

func TestAcceptanceByName(t *testing.T) {
	result := func(name string, status eval.Status) eval.Result {
		return eval.Result{Name: name, Verdict: eval.Verdict{Status: status}}
	}
	csv := result("TestCSV", eval.Pass)
	compat := result("TestCompatibility", eval.Pass)
	regression := result("TestCompatibility", eval.Fail)
	other := result("other", eval.Pass)
	for _, tc := range []struct {
		name    string
		results []eval.Result
		want    eval.Status
		match   bool
	}{
		{"reordered", []eval.Result{result("instruction", eval.InsufficientEvidence), compat, csv}, eval.Pass, true},
		{"expected regression", []eval.Result{other, csv, regression}, eval.Fail, true},
		{"unexpected regression", []eval.Result{other, csv, regression}, eval.Pass, false},
		{"missing compatibility", []eval.Result{csv, other}, eval.Pass, false},
		{"missing csv", []eval.Result{other, compat}, eval.Pass, false},
		{"failed csv", []eval.Result{other, compat, result("TestCSV", eval.Fail)}, eval.Pass, false},
	} {
		if got := matchesAcceptance(eval.Report{Results: tc.results}, tc.want); got != tc.match {
			t.Errorf("%s: match = %v, want %v", tc.name, got, tc.match)
		}
	}
}

func TestCodingAgent(t *testing.T) {
	ctx := context.Background()
	var previous string
	for _, tc := range []struct {
		file string
		want eval.Status
	}{{"fixed.go", eval.Pass}, {"broken.go", eval.Fail}} {
		t.Run(tc.file, func(t *testing.T) {
			p, err := prepare(t.TempDir(), false)
			if err != nil {
				t.Fatal(err)
			}
			m := scripted(tc.file)
			calls := 0
			generate := m.Generate
			m.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) { calls++; return generate(ctx, req) }
			a, err := run(ctx, p, m)
			if err != nil {
				t.Fatal(err)
			}
			tr, r := a.Input.Trace, a.Report
			if tr.ID == "" || tr.ID == previous || tr.StopReason != trace.Completed || r.RunID != tr.ID || a.Input.Evidence[0].RunID != tr.ID {
				t.Fatalf("incorrect run association or stop: %+v", r)
			}
			previous = tr.ID
			s := r.Summary
			if s.Steps != 4 || s.Attempts != 5 || s.ToolCalls != 4 || s.ToolsStarted != 4 || calls != 4 || tr.Steps[0].ModelCall.Attempts[0].ErrorKind != "timeout" {
				t.Fatalf("unexpected process: %+v", s)
			}
			got := statuses(r)
			if got["TestCSV"] != eval.Pass || got["TestCompatibility"] != tc.want || got["first_model_call"] != eval.Pass || got["instruction"] != eval.InsufficientEvidence {
				t.Fatalf("unexpected verdicts: %+v", r)
			}
			raw, _ := json.Marshal(tr)
			for _, private := range []string{task, "strings.Split", "encoding/csv", "Tests passed.", "Fixed CSV parsing."} {
				if strings.Contains(string(raw), private) {
					t.Fatal("trace contains task content")
				}
			}
			t.Logf("run=%s stop=%s csv=%s compatibility=%s steps=%d attempts=%d tools=%d", tr.ID, tr.StopReason, got["TestCSV"], got["TestCompatibility"], s.Steps, s.Attempts, s.ToolCalls)
			// The evidence must remain sufficient after the project is gone.
			if err := os.RemoveAll(p.dir); err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(a.Input)
			if err != nil {
				t.Fatal(err)
			}
			var archived eval.Input
			if err := json.Unmarshal(data, &archived); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				report, err := evaluate(ctx, archived)
				if err != nil || !reflect.DeepEqual(report.Results, r.Results) || calls != 4 {
					t.Fatalf("offline: %+v, %v", report, err)
				}
			}
			after, _ := json.Marshal(archived)
			if string(data) != string(after) {
				t.Fatal("offline evaluation mutated the archive")
			}
			archived.Evidence[0].RunID = "other"
			if _, err := evaluate(ctx, archived); !errors.Is(err, eval.ErrInvalidInput) {
				t.Fatalf("wrong Run accepted: %v", err)
			}
			archived.Evidence[0].RunID = tr.ID
			archived.Evidence[0].Content.Text = "bad report"
			report, err := evaluate(ctx, archived)
			got = statuses(report)
			if err != nil || len(report.Errors) != 2 || got["TestCSV"] != "" || got["TestCompatibility"] != "" ||
				got["first_model_call"] != eval.Pass || got["instruction"] != eval.InsufficientEvidence {
				t.Fatalf("corrupt report: %+v %v", report, err)
			}
			archived.Evidence = nil
			report, err = evaluate(ctx, archived)
			got = statuses(report)
			if err != nil || len(report.Errors) != 0 || got["TestCSV"] != eval.InsufficientEvidence || got["TestCompatibility"] != eval.InsufficientEvidence || got["first_model_call"] != eval.Pass {
				t.Fatalf("missing report: %+v %v", report, err)
			}
		})
	}
}

func TestMissingFirstRequest(t *testing.T) {
	success := trace.Attempt{Number: 1, Record: trace.Record{Status: trace.Succeeded}}
	timeout := trace.Attempt{Number: 1, Record: trace.Record{Status: trace.Failed, ErrorKind: "timeout"}}
	retry := success
	retry.Number = 2
	unknown := trace.Attempt{Number: 2}
	failed := timeout
	failed.Number = 2
	noKind := trace.Attempt{Number: 1, Record: trace.Record{Status: trace.Failed}}
	canceled := trace.Attempt{Number: 1, Record: trace.Record{Status: trace.Canceled}}
	later := success
	later.Number = 3
	ok := trace.ModelCall{Record: trace.Record{Status: trace.Succeeded}}
	failedCall := trace.ModelCall{Record: trace.Record{Status: trace.Failed}}
	truncated := failedCall
	truncated.FinishReason = reins.FinishLength
	for _, tc := range []struct {
		name                      string
		step                      int
		attempts                  []trace.Attempt
		call                      trace.ModelCall
		wantCall, wantInstruction eval.Status
	}{
		{"first", 1, []trace.Attempt{success}, ok, eval.Pass, eval.Pass},
		{"retry", 1, []trace.Attempt{timeout, retry}, ok, eval.Pass, eval.Pass},
		{"missing step", 2, []trace.Attempt{success}, ok, eval.InsufficientEvidence, eval.InsufficientEvidence},
		{"unnumbered step", 0, []trace.Attempt{success}, ok, eval.InsufficientEvidence, eval.InsufficientEvidence},
		{"missing attempt", 1, []trace.Attempt{retry}, ok, eval.InsufficientEvidence, eval.Pass},
		{"missing retry", 1, []trace.Attempt{timeout, later}, ok, eval.InsufficientEvidence, eval.Pass},
		{"timeout only", 1, []trace.Attempt{timeout}, ok, eval.InsufficientEvidence, eval.Pass},
		{"missing first outcome", 1, []trace.Attempt{{Number: 1}}, ok, eval.InsufficientEvidence, eval.Pass},
		{"unknown retry result", 1, []trace.Attempt{timeout, unknown}, ok, eval.InsufficientEvidence, eval.Pass},
		{"failed call", 1, []trace.Attempt{timeout}, failedCall, eval.Fail, eval.Pass},
		{"failed retry", 1, []trace.Attempt{timeout, failed}, failedCall, eval.Fail, eval.Pass},
		{"second retry", 1, []trace.Attempt{timeout, failed, later}, ok, eval.Fail, eval.Pass},
		{"retry succeeded before invalid reply", 1, []trace.Attempt{timeout, retry}, truncated, eval.Pass, eval.Pass},
		{"missing retry before invalid reply", 1, []trace.Attempt{timeout}, truncated, eval.InsufficientEvidence, eval.Pass},
		{"retry timeout without status", 1, []trace.Attempt{timeout, {Number: 2, Record: trace.Record{ErrorKind: "timeout"}}}, failedCall, eval.Fail, eval.Pass},
		{"missing first error kind", 1, []trace.Attempt{noKind, retry}, ok, eval.InsufficientEvidence, eval.Pass},
		{"failed retry regardless of first error kind", 1, []trace.Attempt{noKind, failed}, failedCall, eval.Fail, eval.Pass},
		{"first canceled", 1, []trace.Attempt{canceled}, failedCall, eval.Fail, eval.Pass},
		{"first provider error", 1, []trace.Attempt{{Number: 1, Record: trace.Record{Status: trace.Failed, ErrorKind: "provider_error"}}, retry}, ok, eval.Fail, eval.Pass},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := tc.call
			call.Attempts = tc.attempts
			call.Input = trace.Content{
				State: trace.Complete, Text: `{"Messages":[{"Role":"user","Text":"task"}]}`,
			}
			in := eval.Input{Case: eval.Case{Input: "task"}, Trace: trace.Run{
				Version: 1, Record: trace.Record{ID: "r"}, Steps: []trace.Step{{Number: tc.step, ModelCall: call}},
			}}
			report, err := evaluate(context.Background(), in)
			got := statuses(report)
			if err != nil || got["first_model_call"] != tc.wantCall || got["instruction"] != tc.wantInstruction {
				t.Fatalf("unexpected checks: %+v, %v", report, err)
			}
		})
	}
}

func TestFileBoundary(t *testing.T) {
	p, err := prepare(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	_, abort := context.WithCancelCause(context.Background())
	defer abort(nil)
	for _, tool := range p.tools(abort) {
		for _, bad := range []string{`{"path":"../parser.go"}`, `{"path":"compat_test.go"}`, `{"path":"parser_test.go","content":"replacement"}`, `{"command":"go version"}`} {
			if _, err := tool.Execute(context.Background(), json.RawMessage(bad)); err == nil {
				t.Fatalf("%s accepted %s", tool.Definition.Name, bad)
			}
		}
	}
}

func TestLiveRequiresKey(t *testing.T) {
	t.Setenv("DASHSCOPE_API_KEY", "")
	if err := deepSeek(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "DASHSCOPE_API_KEY") {
		t.Fatalf("expected a missing credential error before execution, got %v", err)
	}
}

func TestSandboxFailureStopsModel(t *testing.T) {
	for _, tc := range []struct {
		name      string
		docker    string
		wantCalls int
	}{
		{"missing CLI", "", 0},
		{"unavailable image", "exit 125", 0},
		{"failed mount", "exit 1", 0},
		{"lost service", `case "$*" in
			*"go version"*) exit 0 ;;
			*) exit 125 ;;
		esac`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := prepare(t.TempDir(), true)
			if err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			if tc.docker != "" {
				if err := os.WriteFile(bin+"/docker", []byte("#!/bin/sh\n"+tc.docker+"\n"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", bin)
			calls := 0
			m := reins.Model{Name: "fake", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
				calls++
				if calls == 1 {
					return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "a", Name: "run_tests", Arguments: json.RawMessage("{}")}}}, nil
				}
				return reins.Reply{FinishReason: reins.FinishStop, Text: "done"}, nil
			}}
			a, err := run(context.Background(), p, m)
			if calls != tc.wantCalls || err == nil || !strings.Contains(err.Error(), "Docker") || (a.Input.Trace.ID == "") != (calls == 0) {
				t.Fatalf("model calls=%d, run=%q, err=%v", calls, a.Input.Trace.ID, err)
			}
		})
	}
}

func TestPublicTestFeedback(t *testing.T) {
	p, err := prepare(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, abort := context.WithCancelCause(context.Background())
	defer abort(nil)
	for _, tool := range p.tools(abort) {
		if tool.Definition.Name != "run_tests" {
			continue
		}
		for _, tc := range []struct{ source, want string }{
			{"", "Tests failed."},
			{"package csvfix\n", "Build failed."},
			{"package csvfix\nfunc init(){panic(\"fixture\")}\nfunc ParseLine(string)([]string,error){return nil,nil}\n", "Test process failed."},
		} {
			if tc.source != "" {
				if err := os.WriteFile(p.dir+"/parser.go", []byte(tc.source), 0644); err != nil {
					t.Fatal(err)
				}
			}
			out, err := tool.Execute(ctx, json.RawMessage("{}"))
			if err == nil || ctx.Err() != nil || !strings.HasPrefix(out, tc.want) {
				t.Fatalf("want recoverable %s, got %q, %v, context=%v", tc.want, out, err, ctx.Err())
			}
		}
		return
	}
	t.Fatal("missing run_tests")
}

func TestCanceledTestCommand(t *testing.T) {
	p, err := prepare(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tool := range p.tools(func(error) { t.Fatal("caller cancellation reported as runner failure") }) {
		if tool.Definition.Name == "run_tests" {
			if _, err := tool.Execute(ctx, json.RawMessage("{}")); err != context.Canceled {
				t.Fatalf("unexpected cancellation: %v", err)
			}
			return
		}
	}
	t.Fatal("missing run_tests")
}
