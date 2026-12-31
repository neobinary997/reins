package coding

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/neobinary997/reins/batch"
)

// Use raw paired values. Subtracting rounded means can hide small changes,
// and sums of individually valid token counts can overflow int64.
type pairedTotals struct {
	pairs           int
	base, candidate big.Int
}

func (t *pairedTotals) add(a, b int64) {
	t.pairs++
	t.base.Add(&t.base, big.NewInt(a))
	t.candidate.Add(&t.candidate, big.NewInt(b))
}

func (t *pairedTotals) print(b *strings.Builder, name string) {
	fmt.Fprintf(b, "metric=%s pairs=%d ", name, t.pairs)
	if t.pairs == 0 {
		b.WriteString("total=unknown delta=unknown reduction=unknown\n")
		return
	}
	delta := new(big.Int).Sub(&t.candidate, &t.base)
	fmt.Fprintf(b, "total=%s->%s delta=%s reduction=", &t.base, &t.candidate, delta)
	if t.base.Sign() == 0 {
		b.WriteString("unknown\n")
		return
	}
	percent := new(big.Rat).SetFrac(delta.Mul(delta, big.NewInt(-100)), &t.base)
	fmt.Fprintf(b, "%s%%\n", percent.FloatString(2))
}

type position struct {
	round int
	id    string
}

func indexSamples(a experimentArchive) map[position]batch.ArchivedSample {
	m := make(map[position]batch.ArchivedSample, len(a.Batch.Samples))
	for _, s := range a.Batch.Samples {
		m[position{s.Round, s.CaseID}] = s
	}
	return m
}

func (a experimentArchive) wallTime() string {
	if a.WallNS == nil {
		return "unknown"
	}
	return fmt.Sprint(*a.WallNS)
}
