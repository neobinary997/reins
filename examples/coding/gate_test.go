package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

const gateBody = "private-archive-content"

func gateArchive(t *testing.T, dir, id string, state eval.CheckState) string {
	t.Helper()
	index, err := (scenario{name: id}).startExperiment(dir)
	if err != nil {
		t.Fatal(err)
	}
	index.Runs = []runReference{{CaseID: "csv", RunID: id}}
	path := index.path(dir)
	if err := writeJSON(path, index); err != nil {
		t.Fatal(err)
	}
	a := archive{Input: eval.Input{
		Case:  eval.Case{ID: "csv", Metadata: map[string]string{"body": gateBody}},
		Trace: trace.Run{Version: 1, Record: trace.Record{ID: id}},
	}}
	if state != eval.MissingReport {
		report := eval.Report{CaseID: "csv", RunID: id}
		add := func(name string, status eval.Status) {
			report.Results = append(report.Results, eval.Result{
				Name: name, Verdict: eval.Verdict{Status: status, Reason: gateBody},
			})
		}
		add("TestCSV", eval.Pass)
		add("diagnostic", eval.Fail)
		switch state {
		case eval.CheckErrored:
			report.Errors = []eval.CheckError{{Name: "TestCompatibility", Err: errors.New(gateBody)}}
		case eval.MissingCheck:
		default:
			add("TestCompatibility", eval.Status(state))
		}
		a.Report = report
	}
	if err := writeJSON(filepath.Join(dir, id+".json"), a); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCompareArchivesGate(t *testing.T) {
	for _, tc := range []struct {
		name            string
		base, candidate eval.CheckState
		reject          bool
	}{
		{"both pass with failing diagnostic", eval.CheckPassed, eval.CheckPassed, false},
		{"improved", eval.CheckFailed, eval.CheckPassed, false},
		{"regressed", eval.CheckPassed, eval.CheckFailed, true},
		{"both fail", eval.CheckFailed, eval.CheckFailed, true},
		{"missing candidate report", eval.CheckPassed, eval.MissingReport, true},
		{"missing baseline report", eval.MissingReport, eval.CheckPassed, true},
		{"missing required check", eval.CheckPassed, eval.MissingCheck, true},
		{"insufficient candidate evidence", eval.CheckPassed, eval.CheckInsufficientEvidence, true},
		{"insufficient baseline evidence", eval.CheckInsufficientEvidence, eval.CheckPassed, true},
		{"required check error", eval.CheckPassed, eval.CheckErrored, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			base := gateArchive(t, dir, "base", tc.base)
			candidate := gateArchive(t, dir, "candidate", tc.candidate)
			var report, gated bytes.Buffer
			if err := compareArchives(&report, base, candidate, false); err != nil {
				t.Fatal(err)
			}
			err := compareArchives(&gated, base, candidate, true)
			if tc.reject && !errors.Is(err, errGateRejected) || !tc.reject && err != nil {
				t.Fatalf("gate error = %v, want rejection = %t", err, tc.reject)
			}
			if !json.Valid(report.Bytes()) || !bytes.Equal(report.Bytes(), gated.Bytes()) {
				t.Fatal("gate must preserve the JSON comparison")
			}
			if strings.Contains(report.String(), gateBody) || err != nil && strings.Contains(err.Error(), gateBody) {
				t.Fatal("comparison exposed archive content")
			}
		})
	}
}

func TestCompareArchivesGateInvalid(t *testing.T) {
	base := gateArchive(t, t.TempDir(), "base", eval.CheckPassed)
	check := func(t *testing.T, candidate string) {
		t.Helper()
		var out bytes.Buffer
		err := compareArchives(&out, base, candidate, true)
		if err == nil || errors.Is(err, errGateRejected) || out.Len() != 0 {
			t.Fatalf("invalid archive: error = %v, output length = %d", err, out.Len())
		}
	}
	t.Run("incompatible suite", func(t *testing.T) {
		dir := t.TempDir()
		index, err := (scenario{name: "candidate", isolated: true}).startExperiment(dir)
		if err != nil {
			t.Fatal(err)
		}
		check(t, index.path(dir))
	})
	t.Run("corrupt run", func(t *testing.T) {
		dir := t.TempDir()
		candidate := gateArchive(t, dir, "candidate", eval.CheckFailed)
		if err := os.WriteFile(filepath.Join(dir, "candidate.json"), []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		check(t, candidate)
	})
}
