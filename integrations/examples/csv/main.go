// Command csv exports the scripted CSV archives without executing agent code.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/integrations/langfuse"
	"github.com/neobinary997/reins/integrations/otel"
	"github.com/neobinary997/reins/trace"
)

var runID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// read resolves the single scripted sample in an example index. Ignore Source,
// Evidence and the task description, even if captured in the archive.
func read(index string) (batch.Result, error) {
	var plan struct {
		ID, Variant, SuiteRevision string
		Cases                      []eval.CaseSpec
		Runs                       []struct{ RunID, CaseID string }
	}
	data, err := os.ReadFile(index)
	if err != nil || json.Unmarshal(data, &plan) != nil || len(plan.Runs) != 1 || len(plan.Cases) != 1 || plan.SuiteRevision != "csv-v1" || plan.Cases[0].ID != "csv" || plan.Runs[0].CaseID != "csv" || !runID.MatchString(plan.Runs[0].RunID) || !slices.Equal(plan.Cases[0].Required, []string{"TestCSV", "TestCompatibility"}) {
		return batch.Result{}, otel.ErrInput
	}
	id := plan.Runs[0].RunID
	var saved struct {
		Input struct {
			Case  struct{ ID string }
			Trace trace.Run
		}
		Report *eval.Report
	}
	data, err = os.ReadFile(filepath.Join(filepath.Dir(index), "..", id+".json"))
	if err != nil || json.Unmarshal(data, &saved) != nil || saved.Report == nil || saved.Input.Case.ID != "csv" || saved.Input.Trace.ID != id {
		return batch.Result{}, otel.ErrInput
	}
	a := batch.Archive{ID: plan.ID, Variant: plan.Variant, SuiteRevision: plan.SuiteRevision, Repeats: 1, Cases: plan.Cases, Samples: []batch.ArchivedSample{
		{Round: 1, CaseID: "csv", Status: batch.Completed, RunID: id, StopReason: saved.Input.Trace.StopReason, Report: saved.Report},
	}}
	result, err := a.Restore()
	if err != nil {
		return batch.Result{}, otel.ErrInput
	}
	result.Samples[0].Input = &eval.Input{Case: eval.Case{ID: "csv"}, Trace: saved.Input.Trace}
	return result, nil
}

func main() {
	mode := flag.String("mode", "offline", "offline, collector, experiment, or scores")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := export(ctx, *mode, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func export(ctx context.Context, mode string, files []string) error {
	if len(files) == 0 {
		return errors.New("supply at least one CSV experiment index")
	}
	var batches []batch.Result
	ids := map[string]bool{}
	for _, file := range files {
		result, err := read(file)
		if err != nil {
			return err
		}
		id := result.Samples[0].RunID
		if ids[id] || ids[result.ID] {
			return otel.ErrInput
		}
		ids[id] = true
		ids[result.ID] = true
		batches = append(batches, result)
	}
	aliases := map[string]string{}
	for _, s := range []string{"compatible", "regression", "scripted", "fixture", "search", "read_file", "write_file", "run_tests", "TestCSV", "TestCompatibility", "first_model_call", "instruction"} {
		aliases[s] = s
	}
	var lf *langfuse.Client
	var collector *otel.Exporter
	var err error
	switch mode {
	case "experiment", "scores":
		lf, err = langfuse.New(langfuse.Config{BaseURL: os.Getenv("LANGFUSE_BASE_URL"), ProjectID: os.Getenv("LANGFUSE_PROJECT_ID"), SecretKey: os.Getenv("LANGFUSE_SECRET_KEY"), Aliases: aliases})
	case "collector":
		collector, err = otel.New(otel.Config{Endpoint: os.Getenv("REINS_OTLP_ENDPOINT"), ServiceName: "csv", Aliases: aliases})
	case "offline":
	default:
		return errors.New("unknown export mode")
	}
	if err != nil {
		return err
	}
	for _, b := range batches {
		s := b.Samples[0]
		fmt.Printf("run=%s outcome=%s ", s.RunID, s.Outcome)
		switch mode {
		case "offline":
			fmt.Println("offline")
		case "collector":
			out, err := collector.Export(ctx, s.Input.Trace)
			fmt.Printf("spans=%d receipt=%s\n", out.Spans, out.State)
			if err != nil {
				return err
			}
		case "experiment":
			out, err := lf.ExportBatch(ctx, b)
			fmt.Printf("planned=%d sent=%d missing=%d failed=%d\n", out.Planned, out.Sent, out.Missing, out.Failed)
			for _, sample := range out.Samples {
				fmt.Printf("experiment=%s id=%s trace=%s root=%s receipt=%s\n", sample.ExperimentName, sample.ExperimentID, sample.Trace.TraceID, sample.Trace.RootID, sample.Trace.State)
				printScores(sample.Scores)
			}
			if err != nil {
				return err
			}
		case "scores":
			scores, err := lf.ExportReport(ctx, *s.Report, langfuse.ReportOptions{Version: b.SuiteRevision, Case: &b.Cases[0], Run: &s.Input.Trace})
			printScores(scores)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func printScores(scores []langfuse.ScoreResult) {
	for _, score := range scores {
		fmt.Printf("score=%s id=%s receipt=%s\n", score.Name, score.ID, score.State)
	}
}
