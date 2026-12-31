package coding

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins/batch"
)

func TestDiagnosticFields(t *testing.T) {
	raw := string(read(t, "baselines/qwen4-35b-a3b-eval-snapshot/search.json"))
	path := filepath.Join(t.TempDir(), "archive.json")
	for _, field := range []string{
		`"round": 1`, `"caseID": "eval-snapshot-isolation"`, `"workspaceVersion": 0`,
		`"repeatedTests": 1`, `"readBytes": 40777`, `"repeatedReadBytes": 11295`,
	} {
		if !strings.Contains(raw, field+",") {
			t.Fatalf("missing field %s", field)
		}
		key, _, _ := strings.Cut(field, ":")
		for _, replacement := range []string{"", key + ":null,", field + "," + field + ","} {
			changed := strings.Replace(raw, field+",", replacement, 1)
			if err := os.WriteFile(path, []byte(changed), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadExperiment(path); err == nil {
				t.Errorf("accepted replacement of %s with %q", field, replacement)
			}
		}
	}
}

func TestOptionalDiagnostics(t *testing.T) {
	repo := cliFixture(t)
	var runs [2]batch.Result
	for i, repair := range []string{"fixed", "broken"} {
		t.Setenv("REPAIR", repair)
		path := filepath.Join(repo, repair+".json")
		if err := RunCLI(context.Background(), repo, []string{"run", "-config", "configs/reference.json", "-out", path}, io.Discard); err != nil {
			t.Fatal(err)
		}
		var a experimentArchive
		result, err := a.load(path)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			a.Diagnostics = nil
			path = filepath.Join(repo, "without-diagnostics.json")
			if err := a.save(path, result, false); err != nil {
				t.Fatal(err)
			}
			result, err = a.load(path)
			if err != nil || a.Diagnostics != nil {
				t.Fatalf("missing diagnostics: %v, %v", a.Diagnostics, err)
			}
		}
		runs[i] = result
	}
	diff, err := batch.Compare(runs[0], runs[1])
	if err != nil || diff.Rates.Pairs != 1 || diff.Totals.Regressed != 1 {
		t.Fatalf("comparison=%+v err=%v", diff.Totals, err)
	}
}
