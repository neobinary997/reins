//go:build !reins_v03

package coding

import (
	"context"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

const runBudgetVariant = "-sdk-limit"

func configureRunLimit(m reins.Model, opts *reins.RunOptions, limit int64, _ context.CancelCauseFunc) reins.Model {
	opts.MaxTokens = limit
	return m
}

func matchesRunLimit(r trace.Run, limit int64) bool {
	return r.MaxTokens == limit
}
