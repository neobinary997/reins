package coding

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
)

func TestCodingArchiveValidation(t *testing.T) {
	repo := cliFixture(t)
	path := filepath.Join(repo, "batch.json")
	ctx := context.Background()
	if err := RunCLI(ctx, repo, []string{"run", "-config", "configs/reference.json", "-out", path}, io.Discard); err != nil {
		t.Fatal(err)
	}
	var archive experimentArchive
	if err := readJSON(path, &archive); err != nil {
		t.Fatal(err)
	}
	sample := archive.Batch.Samples[0]
	sample.Report.Summary.Usage.InputComplete = true
	data, err := json.Marshal(archive)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		from, to string
		valid    bool
	}{
		{`"InputTokens":0`, `"InputTokens":0`, true},
		{`"InputTokens":0,`, "", false},
		{`"InputTokens":0`, `"InputTokens":null`, false},
		{`"version":1`, `"version":2`, false},
		{`"maxSteps":20`, `"maxSteps":21`, false},
		{`"scripted":"reference"`, `"scripted":"regression"`, false},
		{`"public_tests","acceptance_tests"`, `"public_tests"`, false},
		{`"Report":{"RunID":"`, `"Report":{"RunID":"foreign-`, false},
		{`"batch":`, `"inputs":{},"batch":`, false},
		{`"round":1`, `"round":2`, false},
		{`"caseID":"probe"`, `"caseID":"other"`, false},
		{`"diagnostics":{"`, `"diagnostics":{"foreign-`, false},
		{`"stepsAfterPublicPass":1`, `"stepsAfterPublicPass":0`, false},
		{`"repeatedReadBytes":0`, `"repeatedReadBytes":14`, false},
		{`,"reads":{"calls":1,"rereads":0,"exactRereads":0}`, "", true},
		{`"calls":1,`, "", false},
		{`"calls":1`, `"calls":null`, false},
		{`"calls":1`, `"calls":0`, false},
		{`"calls":1`, `"calls":4`, false},
		{`"exactRereads":0`, `"exactRereads":1`, false},
		{`"rereads":0`, `"rereads":-1`, false},
		{`"repeatedReadBytes":0`, `"repeatedReadBytes":1`, false},
	} {
		if !strings.Contains(string(data), tc.from) {
			t.Fatalf("missing test field %s", tc.from)
		}
		raw := strings.Replace(string(data), tc.from, tc.to, 1)
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := loadExperiment(path)
		if (err == nil) != tc.valid {
			t.Errorf("replace %q with %q: %v", tc.from, tc.to, err)
		}
	}

	// Missing reports still participate in Run ID uniqueness checks.
	archive.Config.Repeats = 2
	archive.Batch.Repeats = 2
	archive.Batch.Samples = append(archive.Batch.Samples, batch.ArchivedSample{
		Round: 2, CaseID: sample.CaseID, Status: batch.TimedOut, Stages: []batch.Stage{batch.StageRun}, RunID: "interrupted",
	})
	for _, id := range []string{"interrupted", sample.RunID} {
		archive.Batch.Samples[1].RunID = id
		raw, err := json.Marshal(archive)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		_, err = loadExperiment(path)
		if id == sample.RunID && !errors.Is(err, eval.ErrInvalidInput) || id != sample.RunID && err != nil {
			t.Fatalf("unreported run %q: %v", id, err)
		}
	}
}
