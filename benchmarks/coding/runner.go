package coding

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

// Choose either a known repair or an independent model factory. Only the
// trusted scripted model needs access to the historical repair.
type codingRunner struct {
	repo        string
	scripted    string
	newModel    func(caseID string) reins.Model
	system      string
	maxSteps    int
	diagnostics map[string]sampleDiagnostics
}

// Bump v1 when the fixed tasks, tools, sandbox or checks change. The
// model and system prompt belong to the caller's variant, not the suite.
func codingRevision(steps int, timeout time.Duration) string {
	return fmt.Sprintf("reins-history-v1/steps=%d/timeout=%s", steps, timeout)
}

func requiredChecks() []string {
	return []string{"completed", "public_tests", "acceptance_tests"}
}

func (r codingRunner) run(ctx context.Context, opts batch.Options) (batch.Result, error) {
	if (r.newModel == nil) == (r.scripted == "") || r.maxSteps < 0 {
		return batch.Result{}, fmt.Errorf("%w: expected one model source and a nonnegative step limit", eval.ErrInvalidInput)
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
	suite := batch.Suite{Revision: codingRevision(r.maxSteps, opts.Timeout)}
	specs := make(map[string]task, len(tasks))
	for _, spec := range tasks {
		specs[spec.ID] = spec
		suite.Cases = append(suite.Cases, batch.Case{
			Task:     eval.Case{ID: spec.ID, Input: spec.Prompt},
			Checks:   codingChecks(spec),
			Required: requiredChecks(),
		})
	}

	var diagnosticsMu sync.Mutex
	return batch.Run(ctx, suite, opts, func(ctx context.Context, sample batch.Sample) (batch.Environment, error) {
		spec := specs[sample.Task.ID]
		w, err := spec.workspace(ctx, r.repo)
		if err != nil {
			return batch.Environment{}, err
		}
		var model reins.Model
		if r.scripted != "" {
			model, err = scriptedModel(ctx, r.repo, spec, w, r.scripted)
			if err != nil {
				return batch.Environment{}, err
			}
		} else {
			model = r.newModel(spec.ID)
		}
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
					Observe: func(_ context.Context, event reins.Event) {
						if event.Kind == reins.StepStarted {
							w.progress.step++
						}
					},
				})
				if r.diagnostics != nil && result.Trace.ID != "" {
					d := sampleDiagnostics{Round: sample.Round, CaseID: spec.ID, toolDiagnostics: w.progress.snapshot()}
					diagnosticsMu.Lock()
					r.diagnostics[result.Trace.ID] = d
					diagnosticsMu.Unlock()
				}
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
