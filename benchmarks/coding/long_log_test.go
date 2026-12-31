package coding

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestLongLog(t *testing.T) {
	ctx := context.Background()
	repo := cliFixture(t)
	dir := filepath.Join(repo, "benchmarks/coding/testdata")
	if err := os.Rename(filepath.Join(dir, "probe"), filepath.Join(dir, longLogSource)); err != nil {
		t.Fatal(err)
	}
	tasks, err := suiteTasks(dir, longLogSuite)
	if err != nil || len(tasks) != 1 || tasks[0].ID != longLogCase {
		t.Fatalf("tasks=%v err=%v", tasks, err)
	}
	spec := tasks[0]
	w, err := spec.workspace(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	log := w.files["incident.log"]
	lines := strings.Split(strings.TrimSuffix(log, "\n"), "\n")
	if len(log) < 20<<10 || len(log) > maxToolOutput || len(lines) != 401 || lines[200] != logFailure ||
		strings.Count(log, "ERROR") != 1 || w.editable("incident.log") || strings.Contains(spec.Prompt, logFailure) {
		t.Fatalf("unexpected incident fixture: %d bytes, %d lines", len(log), len(lines))
	}

	path := filepath.Join(repo, "run.json")
	if err := RunCLI(ctx, repo, []string{"run", "-config", "configs/long-log-reference.json", "-out", path}, io.Discard); err != nil {
		t.Fatal(err)
	}
	var a experimentArchive
	result, err := a.load(path)
	if err != nil || len(result.Samples) != 1 || result.SuiteRevision != "reins-long-log-v1/steps=20/timeout=5m0s" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	s := result.Samples[0]
	d := a.Diagnostics[s.RunID]
	if s.CaseID != longLogCase || s.Outcome != eval.CasePassed || s.Report.Summary.ModelCalls != 5 || d.Reads == nil || d.Reads.Calls != 2 || d.ReadBytes != int64(len(log)+len("eval/check.go")) {
		t.Fatalf("sample=%+v diagnostics=%+v", s, d)
	}
	raw := string(read(t, path))
	if strings.Contains(raw, logFailure) || strings.Contains(raw, "TestHidden") {
		t.Fatal("private content in default archive")
	}
	for _, change := range [][2]string{
		{longLogCase, longLogSource},
		{`"suite": "long-log-v1"`, `"suite": ""`},
		{`"suite": "long-log-v1"`, `"suite": "other"`},
		{`"suite": "long-log-v1",`, ""},
		{"reins-long-log-v1", "reins-history-v1"},
	} {
		if err := os.WriteFile(path, []byte(strings.ReplaceAll(raw, change[0], change[1])), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadExperiment(path); err == nil {
			t.Errorf("accepted mutation %v", change)
		}
	}

	// Retain the tool pair but lose the middle after reading the source.
	r := codingRunner{repo: repo, suite: longLogSuite, scripted: "reference", prepareMessages: func(_ context.Context, req reins.Request) ([]reins.Message, error) {
		if len(req.Messages) == 5 {
			req.Messages[2].Result.Content = log[:1024] + "[omitted]" + log[len(log)-1024:]
		}
		return req.Messages, nil
	}}
	lost, err := r.run(ctx, batch.Options{ID: "lost", Variant: "truncated"})
	if err != nil || len(lost.Samples) != 1 {
		t.Fatalf("result=%+v err=%v", lost, err)
	}
	bad := lost.Samples[0]
	if bad.StopReason != trace.ModelError || bad.Outcome != eval.CaseUnknown || len(bad.Errors) != 1 ||
		!strings.Contains(bad.Errors[0].Err.Error(), "incident diagnostic lost before edit") || bad.Report.Summary.ToolsStarted != 2 {
		t.Fatalf("lost diagnostic: %+v", bad)
	}
}

// Only execute repository-controlled scripted repairs on the host. Live
// model edits always go through the production Docker sandbox.
func TestHistoricalLongLog(t *testing.T) {
	if os.Getenv("REINS_TEST_HISTORY") != "1" {
		t.Skip("requires the pinned Git history")
	}
	useHostLongLogTests(t)
	checkLongLogRepairs(t)
}

func useHostLongLogTests(t *testing.T) {
	t.Helper()
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "")
	fakeDocker(t, `
while [ "$1" != --mount ]; do shift; done
src=${2#type=bind,source=}
cd "${src%,target=/src,readonly}"
if [ -f eval/snapshot_test.go ]; then
    exec go test -json -count=1 -timeout=2m -run '^TestBenchmarkSnapshot$' ./eval
fi
exec go test -json -count=1 -timeout=2m ./eval`)
}

func TestDockerLongLog(t *testing.T) {
	if os.Getenv("REINS_TEST_DOCKER") != "1" {
		t.Skip("requires Docker and the pinned Git history")
	}
	checkLongLogRepairs(t)
}

func checkLongLogRepairs(t *testing.T) {
	t.Helper()
	run := func(variant string, want eval.Status) batch.Result {
		t.Helper()
		var cfg experimentConfig
		if err := readJSON("configs/long-log-"+variant+".json", &cfg); err != nil {
			t.Fatal(err)
		}
		opts, err := cfg.options()
		if err != nil {
			t.Fatal(err)
		}
		opts.ID = variant
		r := codingRunner{repo: "../..", suite: cfg.Suite, scripted: cfg.Scripted, maxSteps: cfg.MaxSteps}
		result, err := r.run(context.Background(), opts)
		if err != nil || len(result.Samples) != 1 {
			t.Fatalf("%s err=%v samples=%d", variant, err, len(result.Samples))
		}
		s := result.Samples[0]
		if s.Status != batch.Completed || s.CaseID != longLogCase || s.StopReason != trace.Completed || s.Report == nil ||
			len(s.Report.Errors) != 0 || len(s.Report.Results) != 3 || s.Report.Results[0].Status != eval.Pass ||
			s.Report.Results[1].Status != eval.Pass || s.Report.Results[2].Status != want || s.Report.Summary.ToolsStarted != 4 {
			t.Fatalf("%s sample=%+v errors=%v report=%+v", variant, s, s.Errors, s.Report)
		}
		if want == eval.Fail {
			raw, ok := s.Input.EvidenceText("acceptance_tests", "")
			if !ok || !strings.Contains(raw, "TestBenchmarkSnapshot") || !strings.Contains(raw, "snapshot mismatch") {
				t.Fatal("wrong independent failure")
			}
		}
		if want == eval.Pass {
			checkLongLogEvidence(t, *s.Input)
		}
		t.Logf("%s: %s %+v", variant, s.StopReason, s.Report.Results)
		return result
	}
	diff, err := batch.Compare(run("reference", eval.Pass), run("regression", eval.Fail))
	if err != nil || diff.Totals.Regressed != 1 {
		t.Fatalf("comparison=%+v err=%v", diff.Totals, err)
	}
}

func checkLongLogEvidence(t *testing.T, in eval.Input) {
	t.Helper()
	tasks, err := suiteTasks("testdata", longLogSuite)
	if err != nil {
		t.Fatal(err)
	}
	checks := codingChecks(tasks[0])
	if len(in.Evidence) != 2 || in.Evidence[1].Name != "acceptance_tests" {
		t.Fatal("missing independent report")
	}
	original := in.Evidence[1]
	in.Evidence = in.Evidence[:1:1]
	ctx := context.Background()
	report, err := eval.Evaluate(ctx, in, checks...)
	if err != nil || len(report.Errors) != 0 || len(report.Results) != 3 || report.Results[2].Status != eval.InsufficientEvidence {
		t.Fatalf("missing report: %+v, %v", report, err)
	}
	in.Evidence = append(in.Evidence, original)
	in.Evidence[1].Content.Text = "{"
	report, err = eval.Evaluate(ctx, in, checks...)
	if err != nil || len(report.Errors) != 1 || report.Errors[0].Name != "acceptance_tests" || len(report.Results) != 2 {
		t.Fatalf("damaged report: %+v, %v", report, err)
	}
	in.Evidence[1] = original
	in.Evidence[1].RunID = "unrelated"
	if _, err := eval.Evaluate(ctx, in, checks...); !errors.Is(err, eval.ErrInvalidInput) {
		t.Fatalf("misbound report: %v", err)
	}
}
