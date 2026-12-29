package eval_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func compareExperiment(id string, reports ...eval.Report) eval.Experiment {
	return eval.Experiment{
		ID: id, Variant: "model-" + id, SuiteRevision: "suite-v1",
		Cases: []eval.CaseSpec{
			{ID: "json", Required: []string{"syntax", "api"}},
			{ID: "csv", Required: []string{"syntax", "api"}},
		},
		Reports: reports,
	}
}

func compareReport(id, run string, status eval.Status) eval.Report {
	return eval.Report{
		CaseID: id, RunID: run, Summary: trace.Summary{Steps: 1},
		Results: []eval.Result{
			{Name: "syntax", Verdict: eval.Verdict{Status: eval.Pass, Reason: "valid"}},
			{Name: "api", Verdict: eval.Verdict{Status: status, Reason: "private detail"}},
		},
	}
}

func TestExperimentOutcomes(t *testing.T) {
	e := compareExperiment("a", compareReport("csv", "run", eval.Pass))
	got, err := e.Outcomes()
	if err != nil || !reflect.DeepEqual(got, map[string]eval.Outcome{"csv": eval.CasePassed, "json": eval.CaseUnknown}) {
		t.Fatalf("outcomes = %v, %v", got, err)
	}
	e.Reports = append(e.Reports, compareReport("json", "run", eval.Fail))
	if got, err := e.Outcomes(); !errors.Is(err, eval.ErrInvalidInput) || got != nil {
		t.Fatalf("accepted a reused run ID: %v, %v", got, err)
	}
	e.Reports[1].RunID = "other"
	if got, err := e.Outcomes(); err != nil || got["json"] != eval.CaseFailed {
		t.Fatalf("lost failed outcome: %v, %v", got, err)
	}
}

func TestCompareByCaseAndCheck(t *testing.T) {
	base := compareExperiment("a", compareReport("json", "a2", eval.Fail), compareReport("csv", "a1", eval.Pass))
	next := compareExperiment("b", compareReport("csv", "b1", eval.Fail), compareReport("json", "b2", eval.Pass))
	slices.Reverse(next.Cases)
	slices.Reverse(next.Cases[0].Required)
	slices.Reverse(next.Reports[1].Results)
	base.Reports[1].Errors = []eval.CheckError{{Name: "diagnostic", Err: errors.New("private error")}}
	base.Reports[1].Results = append(base.Reports[1].Results, eval.Result{
		Name: "instruction", Verdict: eval.Verdict{Status: eval.InsufficientEvidence, Reason: "missing input"},
	})
	before, err := json.Marshal([]eval.Experiment{base, next})
	if err != nil {
		t.Fatal(err)
	}
	diff, err := eval.Compare(base, next)
	if err != nil {
		t.Fatal(err)
	}
	if diff.BaselineID != "a" || diff.CandidateID != "b" || diff.BaselineVariant != base.Variant ||
		diff.CandidateVariant != next.Variant || diff.SuiteRevision != base.SuiteRevision || len(diff.Cases) != 2 {
		t.Fatalf("unexpected comparison: %+v", diff)
	}
	csv, js := diff.Cases[0], diff.Cases[1]
	if csv.CaseID != "csv" || csv.Change != "regressed" || csv.Baseline.RunID != "a1" || csv.Candidate.RunID != "b1" ||
		js.CaseID != "json" || js.Change != "improved" || js.Baseline.RunID != "a2" || js.Candidate.RunID != "b2" {
		t.Fatalf("unexpected pairs: %+v", diff.Cases)
	}
	want := []eval.CheckComparison{
		{Name: "api", Required: true, Baseline: "pass", Candidate: "fail"},
		{Name: "diagnostic", Baseline: "check_error", Candidate: "missing_check"},
		{Name: "instruction", Baseline: "insufficient_evidence", Candidate: "missing_check"},
		{Name: "syntax", Required: true, Baseline: "pass", Candidate: "pass"},
	}
	if !slices.Equal(csv.Checks, want) || csv.Baseline.Summary == nil || *csv.Baseline.Summary != base.Reports[1].Summary {
		t.Fatalf("unexpected CSV result: %+v", csv)
	}
	data, err := json.Marshal(diff)
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatalf("comparison exposed private data: %s %v", data, err)
	}
	csv.Baseline.Summary.Steps = 99
	csv.Checks[0].Name = "modified"
	after, err := json.Marshal([]eval.Experiment{base, next})
	if err != nil || string(before) != string(after) || base.Reports[1].Errors[0].Err == nil {
		t.Fatal("comparison changed the inputs")
	}
}

