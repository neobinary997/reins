//go:build !reins_pre_repeat && !reins_pre_window && !reins_v03

package coding

import (
	"context"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/benchmarks/coding/matrix"
	"github.com/neobinary997/reins/repeat"
)

const matrixGroups = "BCDE"

func configureMatrix(r *codingRunner, v matrix.Variant) {
	if v.Window() {
		r.prepareMessages = incidentWindow().Prepare
	}
	if !v.Hints() {
		return
	}
	r.configure = func(opts *reins.RunOptions, p *sampleProgress) {
		// Each scripted step makes one call. Save the version at completion,
		// since a later edit must not change facts for an earlier decision.
		versions := map[int]int{}
		observe := opts.Observe
		opts.Observe = func(ctx context.Context, e reins.Event) {
			observe(ctx, e)
			if e.Kind == reins.ToolFinished {
				versions[p.step] = p.counts.WorkspaceVersion
			}
		}
		opts.DecisionHint = repeat.Policy{Classify: func(result repeat.Result) repeat.Fact {
			version, ok := versions[result.Step]
			if !ok {
				return repeat.Fact{}
			}
			return classifyWorkspaceResult(result, version)
		}}.Hint
	}
}
