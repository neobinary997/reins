package batch_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

// Each row denotes one round in suite order. '?' failed to prepare.
func comparisonArchive(id string, rows ...string) batch.Archive {
	a := batch.Archive{
		ID: id, Variant: "model-" + id, SuiteRevision: "v1", Repeats: len(rows),
		Cases: []eval.CaseSpec{{ID: "csv", Required: []string{"test"}}, {ID: "json", Required: []string{"test"}}},
	}
	for i, row := range rows {
		for j, spec := range a.Cases {
			s := batch.ArchivedSample{Round: i + 1, CaseID: spec.ID, Status: batch.Completed}
			if row[j] == '?' {
				s.Status, s.Stages = batch.Errored, []batch.Stage{batch.StagePrepare}
			} else {
				s.RunID = fmt.Sprintf("%s-%d-%s", id, i+1, spec.ID)
				status := eval.Pass
				if row[j] == '-' {
					status = eval.Fail
				}
				s.Report = &eval.Report{CaseID: spec.ID, RunID: s.RunID, Results: []eval.Result{
					{Name: "test", Verdict: eval.Verdict{Status: status, Reason: "private verdict"}},
				}}
			}
			a.Samples = append(a.Samples, s)
		}
	}
	return a
}

func restoreBatch(t *testing.T, a batch.Archive) batch.Result {
	t.Helper()
	r, err := a.Restore()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCompareRepeatedBatches(t *testing.T) {
	a := comparisonArchive("a", "+-", "++", "-+")
	b := comparisonArchive("b", "++", "-?", "++")
	slices.Reverse(b.Cases)
	slices.Reverse(b.Samples)
	base, candidate := restoreBatch(t, a), restoreBatch(t, b)
	got, err := batch.Compare(base, candidate)
	if err != nil || len(got.Rounds) != 3 || len(got.Cases) != 2 || got.BaselineID != "a" || got.CandidateVariant != "model-b" {
		t.Fatalf("unexpected comparison: %+v, %v", got, err)
	}
	want := eval.Totals{Planned: 6, BothPassed: 2, Improved: 2, Regressed: 1, Inconclusive: 1}
	if got.Totals != want || got.Rates.Pairs != 5 || *got.Rates.Baseline != 0.6 ||
		*got.Rates.Candidate != 0.8 || *got.Rates.Delta != 0.2 {
		t.Fatalf("unexpected paired totals: %+v", got.Statistics)
	}
	csv, js := got.Cases[0], got.Cases[1]
	if csv.CaseID != "csv" || csv.Rates.Pairs != 3 || *csv.Rates.Delta != 0 ||
		got.Rounds[1].Cases[0].Change != eval.Regressed || got.Rounds[2].Cases[0].Change != eval.Improved ||
		got.Rounds[1].Cases[0].Baseline.RunID != "a-2-csv" || got.Rounds[2].Cases[0].Checks[0].Name != "test" {
		t.Fatalf("lost changes behind equal rates: %+v", csv)
	}
	if js.CaseID != "json" || js.Rates.Pairs != 2 || *js.Rates.Baseline != 0.5 || *js.Rates.Candidate != 1 ||
		*js.Rates.Delta != 0.5 || *js.Baseline.PassRate != 2.0/3 || js.Candidate.Passed != 2 ||
		js.Candidate.Covered != 2 || js.Candidate.Unknown != 1 || js.Candidate.Planned != 3 ||
		js.Candidate.PrepareFailed != 1 || *js.Candidate.PassRate != 1 || got.Rounds[1].Cases[1].Change != eval.Inconclusive {
		t.Fatalf("mixed independent and paired observations: %+v", js)
	}
	summary, err := candidate.Summary()
	if err != nil || !reflect.DeepEqual(summary.Totals, got.Candidate) || !reflect.DeepEqual(summary.Cases[1].Counts, js.Candidate) {
		t.Fatalf("unexpected summary: %+v, %v", summary, err)
	}
	data, err := json.Marshal(got)
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatalf("comparison leaked verdicts: %s, %v", data, err)
	}
	base.Samples[0].Report.Results[0].Status = eval.Fail
	candidate.Samples[0].RunID = "changed"
	got.Rounds[0].Cases[0].Checks[0].Name = "changed"
	*got.Candidate.PassRate = 0
	again, err := batch.Compare(base, candidate)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(again)
	if err != nil || string(encoded) != string(data) {
		t.Fatal("comparison retained mutable aliases")
	}
}