func TestCompareMissingAndPartialReports(t *testing.T) {
	base := compareExperiment("a", compareReport("csv", "a1", eval.Pass))
	base.Reports = append(base.Reports, compareReport("json", "a2", eval.Fail))
	base.Reports[1].Results = base.Reports[1].Results[:1]
	base.Cases = append(base.Cases, eval.CaseSpec{ID: "skipped", Required: []string{"api"}})
	for _, tc := range []struct {
		name    string
		api     eval.Status
		outcome eval.Outcome
		change  eval.Change
	}{
		{"failure overrides error", eval.Fail, "fail", "regressed"},
		{"error prevents pass", eval.Pass, "unknown", "inconclusive"},
		{"missing evidence", eval.InsufficientEvidence, "unknown", "inconclusive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := compareReport("csv", "b1", tc.api)
			r.Results = r.Results[1:]
			r.Errors = []eval.CheckError{{Name: "syntax", Err: errors.New("unavailable")}}
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			var archived eval.Report
			if err := json.Unmarshal(data, &archived); err != nil {
				t.Fatal(err)
			}
			next := compareExperiment("b", archived, compareReport("json", "b2", eval.Pass))
			next.Cases = append(next.Cases, base.Cases[2])
			diff, err := eval.Compare(base, next)
			if err != nil || len(diff.Cases) != 3 {
				t.Fatalf("comparison: %+v %v", diff, err)
			}
			csv, partial, missing := diff.Cases[0], diff.Cases[1], diff.Cases[2]
			if csv.Change != tc.change || csv.Candidate.Outcome != tc.outcome || len(csv.Checks) != 2 ||
				csv.Checks[1].Candidate != "check_error" {
				t.Fatalf("unexpected partial result: %+v", csv)
			}
			if partial.Change != "inconclusive" || partial.Baseline.Outcome != "unknown" ||
				len(partial.Checks) != 2 || partial.Checks[0].Baseline != "missing_check" {
				t.Fatalf("unexpected missing check: %+v", partial)
			}
			if missing.CaseID != "skipped" || missing.Change != "inconclusive" || missing.Baseline.Outcome != "unknown" ||
				missing.Candidate.RunID != "" || missing.Candidate.Summary != nil || len(missing.Checks) != 1 ||
				missing.Checks[0].Baseline != "missing_report" || missing.Checks[0].Candidate != "missing_report" {
				t.Fatalf("unexpected missing case: %+v", missing)
			}
		})
	}
}

func TestCompareRequiredEvidence(t *testing.T) {
	a := compareExperiment("a", compareReport("csv", "a1", eval.InsufficientEvidence))
	b := compareExperiment("b", compareReport("csv", "b1", eval.Fail))
	b.Variant = a.Variant // Independent batches can test the same configuration.
	for _, tc := range []struct {
		syntax  eval.Status
		outcome eval.Outcome
		change  eval.Change
	}{
		{eval.Pass, eval.CaseUnknown, eval.Inconclusive},
		{eval.Fail, eval.CaseFailed, eval.BothFailed},
	} {
		a.Reports[0].Results[0].Status = tc.syntax
		diff, err := eval.Compare(a, b)
		if err != nil {
			t.Fatal(err)
		}
		row := diff.Cases[0]
		if row.Change != tc.change || row.Baseline.Outcome != tc.outcome ||
			row.Checks[0].Baseline != eval.CheckInsufficientEvidence || row.Checks[0].Candidate != eval.CheckFailed ||
			row.Checks[1].Baseline != eval.CheckState(tc.syntax) || row.Checks[1].Candidate != eval.CheckPassed {
			t.Fatalf("unexpected comparison: %+v", row)
		}
	}
}

func TestCompareInvalidInput(t *testing.T) {
	base := compareExperiment("a", compareReport("csv", "a1", eval.Pass))
	for _, tc := range []struct {
		name   string
		change func(*eval.Experiment)
	}{
		{"same experiment", func(e *eval.Experiment) { e.ID = "a" }},
		{"empty variant", func(e *eval.Experiment) { e.Variant = " " }},
		{"different suite", func(e *eval.Experiment) { e.SuiteRevision = "v2" }},
		{"empty plan", func(e *eval.Experiment) { e.Cases = nil }},
		{"different plan", func(e *eval.Experiment) { e.Cases = e.Cases[1:] }},
		{"duplicate case", func(e *eval.Experiment) { e.Cases = append(e.Cases, e.Cases[0]) }},
		{"blank case", func(e *eval.Experiment) { e.Cases[0].ID = " " }},
		{"empty requirements", func(e *eval.Experiment) { e.Cases[0].Required = nil }},
		{"different requirements", func(e *eval.Experiment) { e.Cases[0].Required = []string{"api"} }},
		{"duplicate requirement", func(e *eval.Experiment) { e.Cases[0].Required = []string{"api", "api"} }},
		{"unplanned report", func(e *eval.Experiment) { e.Reports[0].CaseID = "other" }},
		{"duplicate report", func(e *eval.Experiment) { e.Reports = append(e.Reports, compareReport("csv", "b2", eval.Pass)) }},
		{"reused run", func(e *eval.Experiment) { e.Reports[0].RunID = "a1" }},
		{"empty run", func(e *eval.Experiment) { e.Reports[0].RunID = "" }},
		{"duplicate result", func(e *eval.Experiment) { e.Reports[0].Results[0].Name = "api" }},
		{"conflicting error", func(e *eval.Experiment) { e.Reports[0].Errors = []eval.CheckError{{Name: "api"}} }},
		{"empty error name", func(e *eval.Experiment) { e.Reports[0].Errors = []eval.CheckError{{Name: " "}} }},
		{"invalid verdict", func(e *eval.Experiment) { e.Reports[0].Results[0].Status = "unknown" }},
		{"missing reason", func(e *eval.Experiment) { e.Reports[0].Results[0].Reason = " " }},
		{"negative count", func(e *eval.Experiment) { e.Reports[0].Summary.ToolsStarted = -1 }},
		{"negative tokens", func(e *eval.Experiment) { e.Reports[0].Summary.Usage.OutputTokens = -1 }},
		{"negative duration", func(e *eval.Experiment) { e.Reports[0].Summary.Duration = -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := compareExperiment("b", compareReport("csv", "b1", eval.Pass))
			tc.change(&next)
			diff, err := eval.Compare(base, next)
			if !errors.Is(err, eval.ErrInvalidInput) || !reflect.DeepEqual(diff, eval.Comparison{}) {
				t.Fatalf("expected invalid input and empty comparison, got %+v %v", diff, err)
			}
		})
	}
}
