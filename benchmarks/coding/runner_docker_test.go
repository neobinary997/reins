package coding

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestDockerCodingBatch(t *testing.T) {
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
		wantTools := map[string]int{"batch-paused-run": 3, "csv-acceptance-order": 3, "eval-snapshot-isolation": 3}
		if variant == "reference" {
			wantTools["batch-paused-run"] = 5
			wantTools["csv-acceptance-order"] = 5
		}
		result, err := runner.run(ctx, batch.Options{ID: "history-" + variant, Variant: variant, Parallelism: 2})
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