func TestComparePooledMeasurements(t *testing.T) {
	a := comparisonArchive("a", "++", "++")
	b := comparisonArchive("b", "++", "+-")
	for i := range a.Samples {
		x, y := &a.Samples[i].Report.Summary, &b.Samples[i].Report.Summary
		x.Usage = trace.Usage{InputComplete: true, InputTokens: []int64{0, 6, 30, 1000}[i],
			OutputComplete: true, OutputTokens: math.MaxInt64}
		y.Usage = trace.Usage{InputComplete: true, InputTokens: 3,
			OutputComplete: i != 1, OutputTokens: math.MaxInt64 - 1}
		x.Duration, y.Duration = 10, 20
	}
	b.Samples[0].Report.Summary.Duration = 0
	diff, err := batch.Compare(restoreBatch(t, a), restoreBatch(t, b))
	if err != nil {
		t.Fatal(err)
	}
	m := diff.Metrics
	if m.InputTokens.Pairs != 3 || *m.InputTokens.BaselineMean != 12 || *m.InputTokens.CandidateMean != 3 ||
		*m.InputTokens.Delta != -9 || m.OutputTokens.Pairs != 2 || *m.OutputTokens.Delta != -1 ||
		m.Duration.Pairs != 2 || *m.Duration.Delta != 10 || *diff.Cases[0].Metrics.InputTokens.BaselineMean != 15 {
		t.Fatalf("unexpected pooled metrics: %+v", m)
	}
}

func TestCompareUnknownAndUnreported(t *testing.T) {
	a := comparisonArchive("a", "??")
	a.Samples[0].Status, a.Samples[0].RunID = batch.TimedOut, "interrupted"
	a.Samples[0].Stages = []batch.Stage{batch.StageRun}
	diff, err := batch.Compare(restoreBatch(t, a), restoreBatch(t, comparisonArchive("b", "++")))
	if err != nil || diff.Baseline.PassRate != nil || diff.Baseline.PrepareFailed != 1 ||
		diff.Rates != (batch.PairedRates{}) || diff.Totals.Inconclusive != 2 || diff.Metrics != (eval.Metrics{}) ||
		!slices.Equal(diff.UnreportedRuns, []batch.RunRef{{BatchID: "a", Round: 1, CaseID: "csv", RunID: "interrupted"}}) {
		t.Fatalf("missing samples: %+v, %v", diff, err)
	}
}

func TestCompareRejectsIncompatibleBatches(t *testing.T) {
	base := restoreBatch(t, comparisonArchive("a", "++", "++"))
	for _, tc := range []struct {
		name   string
		change func(*batch.Archive)
	}{
		{"same batch", func(b *batch.Archive) { b.ID = "a" }},
		{"revision", func(b *batch.Archive) { b.SuiteRevision = "v2" }},
		{"rounds", func(b *batch.Archive) { b.Repeats = 1; b.Samples = b.Samples[:2] }},
		{"required checks", func(b *batch.Archive) { b.Cases[0].Required = []string{"other"} }},
		{"different case", func(b *batch.Archive) {
			b.Cases[1].ID = "other"
			for _, i := range []int{1, 3} {
				b.Samples[i].CaseID = "other"
				b.Samples[i].Report.CaseID = "other"
			}
		}},
		{"different round same run", func(b *batch.Archive) {
			b.Samples[3].RunID, b.Samples[3].Report.RunID = "a-1-csv", "a-1-csv"
		}},
		{"unreported reused run", func(b *batch.Archive) {
			b.Samples[3].RunID, b.Samples[3].Report = "a-1-csv", nil
			b.Samples[3].Status, b.Samples[3].Stages = batch.TimedOut, []batch.Stage{batch.StageRun}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := comparisonArchive("b", "++", "++")
			tc.change(&a)
			got, err := batch.Compare(base, restoreBatch(t, a))
			if !errors.Is(err, eval.ErrInvalidInput) || !reflect.DeepEqual(got, batch.Comparison{}) {
				t.Fatalf("expected no comparison: %+v, %v", got, err)
			}
		})
	}
	if _, err := batch.Compare(base, batch.Result{}); !errors.Is(err, eval.ErrInvalidInput) {
		t.Fatal("accepted empty batch")
	}
}
