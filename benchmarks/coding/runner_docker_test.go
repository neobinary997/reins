package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

// The test harness prepares known answers outside the agent workspace.
// Only the model's edit_file calls can change the actual candidate files.
type scriptedEdit struct {
	path, before, after string
}

func repairModel(prompt string, edits []scriptedEdit) reins.Model {
	i := 0
	return reins.Model{Name: "scripted-repair", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		last := req.Messages[len(req.Messages)-1]
		if last.Result == nil {
			if last.Text != prompt || len(edits) == 0 {
				return reins.Reply{}, fmt.Errorf("unexpected task or empty repair")
			}
		} else {
			r := last.Result
			if r.ErrorKind != "" {
				return reins.Reply{}, fmt.Errorf("%s failed: %s", r.CallID, r.Content)
			}
			switch {
			case strings.HasPrefix(r.CallID, "read-"):
				edit := edits[i]
				if r.Content != edit.before {
					return reins.Reply{}, fmt.Errorf("unexpected initial source for %s", edit.path)
				}
				args, err := json.Marshal(map[string]string{"path": edit.path, "old_text": r.Content, "new_text": edit.after})
				return toolCall(fmt.Sprintf("edit-%d", i), "edit_file", string(args)), err
			case strings.HasPrefix(r.CallID, "edit-"):
				i++
			case r.CallID == "tests":
				return reins.Reply{FinishReason: reins.FinishStop, Text: r.Content}, nil
			}
		}
		if i == len(edits) {
			return toolCall("tests", "run_tests", "{}"), nil
		}
		args, err := json.Marshal(map[string]string{"path": edits[i].path})
		return toolCall(fmt.Sprintf("read-%d", i), "read_file", string(args)), err
	}}
}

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
		edits := make(map[string][]scriptedEdit)
		prompts := make(map[string]string)
		for _, spec := range tasks {
			w, err := spec.workspace(ctx, "../..")
			if err != nil {
				t.Fatal(err)
			}
			dir := variantDir(t, filepath.Join("testdata", spec.ID), spec, w, variant)
			prompts[spec.ID] = spec.Prompt
			for _, name := range spec.ReferenceFiles {
				path := spec.Package + "/" + name
				if after := string(read(t, filepath.Join(dir, path))); after != w.files[path] {
					edits[spec.ID] = append(edits[spec.ID], scriptedEdit{path, w.files[path], after})
				}
			}
		}
		runner := codingRunner{repo: "../..", newModel: func(id string) reins.Model {
			return repairModel(prompts[id], edits[id])
		}}
		result, err := runner.run(ctx, batch.Options{ID: "history-" + variant, Variant: variant, Parallelism: 2})
		if err != nil || len(result.Samples) != len(tasks) {
			t.Fatalf("%s: %d samples, err=%v", variant, len(result.Samples), err)
		}
		for i, s := range result.Samples {
			spec := tasks[i]
			if s.CaseID != spec.ID || s.Status != batch.Completed || s.Outcome != want || s.StopReason != trace.Completed ||
				s.Input == nil || s.Report == nil || len(s.Report.Errors) != 0 || len(s.Input.Evidence) != 2 ||
				s.Report.Summary.ToolsStarted != 2*len(edits[spec.ID])+1 {
				t.Fatalf("%s/%s: status=%s outcome=%s stop=%s errors=%v report=%+v", variant, s.CaseID, s.Status, s.Outcome, s.StopReason, s.Errors, s.Report)
			}
			if want == eval.CaseFailed {
				raw, ok := s.Input.EvidenceText("acceptance_tests", "")
				if !ok || !strings.Contains(raw, spec.Failure) {
					t.Fatalf("%s did not trigger the intended assertion", s.CaseID)
				}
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
