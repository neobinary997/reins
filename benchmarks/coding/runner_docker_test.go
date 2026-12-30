package coding

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestDockerCodingBatch(t *testing.T) {
	testDockerCodingBatch(t, false)
}

func TestDockerFinishHints(t *testing.T) {
	testDockerCodingBatch(t, true)
}

func testDockerCodingBatch(t *testing.T, finish bool) {
	t.Helper()
	if os.Getenv("REINS_TEST_DOCKER") != "1" {
		t.Skip("requires Docker and the pinned Git history")
	}
	ctx := context.Background()
	tasks, err := loadTasks("testdata")
	if err != nil {
		t.Fatal(err)
	}
	run := func(variant string, want eval.Outcome) batch.Result {
		t.Helper()
		runner := codingRunner{repo: "../..", scripted: variant, diagnostics: make(map[string]sampleDiagnostics)}
		label := variant
		if finish {
			// Prepare a trusted script for each case. In this experiment it
			// must see the finish hint before it will return the final answer.
			models := make(map[string]reins.Model)
			for _, spec := range tasks {
				w, err := spec.workspace(ctx, runner.repo)
				if err != nil {
					t.Fatal(err)
				}
				m, err := scriptedModel(ctx, runner.repo, spec, w, variant)
				if err != nil {
					t.Fatal(err)
				}
				generate := m.Generate
				m.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) {
					last := req.Messages[len(req.Messages)-1].Result
					ready := last != nil && last.CallID == "tests" && last.ErrorKind == ""
					if strings.Contains(req.System, "Summarize the changes and test results now") != ready {
						return reins.Reply{}, errors.New("finish hint disagrees with public results")
					}
					return generate(ctx, req)
				}
				models[spec.ID] = m
			}
			runner.newModel = func(id string) reins.Model { return models[id] }
			runner.scripted, runner.system, runner.finishHints = "", codingPrompt, true
			label += "-" + finishPromptVersion
		}
		wantTools := map[string]int{"batch-paused-run": 3, "csv-acceptance-order": 3, "eval-snapshot-isolation": 3}
		if variant == "reference" {
			wantTools["batch-paused-run"] = 5
			wantTools["csv-acceptance-order"] = 5
		}
		result, err := runner.run(ctx, batch.Options{ID: "history-" + label, Variant: label, Parallelism: 2})
		if err != nil || len(result.Samples) != len(tasks) {
			t.Fatalf("%s: %d samples, err=%v", variant, len(result.Samples), err)
		}
		for i, s := range result.Samples {
			spec := tasks[i]
			if s.CaseID != spec.ID || s.Status != batch.Completed || s.Outcome != want || s.StopReason != trace.Completed ||
				s.Input == nil || s.Report == nil || len(s.Report.Errors) != 0 || len(s.Input.Evidence) != 2 ||
				s.Report.Summary.ToolsStarted != wantTools[spec.ID] {
				t.Fatalf("%s/%s: status=%s outcome=%s stop=%s errors=%v report=%+v", variant, s.CaseID, s.Status, s.Outcome, s.StopReason, s.Errors, s.Report)
			}
			if want == eval.CaseFailed {
				raw, ok := s.Input.EvidenceText("acceptance_tests", "")
				if !ok || !strings.Contains(raw, spec.Failure) {
					t.Fatalf("%s did not trigger the intended assertion", s.CaseID)
				}
			}
			d := runner.diagnostics[s.RunID]
			if !d.matches(s) || d.StepsAfterPublicPass == nil || *d.StepsAfterPublicPass != 1 ||
				d.RepeatedTests != 0 || d.ReadBytes == 0 || d.RepeatedReadBytes != 0 {
				t.Fatalf("%s/%s: unexpected tool counts %+v", variant, s.CaseID, d)
			}
			t.Logf("%s/%s: stop=%s outcome=%s tools=%d", variant, s.CaseID, s.StopReason, s.Outcome, s.Report.Summary.ToolsStarted)
		}
		return result
	}
	base := run("reference", eval.CasePassed)
	candidate := run("regression", eval.CaseFailed)
	diff, err := batch.Compare(base, candidate)
	if err != nil || diff.Totals.Regressed != len(tasks) {
		t.Fatalf("comparison: %+v, %v", diff.Totals, err)
	}
	for _, row := range diff.Rounds[0].Cases {
		for _, check := range row.Checks {
			want := eval.CheckPassed
			if check.Name == "acceptance_tests" {
				want = eval.CheckFailed
			}
			if !check.Required || check.Baseline != eval.CheckPassed || check.Candidate != want {
				t.Errorf("%s: unexpected change %+v", row.CaseID, check)
			}
		}
	}
}
