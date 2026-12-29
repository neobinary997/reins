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
			if len(r.Results) != 4 || r.Results[0].Status != eval.Pass || r.Results[1].Status != tc.want || r.Results[2].Status != eval.Pass || r.Results[3].Status != eval.InsufficientEvidence {
				t.Fatalf("unexpected verdicts: %+v", r)
			}
			raw, _ := json.Marshal(tr)
			for _, private := range []string{task, "strings.Split", "encoding/csv", "Tests passed.", "Fixed CSV parsing."} {
				if strings.Contains(string(raw), private) {
					t.Fatal("trace contains task content")
				}
			}
			t.Logf("run=%s stop=%s csv=%s compatibility=%s steps=%d attempts=%d tools=%d", tr.ID, tr.StopReason, r.Results[0].Status, r.Results[1].Status, s.Steps, s.Attempts, s.ToolCalls)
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
			if err != nil || len(report.Errors) != 2 || len(report.Results) != 2 || report.Results[0].Status != eval.Pass {
				t.Fatalf("corrupt report: %+v %v", report, err)
			}
			archived.Evidence = nil
			report, err = evaluate(ctx, archived)
			if err != nil || len(report.Errors) != 0 || len(report.Results) != 4 || report.Results[0].Status != eval.InsufficientEvidence || report.Results[1].Status != eval.InsufficientEvidence || report.Results[2].Status != eval.Pass {
				t.Fatalf("missing report: %+v %v", report, err)
			}
		})
	}
}

func TestFileBoundary(t *testing.T) {
	p, err := prepare(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range p.tools() {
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
