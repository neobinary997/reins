package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestBatchCodingAgent(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	original, err := fixture.ReadFile("testdata/project/parser.go")
	if err != nil {
		t.Fatal(err)
	}
	suite := batch.Suite{Revision: "coding-v1", Cases: []batch.Case{
		{Task: eval.Case{ID: "csv", Input: task}, Checks: csvChecks(), Required: []string{"TestCSV", "TestCompatibility"}},
		{Task: eval.Case{ID: "query", Input: "csvfix"}, Checks: []eval.Check{eval.OutputEquals("ParseLine")}, Required: []string{"output_equals"}},
	}}
	var modelCalls, lookups, collections int
	exports := map[string]string{"csvfix": "ParseLine"}
	query, err := reins.New(reins.Model{Name: "lookup", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		modelCalls++
		if len(req.Messages) == 1 {
			args, err := json.Marshal(req.Messages[0].Text)
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "1", Name: "lookup", Arguments: args}}}, err
		}
		last := req.Messages[len(req.Messages)-1].Result
		if last == nil || last.ErrorKind != "" {
			return reins.Reply{}, errors.New("missing lookup result")
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: last.Content}, nil
	}}, reins.Tool{
		Definition: reins.ToolDefinition{Name: "lookup"},
		Execute: func(_ context.Context, args json.RawMessage) (string, error) {
			lookups++
			var name string
			if err := json.Unmarshal(args, &name); err != nil {
				return "", err
			}
			return exports[name], nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	runBatch := func(variant, repair string) eval.Experiment {
		t.Helper()
		model := scripted(repair)
		generate := model.Generate
		model.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) {
			modelCalls++
			return generate(ctx, req)
		}
		prepareSample := func(_ context.Context, s batch.Sample) (batch.Environment, error) {
			if s.Task.ID == "query" {
				return batch.Environment{Run: func(ctx context.Context) (trace.Run, error) {
					r, err := query.RunWith(ctx, s.Task.Input, reins.RunOptions{
						Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
							if item.Kind == reins.FinalOutput {
								return trace.Content{State: trace.Complete, Text: item.Text}
							}
							return trace.Content{}
						},
					})
					return r.Trace, err
				}}, nil
			}
			dir, err := os.MkdirTemp(root, "sample-")
			if err != nil {
				return batch.Environment{}, err
			}
			env := batch.Environment{Close: func(context.Context) error { return os.RemoveAll(dir) }}
			p, err := prepare(dir, false)
			if err != nil {
				return env, err
			}
			source, err := os.ReadFile(filepath.Join(p.dir, "parser.go"))
			if err != nil || !bytes.Equal(source, original) {
				return env, errors.New("project did not start from the original parser")
			}
			if _, err := os.Stat(filepath.Join(p.dir, "compat_test.go")); !os.IsNotExist(err) {
				return env, errors.New("independent test visible before Run")
			}
			env.Run = func(ctx context.Context) (trace.Run, error) {
				return runCSV(ctx, p, model, s.Task.Input)
			}
			env.Collect = func(ctx context.Context, id string) ([]eval.Evidence, error) {
				collections++
				return collectCSV(ctx, p, id)
			}
			return env, nil
		}
		result, err := batch.Run(ctx, suite, batch.Options{ID: variant, Variant: variant}, prepareSample)
		if err != nil || len(result.Samples) != 2 {
			t.Fatalf("%s: %+v %v", variant, result.Samples, err)
		}
		for _, s := range result.Samples {
			if s.Status != batch.Completed || s.StopReason != trace.Completed || s.Report == nil || s.Report.RunID != s.RunID {
				t.Fatalf("%s: %+v", variant, s)
			}
		}
		csv := result.Samples[0].Report
		if csv.Summary.ToolsStarted != 4 || csv.Summary.Attempts != 5 || statuses(*csv)["TestCSV"] != eval.Pass {
			t.Fatalf("unexpected CSV execution: %+v", csv)
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
			t.Fatalf("project cleanup: %v %v", entries, err)
		}
		experiment, err := result.Experiment(1)
		if err != nil || len(experiment.Reports) != 2 {
			t.Fatalf("experiment: %+v %v", experiment, err)
		}
		return experiment
	}
	base := runBatch("compatible", "fixed.go")
	candidate := runBatch("regression", "broken.go")
	for range 2 {
		diff, err := eval.Compare(base, candidate)
		if err != nil || len(diff.Cases) != 2 || diff.Totals.Regressed != 1 || diff.Totals.BothPassed != 1 {
			t.Fatalf("comparison: %+v %v", diff, err)
		}
		csv, query := diff.Cases[0], diff.Cases[1]
		if csv.CaseID != "csv" || csv.Change != eval.Regressed || query.CaseID != "query" || query.Change != eval.BothPassed ||
			!slices.Contains(csv.Checks, eval.CheckComparison{
				Name: "TestCompatibility", Required: true, Baseline: eval.CheckPassed, Candidate: eval.CheckFailed,
			}) {
			t.Fatalf("unexpected changes: %+v", diff.Cases)
		}
		if modelCalls != 12 || lookups != 2 || collections != 2 {
			t.Fatalf("model calls=%d lookups=%d collections=%d", modelCalls, lookups, collections)
		}
	}
}
