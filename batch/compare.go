package batch

import (
	"fmt"
	"slices"
	"strings"

	"github.com/neobinary997/reins/eval"
)

// Counts describes one variant's observations. Covered is Passed + Failed.
// PassRate is nil when nothing was decidable. PrepareFailed is a diagnostic
// count and overlaps Unknown.
type Counts struct {
	Planned       int
	Passed        int
	Failed        int
	Unknown       int
	Covered       int
	PrepareFailed int
	PassRate      *float64
}

// Summary aggregates one batch by case ID and across all planned samples.
type Summary struct {
	ID            string
	Variant       string
	SuiteRevision string
	Repeats       int
	Cases         []CaseSummary
	Totals        Counts
}

// CaseSummary contains all observations of one planned case.
type CaseSummary struct {
	CaseID string
	Counts
}

// Summary uses the frozen batch, including positions with no report.
func (r Result) Summary() (Summary, error) {
	a := r.archive
	if a == nil {
		return Summary{}, fmt.Errorf("%w: no valid batch to summarize", eval.ErrInvalidInput)
	}
	out := Summary{ID: a.ID, Variant: a.Variant, SuiteRevision: a.SuiteRevision, Repeats: a.Repeats}
	for _, c := range a.Cases {
		out.Cases = append(out.Cases, CaseSummary{CaseID: c.ID})
	}
	for round := 1; round <= a.Repeats; round++ {
		outcomes, err := a.experiment(round).Outcomes()
		if err != nil {
			return Summary{}, err
		}
		for i, s := range a.round(round) {
			out.Cases[i].observe(outcomes[s.CaseID], s)
			out.Totals.observe(outcomes[s.CaseID], s)
		}
	}
	for i := range out.Cases {
		out.Cases[i].finish()
	}
	out.Totals.finish()
	slices.SortFunc(out.Cases, func(a, b CaseSummary) int { return strings.Compare(a.CaseID, b.CaseID) })
	return out, nil
}

func (c *Counts) observe(outcome eval.Outcome, s ArchivedSample) {
	c.Planned++
	switch outcome {
	case eval.CasePassed:
		c.Passed++
	case eval.CaseFailed:
		c.Failed++
	default:
		c.Unknown++
	}
	if slices.Contains(s.Stages, StagePrepare) {
		c.PrepareFailed++
	}
}

func (c *Counts) finish() {
	c.Covered = c.Passed + c.Failed
	c.PassRate = fraction(c.Passed, c.Covered)
}

func fraction(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	v := float64(n) / float64(d)
	return &v
}

// Comparison pairs two independent batches by round and case. Rounds retains
// the detailed eval.Compare results in one-based round order.
type Comparison struct {
	BaselineID       string
	CandidateID      string
	BaselineVariant  string
	CandidateVariant string
	SuiteRevision    string
	Repeats          int
	Cases            []CaseComparison
	Rounds           []eval.Comparison
	UnreportedRuns   []RunRef
	Statistics
}

// RunRef identifies a started run missing from the detailed evaluation reports.
type RunRef struct {
	BatchID string
	Round   int
	CaseID  string
	RunID   string
}

// CaseComparison aggregates observations of one case across rounds.
type CaseComparison struct {
	CaseID string
	Statistics
}

// Statistics separates independent observations from paired comparisons.
// Totals counts sample pairs. Metrics uses only pairs that passed on both sides.
type Statistics struct {
	Baseline  Counts
	Candidate Counts
	Totals    eval.Totals
	Rates     PairedRates
	Metrics   eval.Metrics
}

// PairedRates uses only pairs decidable on both sides. Rates are fractions.
// Delta is candidate minus baseline. All rates are nil when Pairs is zero.
type PairedRates struct {
	Pairs     int
	Baseline  *float64
	Candidate *float64
	Delta     *float64
}

// Compare compares frozen results from Run or Archive.Restore without invoking
// callbacks. All run IDs, including those without reports, must be disjoint.
// Incompatible inputs return an empty comparison and wrap eval.ErrInvalidInput.
func Compare(baseline, candidate Result) (Comparison, error) {
	a, b := baseline.archive, candidate.archive
	if a == nil || b == nil || a.ID == b.ID || a.Repeats != b.Repeats || a.SuiteRevision != b.SuiteRevision {
		return Comparison{}, fmt.Errorf("%w: expected distinct batches with matching rounds and revision", eval.ErrInvalidInput)
	}
	out := Comparison{
		BaselineID: a.ID, CandidateID: b.ID, BaselineVariant: a.Variant, CandidateVariant: b.Variant,
		SuiteRevision: a.SuiteRevision, Repeats: a.Repeats,
	}
	runs := make(map[string]bool)
	for _, side := range []*Archive{a, b} {
		for _, s := range side.Samples {
			if s.RunID == "" {
				continue
			}
			if runs[s.RunID] {
				return Comparison{}, fmt.Errorf("%w: run ID reused across samples", eval.ErrInvalidInput)
			}
			runs[s.RunID] = true
			if s.Report == nil {
				out.UnreportedRuns = append(out.UnreportedRuns, RunRef{side.ID, s.Round, s.CaseID, s.RunID})
			}
		}
	}

	// Compare sorts by case ID and checks the same fixed plan in every round.
	// Group the raw rows by case for both per-case and pooled paired metrics.
	rows := make([]eval.CaseComparison, len(a.Samples))
	for i := range a.Repeats {
		diff, err := eval.Compare(a.experiment(i+1), b.experiment(i+1))
		if err != nil {
			return Comparison{}, fmt.Errorf("round %d: %w", i+1, err)
		}
		out.Rounds = append(out.Rounds, diff)
		for j, row := range diff.Cases {
			rows[j*a.Repeats+i] = row
		}
	}
	left, err := baseline.Summary()
	if err != nil {
		return Comparison{}, err
	}
	right, err := candidate.Summary()
	if err != nil {
		return Comparison{}, err
	}
	out.Statistics = statistics(left.Totals, right.Totals, rows)
	for j, c := range left.Cases {
		pairs := rows[j*a.Repeats : (j+1)*a.Repeats]
		out.Cases = append(out.Cases, CaseComparison{
			CaseID: c.CaseID, Statistics: statistics(c.Counts, right.Cases[j].Counts, pairs),
		})
	}
	return out, nil
}

func statistics(a, b Counts, rows []eval.CaseComparison) Statistics {
	t, metrics := eval.Summarize(rows)
	n := t.Comparable()
	rates := PairedRates{
		Pairs: n, Baseline: fraction(t.BaselinePassed(), n), Candidate: fraction(t.CandidatePassed(), n),
		Delta: fraction(t.Improved-t.Regressed, n),
	}
	return Statistics{Baseline: a, Candidate: b, Totals: t, Rates: rates, Metrics: metrics}
}
