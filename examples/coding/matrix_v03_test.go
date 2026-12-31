//go:build reins_v03

package main

import (
	"context"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/benchmarks/coding/matrix"
	"github.com/neobinary997/reins/trace"
)

const matrixGroups = "A"

// Only the fixed 8+2 service is metered. Stop after the last tool batch,
// never between a request and the corresponding tool execution.
func revisionPolicies(v matrix.Variant, m reins.Model, _ *snapshotStore, cancel context.CancelFunc) (reins.Model, func(*reins.RunOptions)) {
	if !v.Local {
		return m, func(*reins.RunOptions) {}
	}
	var used int64
	var stop bool
	generate := m.Generate
	m.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) {
		r, err := generate(ctx, req)
		if len(r.Attempts) != 1 || r.Attempts[0].InputTokens == nil || r.Attempts[0].OutputTokens == nil {
			used = v.Limit()
		} else {
			used += *r.Attempts[0].InputTokens + *r.Attempts[0].OutputTokens
		}
		stop = len(r.Calls) > 0 && used >= v.Limit()
		return r, err
	}
	return m, func(o *reins.RunOptions) {
		o.Observe = func(_ context.Context, e reins.Event) {
			if stop && e.Kind == reins.StepFinished && e.Status == trace.Succeeded {
				cancel()
			}
		}
	}
}
