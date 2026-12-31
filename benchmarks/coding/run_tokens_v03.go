//go:build reins_v03

package coding

import (
	"context"
	"io"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

const runBudgetVariant = "-app-limit"

// The v0.3.0 control has no SDK limit. Track attempts per sample and
// cancel between completed tool batches. The outer budget still owns the
// whole batch, including unknown usage and simultaneous interruptions.
func configureRunLimit(m reins.Model, opts *reins.RunOptions, limit int64, abort context.CancelCauseFunc) reins.Model {
	if limit == 0 {
		return m
	}
	b := newBudget(limit, io.Discard)
	observe := opts.Observe
	var progress sampleProgress
	var requested bool
	opts.Observe = func(ctx context.Context, e reins.Event) {
		observe(ctx, e)
		switch e.Kind {
		case reins.StepStarted:
			progress.step++
			requested = false
		case reins.ToolRequested:
			requested = true
		case reins.StepFinished:
			if requested && e.Status == trace.Succeeded && progress.step < opts.MaxSteps && b.stop() == errBudgetExhausted {
				abort(errRunLimit)
			}
		}
	}
	return b.wrap(m, &progress, &sampleDiagnostics{})
}

func matchesRunLimit(r trace.Run, limit int64) bool {
	return limit == 0 // Legacy traces have no SDK threshold field.
}
