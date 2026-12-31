//go:build reins_v03 || (!reins_pre_repeat && !reins_pre_window)

package coding

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/benchmarks/coding/matrix"
)

// The local service repeats a successful package test up to four times.
// It decides from the received request alone, without access to the group.
func retestingModel(model reins.Model) reins.Model {
	generate := model.Generate
	model.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) {
		reply, err := generate(ctx, req)
		if err != nil || reply.FinishReason != reins.FinishStop {
			return reply, err
		}
		passes := 0
		for _, m := range req.Messages {
			if r := m.Result; r != nil && r.CallID == "tests" && r.ErrorKind == "" && r.Content == "Tests passed." {
				passes++
			}
		}
		if passes == 0 || (req.System != "" && passes != 3) {
			return reins.Reply{}, fmt.Errorf("unexpected test history or hint")
		}
		if req.System == "" && passes < 4 {
			return toolCall("tests", "run_tests", "{}"), nil
		}
		return reply, nil
	}
	return model
}

func TestV04Matrix(t *testing.T) {
	matrix.Run(t, matrixGroups, func(t *testing.T, v matrix.Variant) {
		for _, name := range []string{"reference", "long-log-reference"} {
			t.Run(name, func(t *testing.T) { runRepairMatrix(t, v, name) })
		}
	})
}

func runRepairMatrix(t *testing.T, v matrix.Variant, name string) {
	ctx := context.Background()
	var cfg experimentConfig
	if err := readJSON("configs/"+name+".json", &cfg); err != nil {
		t.Fatal(err)
	}
	opts, err := cfg.options()
	if err != nil {
		t.Fatal(err)
	}
	opts.Variant = v.ID()
	opts.ID = opts.Variant + "-" + name
	r := codingRunner{repo: "../..", suite: cfg.Suite, maxSteps: cfg.MaxSteps, maxRunTokens: v.Limit(), diagnostics: map[string]sampleDiagnostics{}}
	configureMatrix(&r, v)
	// An application limit is verified by TestRunTokenThreshold on both
	// builds. Only SDK-enforced limits appear on the trace itself.
	traceLimit := v.Limit()
	if runBudgetVariant == "-app-limit" {
		traceLimit = 0
	}
	tasks, err := suiteTasks(filepath.Join(r.repo, "benchmarks/coding/testdata"), cfg.Suite)
	if err != nil {
		t.Fatal(err)
	}
	models := map[string]reins.Model{}
	counts := map[string]*matrix.Metrics{}
	for _, spec := range tasks {
		w, err := spec.workspace(ctx, r.repo)
		if err != nil {
			t.Fatal(err)
		}
		script, err := scriptedModel(ctx, r.repo, spec, w, cfg.Scripted)
		if err != nil {
			t.Fatal(err)
		}
		if v.Local && spec.ID == "batch-paused-run" {
			script = retestingModel(script)
		}
		counts[spec.ID] = &matrix.Metrics{}
		models[spec.ID] = v.Model(t, script, counts[spec.ID])
	}
	r.newModel = func(id string) reins.Model { return models[id] }
	start := time.Now()
	result, err := r.run(ctx, opts)
	wall := time.Since(start)
	metrics := map[string]*matrix.Metrics{}
	for _, s := range result.Samples {
		d := r.diagnostics[s.RunID]
		m := counts[s.CaseID]
		if d.Reads == nil || d.Requests == nil || m == nil || d.Requests.After != m.AfterBytes || d.FirstPublicPassStep == 0 {
			t.Errorf("%s: missing metrics or successful public test", s.CaseID)
			continue
		}
		m.BeforeBytes = d.Requests.Before
		m.ExactRereads = d.Reads.ExactRereads
		m.RepeatedTests = d.RepeatedTests
		metrics[s.RunID] = m
		wantHints, wantRepeats := 0, 0
		if v.Local && s.CaseID == "batch-paused-run" {
			wantRepeats = 3
			if v.Hints() {
				wantHints, wantRepeats = 1, 2
			}
		}
		trimmed := v.Window() && s.CaseID == longLogCase
		if s.Input == nil || !matchesRunLimit(s.Input.Trace, traceLimit) || m.Hints != wantHints || m.RepeatedTests != wantRepeats || m.ExactRereads != 0 ||
			(trimmed && (m.AfterBytes >= m.BeforeBytes || d.Requests.Changed != 3)) || (!trimmed && wantHints == 0 && m.BeforeBytes != m.AfterBytes) {
			t.Errorf("%s: unexpected metrics %+v requests=%+v", s.CaseID, m, d.Requests)
		}
	}
	v.Save(t, name, result, wall, metrics)
	if err != nil {
		t.Fatal(err)
	}
}
