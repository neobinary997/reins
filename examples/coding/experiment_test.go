package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestArchivedTokenPresence(t *testing.T) {
	dir := t.TempDir()
	index, err := (scenario{name: "compatible"}).startExperiment(dir)
	if err != nil {
		t.Fatal(err)
	}
	index.Runs = []runReference{{CaseID: "csv", RunID: "zero"}}
	if err := writeJSON(index.path(dir), index); err != nil {
		t.Fatal(err)
	}
	a := archive{
		Input: eval.Input{Case: eval.Case{ID: "csv"}, Trace: trace.Run{Version: 1, Record: trace.Record{ID: "zero"}}},
		Report: eval.Report{CaseID: "csv", RunID: "zero", Summary: trace.Summary{
			Usage: trace.Usage{InputComplete: true, OutputComplete: true},
		}},
	}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, old, replacement string }{
		{"explicit zero", "", ""},
		{"missing input", `"InputTokens":0,`, ""},
		{"null output", `"OutputTokens":0`, `"OutputTokens":null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := bytes.Replace(raw, []byte(tc.old), []byte(tc.replacement), 1)
			if err := os.WriteFile(filepath.Join(dir, "zero.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			got, err := loadExperiment(index.path(dir))
			if tc.old != "" {
				if err == nil {
					t.Fatal("accepted absent token count as complete")
				}
			} else if err != nil || len(got.Reports) != 1 || got.Reports[0].Summary != a.Report.Summary {
				t.Fatalf("lost known zero: %+v, %v", got, err)
			}
		})
	}
}

func TestRejectReusedInterruptedRun(t *testing.T) {
	dir := t.TempDir()
	a, err := (scenario{name: "compatible"}).startExperiment(dir)
	if err != nil {
		t.Fatal(err)
	}
	a.Runs = []runReference{{CaseID: "csv", RunID: "interrupted"}}
	b := a
	b.ID = "second-batch"
	input := eval.Input{Case: eval.Case{ID: "csv"}, Trace: trace.Run{
		Version: 1, Record: trace.Record{ID: "interrupted"}, StopReason: trace.ModelError,
	}}
	if err := writeJSON(filepath.Join(dir, "interrupted.json"), archive{Input: input}); err != nil {
		t.Fatal(err)
	}
	for _, index := range []experimentIndex{a, b} {
		if err := writeJSON(index.path(dir), index); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	err = compareArchives(&out, a.path(dir), b.path(dir), false)
	if !errors.Is(err, eval.ErrInvalidInput) || out.Len() != 0 {
		t.Fatalf("reused interrupted run accepted: %v, wrote %d bytes", err, out.Len())
	}
}

func TestLoadExperiment(t *testing.T) {
	dir := t.TempDir()
	index, err := (scenario{name: "compatible"}).startExperiment(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := index.path(dir)
	planned, err := loadExperiment(path)
	if err != nil || len(planned.Cases) != 1 || len(planned.Reports) != 0 || planned.Variant != "compatible" {
		t.Fatalf("plan before execution: %+v, %v", planned, err)
	}
	index.Runs = []runReference{{CaseID: "csv", RunID: "run-a"}}
	input := eval.Input{
		Case:  eval.Case{ID: "csv"},
		Trace: trace.Run{Version: 1, Record: trace.Record{ID: "run-a"}},
	}
	report, err := eval.Evaluate(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	// The original in-memory duration can differ from a duration recomputed
	// from serialized timestamps. Preserve the report's value.
	report.Summary.Duration = 42
	a := archive{Input: input, Report: report}
	runPath := filepath.Join(dir, "run-a.json")
	save := func(path string, value any) {
		t.Helper()
		if err := writeJSON(path, value); err != nil {
			t.Fatal(err)
		}
	}
	reject := func() {
		t.Helper()
		if _, err := loadExperiment(path); err == nil {
			t.Fatal("accepted invalid experiment")
		}
	}
	save(path, index)
	reject() // Missing archive.
	if err := os.WriteFile(runPath, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	save(runPath, a)
	loaded, err := loadExperiment(path)
	if err != nil || len(loaded.Reports) != 1 || loaded.Reports[0].Summary != report.Summary {
		t.Fatalf("saved report: %+v, %v", loaded, err)
	}
	for _, tc := range []struct {
		name   string
		change func(*archive)
	}{
		{"input case", func(a *archive) { a.Input.Case.ID = "other" }},
		{"trace run", func(a *archive) { a.Input.Trace.ID = "other" }},
		{"report case", func(a *archive) { a.Report.CaseID = "other" }},
		{"report run", func(a *archive) { a.Report.RunID = "other" }},
		{"partial report", func(a *archive) { a.Report = eval.Report{Summary: report.Summary} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := a
			tc.change(&bad)
			save(runPath, bad)
			if _, err := loadExperiment(path); err == nil {
				t.Fatal("accepted mismatched report or input")
			}
		})
	}
	save(runPath, a)
	index.Runs = append(index.Runs, index.Runs[0])
	save(path, index)
	reject()
	index.Runs = []runReference{{CaseID: "other", RunID: "run-a"}}
	save(path, index)
	reject()
	index.Runs = nil
	save(path, index)
	reject()
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
}
