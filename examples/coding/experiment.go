package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/neobinary997/reins/eval"
)

// Indexes live in out/experiments. Each run keeps its original out/<RunID>.json.
type experimentIndex struct {
	ID            string
	Variant       string
	SuiteRevision string
	Cases         []eval.CaseSpec
	Runs          []runReference
}

type runReference struct {
	CaseID string
	RunID  string
}

func (index experimentIndex) path(out string) string {
	return filepath.Join(out, "experiments", index.ID+".json")
}

func (c scenario) startExperiment(out string) (experimentIndex, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return experimentIndex{}, err
	}
	index := experimentIndex{
		ID:            c.name + "-" + hex.EncodeToString(id[:]),
		Variant:       c.name,
		SuiteRevision: "csv-v1",
		Cases:         []eval.CaseSpec{{ID: "csv", Required: []string{"TestCSV", "TestCompatibility"}}},
		Runs:          []runReference{},
	}
	if c.isolated {
		index.Variant = c.model.Name
		index.SuiteRevision = "csv-docker-v1"
	}
	if err := os.MkdirAll(filepath.Dir(index.path(out)), 0700); err != nil {
		return experimentIndex{}, err
	}
	return index, writeJSON(index.path(out), index)
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// Keep the reference even if execution stopped before evaluation.
type loadedExperiment struct {
	eval.Experiment
	runID string
}

func loadExperiment(path string) (loadedExperiment, error) {
	var index experimentIndex
	data, err := os.ReadFile(path)
	if err != nil {
		return loadedExperiment{}, err
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return loadedExperiment{}, fmt.Errorf("experiment index: %w", err)
	}
	e := loadedExperiment{Experiment: eval.Experiment{
		ID: index.ID, Variant: index.Variant, SuiteRevision: index.SuiteRevision, Cases: index.Cases,
	}}
	// This example schedules exactly one CSV repair. An interrupted batch
	// may have the plan only, or a trace without a completed evaluation.
	if len(index.Cases) != 1 || index.Cases[0].ID != "csv" || index.Runs == nil || len(index.Runs) > 1 {
		return loadedExperiment{}, errors.New("expected a single CSV case with at most one run")
	}
	if len(index.Runs) == 0 {
		return e, nil
	}
	ref := index.Runs[0]
	if ref.CaseID != index.Cases[0].ID || strings.TrimSpace(ref.RunID) == "" ||
		!filepath.IsLocal(ref.RunID) || filepath.Base(ref.RunID) != ref.RunID {
		return loadedExperiment{}, errors.New("invalid CSV run reference")
	}
	runPath := filepath.Join(filepath.Dir(path), "..", ref.RunID+".json")
	data, err = os.ReadFile(runPath)
	if err != nil {
		return loadedExperiment{}, err
	}
	// Avoid decoding source, model content or external evidence just to compare reports.
	var a struct {
		Input  struct{ Case, Trace struct{ ID string } }
		Report json.RawMessage
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return loadedExperiment{}, fmt.Errorf("run archive: %w", err)
	}
	if a.Input.Trace.ID != ref.RunID || a.Input.Case.ID != ref.CaseID {
		return loadedExperiment{}, errors.New("archive input does not match experiment index")
	}
	e.runID = ref.RunID
	report, err := decodeReport(a.Report)
	if err != nil {
		return loadedExperiment{}, fmt.Errorf("archive report: %w", err)
	}
	if !reflect.DeepEqual(report, eval.Report{}) {
		if report.CaseID != ref.CaseID || report.RunID != ref.RunID {
			return loadedExperiment{}, errors.New("archive report does not match experiment index")
		}
		e.Reports = []eval.Report{report}
	}
	return e, nil
}

func decodeReport(data []byte) (eval.Report, error) {
	var report eval.Report
	if err := json.Unmarshal(data, &report); err != nil {
		return eval.Report{}, err
	}
	// A missing or null number decodes into int64 as zero. Check field
	// presence on the wire before accepting a complete zero count.
	u := report.Summary.Usage
	if u.InputComplete && u.InputTokens == 0 || u.OutputComplete && u.OutputTokens == 0 {
		var fields struct {
			Summary struct {
				Usage struct{ InputTokens, OutputTokens *int64 }
			}
		}
		if err := json.Unmarshal(data, &fields); err != nil {
			return eval.Report{}, err
		}
		counts := fields.Summary.Usage
		if u.InputComplete && counts.InputTokens == nil || u.OutputComplete && counts.OutputTokens == nil {
			return eval.Report{}, errors.New("complete usage lacks an archived token count")
		}
	}
	return report, nil
}

var errGateRejected = errors.New("offline gate rejected candidate")

func compareArchives(w io.Writer, basePath, candidatePath string, gate bool) error {
	base, err := loadExperiment(basePath)
	if err != nil {
		return fmt.Errorf("baseline: %w", err)
	}
	candidate, err := loadExperiment(candidatePath)
	if err != nil {
		return fmt.Errorf("candidate: %w", err)
	}
	if base.runID != "" && base.runID == candidate.runID {
		return fmt.Errorf("%w: experiments reuse the same run", eval.ErrInvalidInput)
	}
	diff, err := eval.Compare(base.Experiment, candidate.Experiment)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(diff); err != nil {
		return err
	}
	// Keep the same machine-readable report even when CI must stop.
	if gate {
		for _, c := range diff.Cases {
			if c.Change != eval.BothPassed && c.Change != eval.Improved {
				return fmt.Errorf("%w: %s %s (baseline=%s candidate=%s)", errGateRejected, c.CaseID, c.Change, c.Baseline.Outcome, c.Candidate.Outcome)
			}
		}
	}
	return nil
}
