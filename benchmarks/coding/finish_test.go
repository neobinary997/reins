package coding

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

const finishAdvice = "Summarize the changes and test results now"

func editProbe(id, before, after string) reins.Reply {
	return toolCall(id, "edit_file", fmt.Sprintf(`{"path":"eval/check.go","old_text":%q,"new_text":%q}`, before, after))
}

func together(first, second reins.Reply) reins.Reply {
	first.Calls = append(first.Calls, second.Calls...)
	return first
}

// The same model keeps testing until the system suggests answering. Its
// decision depends on the actual tool feedback and prompt, not the variant.
func TestFinishDecisions(t *testing.T) {
	r := batchFixture(t, "fixed", "regression")
	r.system, r.maxSteps = codingPrompt, 3
	r.newModel = func(id string) reins.Model {
		return reins.Model{Name: "probe", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			last := req.Messages[len(req.Messages)-1]
			if last.Role == reins.RoleUser && last.Text == id {
				return together(editProbe("edit", "eval/check.go", id), toolCall("public", "run_tests", "{}")), nil
			}
			if last.Result == nil || last.Result.Content != "Tests passed." || last.Result.ErrorKind != "" {
				return reins.Reply{}, fmt.Errorf("missing public pass for %q", id)
			}
			if strings.Contains(req.System, finishAdvice) {
				return reins.Reply{FinishReason: reins.FinishStop, Text: "Edited the file. Public tests passed."}, nil
			}
			return toolCall(fmt.Sprintf("retry-%d", len(req.Messages)), "run_tests", "{}"), nil
		}}
	}
	for _, version := range []string{basePromptVersion, finishPromptVersion} {
		r.finishHints = version == finishPromptVersion
		r.diagnostics = make(map[string]sampleDiagnostics)
		result, err := r.run(context.Background(), batch.Options{ID: version, Variant: version, Parallelism: 2})
		if err != nil || len(result.Samples) != 2 {
			t.Fatalf("%s: %v", version, err)
		}
		for _, s := range result.Samples {
			if s.Status != batch.Completed || s.Report == nil || len(s.Report.Results) != 3 || len(s.Input.Evidence) != 2 ||
				s.Report.Results[1].Status != eval.Pass {
				t.Fatalf("missing final checks: %+v", s)
			}
			d := r.diagnostics[s.RunID]
			if s.CaseID == "regression" {
				if s.Report.Results[2].Status != eval.Fail || s.Outcome != eval.CaseFailed {
					t.Fatalf("independent failure lost: %+v", s)
				}
			} else if s.Report.Results[2].Status != eval.Pass || r.finishHints != (s.Outcome == eval.CasePassed) {
				t.Fatalf("unexpected reference outcome: %+v", s)
			}
			if r.finishHints {
				if s.StopReason != trace.Completed || s.Report.Summary.Steps != 2 || d.RepeatedTests != 0 || s.Report.Results[0].Status != eval.Pass {
					t.Fatalf("did not finish on public pass: %+v %+v", s, d)
				}
			} else if s.StopReason != trace.StepLimit || s.Report.Summary.Steps != 3 || d.RepeatedTests != 2 || s.Report.Results[0].Status != eval.Fail {
				t.Fatalf("unexpected control: %+v %+v", s, d)
			}
		}
	}
}

func TestFinishToolOrder(t *testing.T) {
	r := batchFixture(t, "probe")
	r.finishHints, r.system = true, codingPrompt
	r.diagnostics = make(map[string]sampleDiagnostics)
	full := func(id string) reins.Reply { return toolCall(id, "run_tests", "{}") }
	focused := func(id string) reins.Reply { return toolCall(id, "run_tests", `{"test":"TestPublic"}`) }
	const passed = "passed the full package"
	const untested = "have not been tested"
	const retest = "did not pass"
	steps := []struct {
		status string
		reply  reins.Reply
	}{
		{"No files have changed", full("original")},
		{"No files have changed", together(full("before-edit"), editProbe("edit", "eval/check.go", "fixed"))},
		{untested, focused("focused")},
		{"A selected test passed", full("all")},
		{passed, toolCall("failure", "run_tests", `{"test":"TestFailure"}`)},
		{retest, focused("retry")},
		{retest, full("verify")},
		{passed, together(full("again"), editProbe("change", "fixed", "new"))},
		{untested, together(editProbe("final-edit", "new", "fixed"), full("verified"))},
		{passed, editProbe("noop", "fixed", "fixed")},
		{passed, toolCall("ignore-advice", "list_files", "{}")},
	}
	r.maxSteps = len(steps)
	calls := 0
	r.newModel = func(string) reins.Model {
		return reins.Model{Name: "probe", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			step := steps[calls]
			left := len(steps) - calls
			calls++
			if !strings.HasPrefix(req.System, codingPrompt+"\n\n") || !strings.Contains(req.System, step.status) ||
				strings.Contains(req.System, passed) != (step.status == passed) ||
				strings.Contains(req.System, finishAdvice) != (step.status == passed && left > 1) ||
				strings.Contains(req.System, "TestFailure") || strings.Contains(req.System, "TestHidden") {
				t.Fatalf("step %d: %q", calls, req.System)
			}
			if left == 1 {
				if !strings.Contains(req.System, "last decision") || !strings.Contains(req.System, "no further turn") || !strings.Contains(req.System, "unverified") {
					t.Fatalf("missing last decision guidance: %q", req.System)
				}
			} else if !strings.Contains(req.System, fmt.Sprintf("%d decisions left, including this one", left)) ||
				strings.Count(req.System, "decisions left") != 1 {
				t.Fatalf("wrong remaining decisions: %q", req.System)
			}
			return step.reply, nil
		}}
	}
	result, err := r.run(context.Background(), batch.Options{ID: "order", Variant: finishPromptVersion})
	if err != nil || calls != len(steps) {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	s := result.Samples[0]
	d := r.diagnostics[s.RunID]
	if s.StopReason != trace.StepLimit || s.Outcome != eval.CaseFailed || len(s.Input.Evidence) != 2 ||
		s.Report.Results[1].Status != eval.Pass || s.Report.Results[2].Status != eval.Pass ||
		d.FirstPublicPassStep != 4 || d.WorkspaceVersion != 3 || d.RepeatedTests != 4 {
		t.Fatalf("lost step limit, evidence or history: %+v %+v", s, d)
	}
}

func TestFinishRequestCopy(t *testing.T) {
	p := sampleProgress{step: 1}
	request := func() reins.Request {
		return reins.Request{
			System: "base", Messages: []reins.Message{{Role: reins.RoleUser, Text: "probe"}},
			Tools: []reins.ToolDefinition{{Name: "run_tests"}},
		}
	}
	req := request()
	var got reins.Request
	m := p.withFinishHints(reins.Model{Generate: func(_ context.Context, r reins.Request) (reins.Reply, error) {
		got = r
		return reins.Reply{FinishReason: reins.FinishStop, Text: "unfinished"}, nil
	}}, 1)
	reply, err := m.Generate(context.Background(), req)
	if err != nil || reply.Text != "unfinished" || req.System != "base" || !strings.HasPrefix(got.System, "base\n\n") ||
		!strings.Contains(got.System, "last decision") || !strings.Contains(got.System, "No files have changed") ||
		strings.Contains(got.System, "run_tests") || strings.Contains(got.System, finishAdvice) {
		t.Fatalf("unexpected request or reply: %+v %+v %v", got, reply, err)
	}
	got.System = req.System
	if !reflect.DeepEqual(request(), got) {
		t.Fatal("changed request beyond system text")
	}
}
