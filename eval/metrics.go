package eval

import "math/big"

// Totals partitions the planned cases by change, including missing reports.
type Totals struct {
	Planned      int
	Improved     int
	Regressed    int
	BothPassed   int
	BothFailed   int
	Inconclusive int
}

// Comparable returns the common denominator for both pass rates.
func (t Totals) Comparable() int { return t.Planned - t.Inconclusive }

// BaselinePassed counts baseline successes among comparable cases.
func (t Totals) BaselinePassed() int { return t.BothPassed + t.Regressed }

// CandidatePassed counts candidate successes among comparable cases.
func (t Totals) CandidatePassed() int { return t.BothPassed + t.Improved }

// Metrics compares resource use for cases that passed on both sides.
// Each metric selects its own pairs with complete data. Duration is in nanoseconds.
type Metrics struct {
	InputTokens  Metric
	OutputTokens Metric
	Duration     Metric
}

// Metric reports means over the same pairs and their candidate-minus-baseline
// difference. All three values are nil when Pairs is zero.
type Metric struct {
	Pairs         int
	BaselineMean  *float64
	CandidateMean *float64
	Delta         *float64
}

// Summarize aggregates rows produced by Compare, including repeated cases
// across rounds. It uses individual paired measurements, never rounded means.
// An unrecognized change counts as inconclusive. Missing summaries contribute
// no measurements.
func Summarize(cases []CaseComparison) (Totals, Metrics) {
	t := Totals{Planned: len(cases)}
	var input, output, duration pairedSum
	for _, c := range cases {
		switch c.Change {
		case Improved:
			t.Improved++
		case Regressed:
			t.Regressed++
		case BothFailed:
			t.BothFailed++
		case BothPassed:
			t.BothPassed++
			a, b := c.Baseline.Summary, c.Candidate.Summary
			if a == nil || b == nil {
				continue
			}
			if a.Usage.InputComplete && b.Usage.InputComplete {
				input.add(a.Usage.InputTokens, b.Usage.InputTokens)
			}
			if a.Usage.OutputComplete && b.Usage.OutputComplete {
				output.add(a.Usage.OutputTokens, b.Usage.OutputTokens)
			}
			// Zero also represents missing or reversed timestamps in Trace v1.
			if a.Duration > 0 && b.Duration > 0 {
				duration.add(int64(a.Duration), int64(b.Duration))
			}
		default:
			t.Inconclusive++
		}
	}
	return t, Metrics{InputTokens: input.metric(), OutputTokens: output.metric(), Duration: duration.metric()}
}

// Sum exactly so large batches cannot overflow and a small delta survives
// even when the rounded means are indistinguishable.
type pairedSum struct {
	n                   int
	baseline, candidate big.Int
}

func (s *pairedSum) add(a, b int64) {
	s.n++
	s.baseline.Add(&s.baseline, big.NewInt(a))
	s.candidate.Add(&s.candidate, big.NewInt(b))
}

func (s *pairedSum) metric() Metric {
	if s.n == 0 {
		return Metric{}
	}
	mean := func(sum *big.Int) *float64 {
		v, _ := new(big.Rat).SetFrac(sum, big.NewInt(int64(s.n))).Float64()
		return &v
	}
	delta := new(big.Int).Sub(&s.candidate, &s.baseline)
	return Metric{Pairs: s.n, BaselineMean: mean(&s.baseline), CandidateMean: mean(&s.candidate), Delta: mean(delta)}
}
