//go:build !reins_pre_repeat && !reins_pre_window && !reins_v03

package main

import (
	"context"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/benchmarks/coding/matrix"
	"github.com/neobinary997/reins/repeat"
	"github.com/neobinary997/reins/window"
)

const matrixGroups = "BCDE"

func revisionPolicies(v matrix.Variant, m reins.Model, store *snapshotStore, _ context.CancelFunc) (reins.Model, func(*reins.RunOptions)) {
	return m, func(o *reins.RunOptions) {
		o.MaxTokens = v.Limit()
		if v.Window() {
			first := reins.Turn{RunID: "setup", Messages: o.History}
			o.PrepareMessages = window.Policy{Limit: 4096, Reserve: 512, Strict: true, Tools: map[string]window.Reducer{"read_file": store.archiveFirstTurn(first)}}.Prepare
		}
		if v.Hints() {
			o.DecisionHint = repeat.Policy{Classify: func(r repeat.Result) repeat.Fact {
				return repeat.Fact{Operation: r.Call.Name + " " + string(r.Call.Arguments), Outcome: r.Content, Progress: "read-only"}
			}}.Hint
		}
	}
}
