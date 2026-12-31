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
	configure       func(*reins.RunOptions, *sampleProgress)
	prepareMessages func(context.Context, reins.Request) ([]reins.Message, error)
	repo            string
	suite           string
	scripted        string
	newModel        func(caseID string) reins.Model
	system          string
	finishHints     bool
	maxRunTokens    int64
	maxSteps        int
	diagnostics     map[string]sampleDiagnostics
	liveModel       string
	budget          *tokenBudget
}

// Bump v1 when the fixed tasks, tools, sandbox or checks change. The
// model and system prompt belong to the caller's variant, not the suite.
func codingRevision(suite string, steps int, timeout time.Duration, maxTokens, maxRunTokens int64) string {
	if suite == "" {
		suite = "history-v1"
	}
	revision := fmt.Sprintf("reins-%s/steps=%d/timeout=%s", suite, steps, timeout)
	if maxTokens > 0 {
		revision += fmt.Sprintf("/max-tokens=%d", maxTokens)
	}
	if maxRunTokens > 0 {
		revision += fmt.Sprintf("/run-tokens=%d", maxRunTokens)
	}
	return revision
}

func requiredChecks() []string {
	return []string{"completed", "public_tests", "acceptance_tests"}
}

func (r codingRunner) run(ctx context.Context, opts batch.Options) (batch.Result, error) {
	if (r.newModel == nil) == (r.scripted == "") || r.maxSteps < 0 {
		return batch.Result{}, fmt.Errorf("%w: expected one model source and a nonnegative step limit", eval.ErrInvalidInput)
	}
	dir := filepath.Join(r.repo, "benchmarks", "coding", "testdata")
	tasks, err := suiteTasks(dir, r.suite)
	if err != nil {
		return batch.Result{}, err
	}
	if r.maxSteps == 0 {
		r.maxSteps = 20
	}
	if opts.Timeout == 0 {
		opts.Timeout = 5 * time.Minute
	}
	var limit int64
	if r.budget != nil {
		if r.scripted != "" || opts.Parallelism > 1 || r.budget.MaxTokens <= 0 {
			return batch.Result{}, fmt.Errorf("%w: -max-tokens requires a positive limit and serial live execution", eval.ErrInvalidInput)
		}
		limit = r.budget.MaxTokens
	}
	suite := batch.Suite{Revision: codingRevision(r.suite, r.maxSteps, opts.Timeout, limit, r.maxRunTokens)}
	specs := make(map[string]task, len(tasks))
	for _, spec := range tasks {
		specs[spec.ID] = spec
		suite.Cases = append(suite.Cases, batch.Case{
			Task:     eval.Case{ID: spec.ID, Input: spec.Prompt},
			Checks:   codingChecks(spec),
			Required: requiredChecks(),
		})
	}

	if r.budget != nil {
		if err := r.budget.plan(r.repo, r.liveModel, suite, opts, r.maxSteps); err != nil {
			return batch.Result{}, err
		}
	}
	batchCtx, stopBatch := context.WithCancelCause(ctx)
	defer stopBatch(nil)
	var diagnosticsMu sync.Mutex
	result, err := batch.Run(batchCtx, suite, opts, func(ctx context.Context, sample batch.Sample) (batch.Environment, error) {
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
		d := sampleDiagnostics{Round: sample.Round, CaseID: spec.ID}
		local := r
		model = local.measureRequests(model, &d)
		if r.finishHints {
			model = w.progress.withFinishHints(model, r.maxSteps)
		}
		var interrupted bool
		var closeSample func(context.Context) error
		if r.budget != nil {
			model = r.budget.wrap(model, &w.progress, &d)
			// Close runs after final evidence and evaluation, before the next
			// serial slot. A completed last sample needs no cancellation.
			closeSample = func(context.Context) error {
				hasNext := sample.Round < opts.Repeats || spec.ID != tasks[len(tasks)-1].ID
				if reason := r.budget.stop(); reason != nil && (hasNext || interrupted) {
					stopBatch(reason)
				}
				return nil
			}
		}
		return batch.Environment{
			Close: closeSample,
			Run: func(ctx context.Context) (trace.Run, error) {
				run, err := local.runAgent(ctx, model, w, spec)
				interrupted = errors.Is(err, errBudgetExhausted) || errors.Is(err, errUsageUnknown)
				if r.diagnostics != nil && run.ID != "" {
					d.toolDiagnostics = w.progress.snapshot()
					diagnosticsMu.Lock()
					r.diagnostics[run.ID] = d
					diagnosticsMu.Unlock()
				}
				return run, err
			},
			Collect: func(ctx context.Context, runID string) ([]eval.Evidence, error) {
				return w.collect(ctx, spec, filepath.Join(dir, spec.fixtureID()), runID)
			},
		}, nil
	})
	if cause := context.Cause(batchCtx); cause != nil && !errors.Is(err, cause) {
		err = errors.Join(err, cause)
	}
	return result, err
}

func (r codingRunner) runAgent(ctx context.Context, model reins.Model, w *workspace, spec task) (trace.Run, error) {
	runCtx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	var toolsRequested bool
	opts := reins.RunOptions{
		System: r.system, MaxSteps: r.maxSteps, PrepareMessages: r.prepareMessages,
		Observe: func(_ context.Context, event reins.Event) {
			switch event.Kind {
			case reins.StepStarted:
				w.progress.step++
				toolsRequested = false
			case reins.ToolRequested:
				toolsRequested = true
			case reins.StepFinished:
				// A final answer and the step limit both take precedence.
				if r.budget == nil || !toolsRequested || event.Status != trace.Succeeded || w.progress.step >= r.maxSteps {
					return
				}
				if reason := r.budget.stop(); reason != nil {
					abort(reason)
				}
			}
		},
	}
	if r.configure != nil {
		r.configure(&opts, &w.progress)
	}
	model = configureRunLimit(model, &opts, r.maxRunTokens, abort)
	agent, err := reins.New(model, w.tools(spec.PublicTest, abort)...)
	if err != nil {
		return trace.Run{}, err
	}
	result, err := agent.RunWith(runCtx, spec.Prompt, opts)
	if context.Cause(runCtx) == errRunLimit && result.Trace.StopReason == trace.ContextCanceled {
		// Preserve the legacy SDK stop reason and label the application
		// cause separately. Final files still require independent checks.
		result.Trace.Metadata = map[string]string{"codingbench.stop": "token_limit"}
		return result.Trace, nil
	}
	// A sandbox abort must not cancel other samples or lose its cause.
	if cause := context.Cause(runCtx); cause != nil && !errors.Is(err, cause) {
		err = errors.Join(err, cause)
	}
	return result.Trace, err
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
