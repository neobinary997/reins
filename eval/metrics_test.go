package eval_test

import (
	"math"
	"testing"
	"time"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestSummarizeRepeatedCases(t *testing.T) {
	row := eval.CaseComparison{CaseID: "csv", Change: eval.BothPassed}
	totals, metrics := eval.Summarize([]eval.CaseComparison{row, row, {CaseID: "csv", Change: eval.Regressed}, {}})
	want := eval.Totals{Planned: 4, BothPassed: 2, Regressed: 1, Inconclusive: 1}
	if totals != want || metrics != (eval.Metrics{}) {
		t.Fatalf("missing measurements: %+v, %+v", totals, metrics)
	}
}

func TestCompareTotals(t *testing.T) {
	a, b := compareExperiment("a"), compareExperiment("b")
	diff, err := eval.Compare(a, b)
	if err != nil || diff.Totals != (eval.Totals{Planned: 2, Inconclusive: 2}) ||
		diff.Totals.Comparable() != 0 || diff.Metrics != (eval.Metrics{}) {
		t.Fatalf("empty batches: %+v, %v", diff, err)
	}
	a.Cases, b.Cases = nil, nil
	for _, tc := range []struct {
		id          string
		left, right eval.Status
	}{
		{"a", eval.Pass, eval.Fail},
		{"b", eval.Fail, eval.Pass},
		{"c", eval.Pass, eval.Pass},
		{"d", eval.Fail, eval.Fail},
		{"e", eval.Pass, eval.InsufficientEvidence},
		{"f", eval.Fail, eval.Pass},
	} {
		spec := eval.CaseSpec{ID: tc.id, Required: []string{"api"}}
		a.Cases = append(a.Cases, spec)
		b.Cases = append(b.Cases, spec)
		a.Reports = append(a.Reports, compareReport(tc.id, "a"+tc.id, tc.left))
		b.Reports = append(b.Reports, compareReport(tc.id, "b"+tc.id, tc.right))
	}
	diff, err = eval.Compare(a, b)
	want := eval.Totals{Planned: 6, Improved: 2, Regressed: 1, BothPassed: 1, BothFailed: 1, Inconclusive: 1}
	if err != nil || diff.Totals != want || diff.Totals.Comparable() != 5 ||
		diff.Totals.BaselinePassed() != 2 || diff.Totals.CandidatePassed() != 3 {
		t.Fatalf("totals: %+v, %v", diff.Totals, err)
	}
}

func TestComparePairedMetrics(t *testing.T) {
	a, b := compareExperiment("a"), compareExperiment("b")
	a.Cases, b.Cases = nil, nil
	add := func(id string, left, right trace.Summary, status eval.Status) {
		c := eval.CaseSpec{ID: id, Required: []string{"api"}}
		a.Cases = append(a.Cases, c)
		b.Cases = append(b.Cases, c)
		x, y := compareReport(id, "a"+id, eval.Pass), compareReport(id, "b"+id, status)
		x.Summary, y.Summary = left, right
		a.Reports, b.Reports = append(a.Reports, x), append(b.Reports, y)
	}
	metrics := func() eval.Metrics {
		t.Helper()
		diff, err := eval.Compare(a, b)
		if err != nil {
			t.Fatal(err)
		}
		return diff.Metrics
	}
	check := func(m eval.Metric, n int, baseline, candidate, delta float64) {
		t.Helper()
		if m.Pairs != n || m.BaselineMean == nil || m.CandidateMean == nil || m.Delta == nil ||
			*m.BaselineMean != baseline || *m.CandidateMean != candidate || *m.Delta != delta {
			t.Fatalf("unexpected metric: %+v, want %d pairs, %v → %v (%v)", m, n, baseline, candidate, delta)
		}
	}

	left := trace.Summary{Duration: 3 * time.Second, Usage: trace.Usage{InputTokens: 100, InputComplete: true}}
	right := trace.Summary{Duration: 2 * time.Second, Usage: trace.Usage{InputTokens: 80, InputComplete: true}}
	add("paired", left, right, eval.Pass)
	add("faster failure", left, trace.Summary{Duration: 1, Usage: trace.Usage{InputComplete: true}}, eval.Fail)
	m := metrics()
	check(m.InputTokens, 1, 100, 80, -20)
	check(m.Duration, 1, 3e9, 2e9, -1e9)
	if m.OutputTokens != (eval.Metric{}) {
		t.Fatalf("expected absent output means: %+v", m.OutputTokens)
	}
	left.Duration = 0
	right.Usage.InputComplete = false
	left.Usage.OutputComplete, right.Usage.OutputComplete = true, true
	right.Usage.OutputTokens = 5
	add("partial", left, right, eval.Pass)
	m = metrics()
	check(m.InputTokens, 1, 100, 80, -20)
	check(m.Duration, 1, 3e9, 2e9, -1e9)
	check(m.OutputTokens, 1, 0, 5, 5)

	// A known zero counts. A token difference of one must survive rounding
	// of the two means even when both totals overflow int64.
	left.Usage, right.Usage = trace.Usage{OutputComplete: true, OutputTokens: math.MaxInt64}, trace.Usage{OutputComplete: true, OutputTokens: math.MaxInt64 - 1}
	add("large", left, right, eval.Pass)
	add("large again", left, right, eval.Pass)
	m = metrics()
	check(m.OutputTokens, 3, 2*float64(math.MaxInt64)/3, 2*float64(math.MaxInt64)/3, 1)
}
