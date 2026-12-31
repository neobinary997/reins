package coding

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/trace"
)

// Start with real, independently identified reports and vary one piece of
// archived evidence at a time. The second round lacks repetition diagnostics.
func TestPairedEfficiency(t *testing.T) {
	repo := cliFixture(t)
	ctx := context.Background()
	config := filepath.Join(repo, "two.json")
	if err := writeNewFile(config, `{"scripted":"reference","maxSteps":8,"timeout":"1m","parallelism":1,"repeats":2}`); err != nil {
		t.Fatal(err)
	}
	var archives [2]experimentArchive
	for i := range archives {
		path := filepath.Join(repo, []string{"left.json", "right.json"}[i])
		if err := RunCLI(ctx, repo, []string{"run", "-config", config, "-out", path}, io.Discard); err != nil {
			t.Fatal(err)
		}
		a := &archives[i]
		if _, err := a.load(path); err != nil {
			t.Fatal(err)
		}
		for j, s := range a.Batch.Samples {
			s.Report.Summary.Usage = trace.Usage{InputComplete: true, InputTokens: int64(100 - 20*i), OutputComplete: j == 1}
			d := a.Diagnostics[s.RunID]
			if j == 0 {
				d.RepeatedTests = 1 - i
				s.Report.Summary.ToolsStarted++
				s.Report.Summary.ToolCalls++
				a.Diagnostics[s.RunID] = d
			} else if i == 1 {
				delete(a.Diagnostics, s.RunID)
			}
		}
	}
	t.Setenv("PATH", t.TempDir())
	compare := func(want ...string) {
		t.Helper()
		args := []string{"compare"}
		for i, a := range archives {
			path := filepath.Join(repo, []string{"x.json", "y.json"}[i])
			if err := writeArchiveFixture(path, a); err != nil {
				t.Fatal(err)
			}
			args = append(args, path)
		}
		var out bytes.Buffer
		err := RunCLI(ctx, "", args, &out)
		if len(want) == 0 {
			if err == nil {
				t.Fatalf("accepted incompatible settings: %s", out.String())
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, fragment := range want {
			if !strings.Contains(out.String(), fragment) {
				t.Errorf("missing %q in %s", fragment, out.String())
			}
		}
	}
	compare("metric=input_tokens pairs=2 total=200->160 delta=-40 reduction=20.00%", "metric=output_tokens pairs=1 total=0->0 delta=0 reduction=unknown", "metric=repeat_calls pairs=1 total=1->0 delta=-1 reduction=100.00%", "repeat_calls=unknown", "runs="+archives[0].Batch.Samples[1].RunID+"->"+archives[1].Batch.Samples[1].RunID)
	a := &archives[1]
	a.Diagnostics = nil
	compare("metric=repeat_calls pairs=0 total=unknown delta=unknown reduction=unknown", "both_passed=2")
	a.Batch.Samples[1] = batch.ArchivedSample{Round: 2, CaseID: "probe", Status: batch.NotStarted}
	compare("status=completed->not_started", "metric=input_tokens pairs=1 total=100->80", "inconclusive=1")
	a.Config.Parallelism = 2
	compare()
	a.Config.Parallelism = 1
	a.Config.MaxSteps++
	a.Batch.SuiteRevision = strings.Replace(a.Batch.SuiteRevision, "steps=8", "steps=9", 1)
	compare()
}

func writeArchiveFixture(path string, a experimentArchive) error {
	body, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return os.WriteFile(path, body, 0600)
}
