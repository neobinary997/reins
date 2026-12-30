package coding

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

// newModel is called once per sample and may be called concurrently. Only
// the case ID is needed to select a scripted response for a historical task.
type codingRunner struct {
	repo     string
	newModel func(caseID string) reins.Model
	system   string
	maxSteps int
}

func (r codingRunner) run(ctx context.Context, opts batch.Options) (batch.Result, error) {
	if r.newModel == nil || r.maxSteps < 0 {
		return batch.Result{}, fmt.Errorf("%w: missing model factory or negative step limit", eval.ErrInvalidInput)
	}
	dir := filepath.Join(r.repo, "benchmarks", "coding", "testdata")
	tasks, err := loadTasks(dir)
	if err != nil {
		return batch.Result{}, err
	}
	if r.maxSteps == 0 {
		r.maxSteps = 20
	}
	if opts.Timeout == 0 {
		opts.Timeout = 5 * time.Minute
	}
	// Bump v1 when the fixed tasks, tools, sandbox or checks change. The
	// model and system prompt belong to the caller's variant, not the suite.
	suite := batch.Suite{Revision: fmt.Sprintf("reins-history-v1/steps=%d/timeout=%s", r.maxSteps, opts.Timeout)}
	specs := make(map[string]task, len(tasks))
	for _, spec := range tasks {
		specs[spec.ID] = spec
		suite.Cases = append(suite.Cases, batch.Case{
			Task:     eval.Case{ID: spec.ID, Input: spec.Prompt},
			Checks:   codingChecks(spec),
			Required: []string{"completed", "public_tests", "acceptance_tests"},
		})
	}

	return batch.Run(ctx, suite, opts, func(ctx context.Context, sample batch.Sample) (batch.Environment, error) {
		spec := specs[sample.Task.ID]
		w, err := spec.workspace(ctx, r.repo)
		if err != nil {
			return batch.Environment{}, err
		}
		model := r.newModel(spec.ID)
		return batch.Environment{
			Run: func(ctx context.Context) (trace.Run, error) {
				runCtx, abort := context.WithCancelCause(ctx)
				defer abort(nil)
				agent, err := reins.New(model, w.tools(spec.PublicTest, abort)...)
				if err != nil {
					return trace.Run{}, err
				}
				result, err := agent.RunWith(runCtx, sample.Task.Input, reins.RunOptions{
					System: r.system, MaxSteps: r.maxSteps,
				})
				// A sandbox abort must not cancel other samples or lose its cause.
				if cause := context.Cause(runCtx); cause != nil && !errors.Is(err, cause) {
					err = errors.Join(err, cause)
				}
				return result.Trace, err
			},
			Collect: func(ctx context.Context, runID string) ([]eval.Evidence, error) {
				return w.collect(ctx, spec, filepath.Join(dir, spec.ID), runID)
			},
		}, nil
	})
}

// collect reruns both checks against the final files, even if the agent
// already tested an intermediate version or the public assertions failed.
func (w *workspace) collect(ctx context.Context, spec task, dir, runID string) ([]eval.Evidence, error) {
	public, err := w.publicTests(ctx, spec.PublicTest, "")
	if err != nil {
		return nil, fmt.Errorf("public tests: %w", err)
	}
	first, err := testEvidence(runID, "public_tests", public)
	if err != nil {
		return nil, err
	}
	evidence := []eval.Evidence{first}
	if err := ctx.Err(); err != nil {
		return evidence, err
	}
	acceptance, err := w.acceptanceTests(ctx, spec, dir)
	if err != nil {
		return evidence, fmt.Errorf("acceptance tests: %w", err)
	}
	second, err := testEvidence(runID, "acceptance_tests", acceptance)
	if err != nil {
		return evidence, err
	}
	return append(evidence, second), nil
}
