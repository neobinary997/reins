package coding

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strings"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/trace"
)

var (
	errRunLimit        = errors.New("per-run token limit")
	errBudgetExhausted = errors.New("budget_exhausted")
	errUsageUnknown    = errors.New("usage_unknown")
)

// A budget belongs to one serial batch. Keep the known subtotals even for
// calls that fail or time out before the sample gets an evaluation report.
type tokenBudget struct {
	MaxTokens int64 `json:"maxTokens"`
	trace.Usage
	warned bool
	out    io.Writer
}

func newBudget(limit int64, out io.Writer) *tokenBudget {
	return &tokenBudget{MaxTokens: limit, out: out, Usage: trace.Usage{InputComplete: true, OutputComplete: true}}
}

func (b *tokenBudget) UnmarshalJSON(data []byte) error {
	fields := map[string]any{
		"maxTokens": &b.MaxTokens, "InputTokens": &b.InputTokens, "OutputTokens": &b.OutputTokens,
		"InputComplete": &b.InputComplete, "OutputComplete": &b.OutputComplete,
	}
	if arguments(data, fields) != nil || len(fields) != 0 || b.MaxTokens <= 0 || b.InputTokens < 0 || b.OutputTokens < 0 {
		return errors.New("invalid token budget")
	}
	return nil
}

func addTokens(total *int64, complete *bool, n *int64) {
	switch {
	case n == nil || *n < 0:
		*complete = false
	case *n > math.MaxInt64-*total:
		*total, *complete = math.MaxInt64, false
	default:
		*total += *n
	}
}

func (b *tokenBudget) stop() error {
	if !b.InputComplete || !b.OutputComplete || b.InputTokens > math.MaxInt64-b.OutputTokens {
		return errUsageUnknown
	}
	if b.InputTokens+b.OutputTokens >= b.MaxTokens {
		return errBudgetExhausted
	}
	return nil
}

// A timed-out run may have consumed tokens without producing a report.
// Only compare exact totals when every started run has a report.
func (b *tokenBudget) matchesReports(samples []batch.SampleResult) bool {
	var in, out int64
	inComplete, outComplete, missing := true, true, false
	for _, s := range samples {
		if s.Report == nil {
			missing = missing || s.RunID != ""
			continue
		}
		u := s.Report.Summary.Usage
		addTokens(&in, &inComplete, &u.InputTokens)
		addTokens(&out, &outComplete, &u.OutputTokens)
		inComplete = inComplete && u.InputComplete
		outComplete = outComplete && u.OutputComplete
	}
	if missing {
		return b.InputTokens >= in && b.OutputTokens >= out
	}
	return b.InputTokens == in && b.OutputTokens == out && b.InputComplete == inComplete && b.OutputComplete == outComplete
}

func (b *tokenBudget) summary() string {
	return fmt.Sprintf("input_tokens=%d input_complete=%t output_tokens=%d output_complete=%t max_tokens=%d",
		b.InputTokens, b.InputComplete, b.OutputTokens, b.OutputComplete, b.MaxTokens)
}

// Check before forwarding, but always hand the last reply back to the loop.
// The runner stops between steps, after the tools in that reply have run.
func (b *tokenBudget) wrap(m reins.Model, progress *sampleProgress, d *sampleDiagnostics) reins.Model {
	generate := m.Generate
	if generate == nil {
		return m // Preserve reins.New's model validation.
	}
	m.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) {
		if err := b.stop(); err != nil {
			return reins.Reply{}, err
		}
		reply, err := generate(ctx, req)
		var succeeded bool
		for _, a := range reply.Attempts {
			succeeded = succeeded || a.Err == nil
			addTokens(&b.InputTokens, &b.InputComplete, a.InputTokens)
			addTokens(&b.OutputTokens, &b.OutputComplete, a.OutputTokens)
		}
		if len(reply.Attempts) == 0 || err == nil && !succeeded {
			// A successful return cannot be explained by failed attempts alone.
			b.InputComplete, b.OutputComplete = false, false
		}
		fmt.Fprintf(b.out, "round=%d case=%s step=%d attempts=%d %s\n", d.Round, d.CaseID, progress.step, len(reply.Attempts), b.summary())
		// Compare with ceil(4*limit/5) without overflowing either sum.
		if !b.warned && b.InputTokens >= b.MaxTokens-b.MaxTokens/5-b.OutputTokens {
			b.warned = true
			d.WarningStep = progress.step
			fmt.Fprintln(b.out, "warning: at least 80% of the token budget used")
		}
		if reason := b.stop(); reason != nil {
			d.BudgetEvent = reason.Error()
			fmt.Fprintf(b.out, "budget_event=%s\n", reason)
		}
		return reply, err
	}
	return m
}

func (b *tokenBudget) plan(repo, model string, suite batch.Suite, opts batch.Options, steps int) error {
	rounds := max(1, opts.Repeats)
	if rounds > math.MaxInt/len(suite.Cases)/steps {
		return errors.New("model decision plan too large")
	}
	n := rounds * len(suite.Cases)
	fmt.Fprintf(b.out, "planned=%d max_decisions=%d max_tokens=%d (one request may exceed the threshold)\n", n, n*steps, b.MaxTokens)
	historical, ok := historicalUsage(repo, model, suite, opts, steps)
	if !ok {
		fmt.Fprintln(b.out, "historical_tokens=unknown")
		return nil
	}
	fmt.Fprintf(b.out, "historical_tokens=%d\n", historical)
	if historical > b.MaxTokens {
		fmt.Fprintln(b.out, "warning: historical usage exceeds budget, batch may stop early")
	}
	return nil
}

// The pinned baseline predates token budgets. Use it only to estimate the
// cost of repeating the same workload, never as a paired comparison.
func historicalUsage(repo, model string, suite batch.Suite, opts batch.Options, steps int) (int64, bool) {
	if !modelCode.MatchString(model) || strings.Contains(suite.Revision, "/run-tokens=") {
		return 0, false
	}
	var a experimentArchive
	r, err := a.load(filepath.Join(repo, "benchmarks", "coding", "baselines", model+".json"))
	if err != nil || a.Budget != nil || a.Config.Parallelism != max(1, opts.Parallelism) ||
		r.Variant != opts.Variant || r.SuiteRevision != codingRevision(a.Config.Suite, steps, opts.Timeout, 0, 0) ||
		r.Repeats != max(1, opts.Repeats) || len(r.Cases) != len(suite.Cases) {
		return 0, false
	}
	var total int64
	complete := true
	for i, s := range r.Samples {
		if s.CaseID != suite.Cases[i%len(suite.Cases)].Task.ID || s.Status != batch.Completed || s.Report == nil {
			return 0, false
		}
		u := s.Report.Summary.Usage
		if !u.InputComplete || !u.OutputComplete {
			return 0, false
		}
		addTokens(&total, &complete, &u.InputTokens)
		addTokens(&total, &complete, &u.OutputTokens)
	}
	return total, complete
}
