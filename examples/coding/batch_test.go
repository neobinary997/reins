package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestBatchCodingAgent(t *testing.T) {
	t.Run("single", func(t *testing.T) { testBatchCodingAgent(t, 1) })
	t.Run("repeated", func(t *testing.T) { testBatchCodingAgent(t, 3) })
}

func testBatchCodingAgent(t *testing.T, repeats int) {
	t.Helper()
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
	runBatch := func(variant, repair string) batch.Result {
		t.Helper()
		prepareSample := func(_ context.Context, s batch.Sample) (batch.Environment, error) {
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
				return batch.Environment{}, fmt.Errorf("project not cleaned before %d/%s: %v %v", s.Round, s.Task.ID, entries, err)
			}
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
			if err := checkCleanProject(p); err != nil {
				return env, err
			}
			model := scripted(repair)
			generate := model.Generate
			calls := 0
			model.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) {
				calls++
				modelCalls++
				if calls > 4 {
					return reins.Reply{}, errors.New("scripted model reused across samples")
				}
				return generate(ctx, req)
			}
			env.Run = func(ctx context.Context) (trace.Run, error) {
				return runCSV(ctx, p, model, s.Task.Input)
			}
			env.Collect = func(ctx context.Context, id string) ([]eval.Evidence, error) {
				collections++
				return collectMarkedProject(ctx, p, id)
			}
			return env, nil
		}
		result, err := batch.Run(ctx, suite, batch.Options{ID: variant, Variant: variant, Repeats: repeats}, prepareSample)
		if err != nil || len(result.Samples) != 2*repeats {
			t.Fatalf("%s: %+v %v", variant, result.Samples, err)
		}
		for _, s := range result.Samples {
			if s.Status != batch.Completed || s.StopReason != trace.Completed || s.Report == nil || s.Report.RunID != s.RunID {
				t.Fatalf("%s: %+v", variant, s)
			}
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
			t.Fatalf("project cleanup: %v %v", entries, err)
		}
		archive, err := result.Archive()
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(archive)
		if err != nil {
			t.Fatal(err)
		}
		var saved batch.Archive
		if err := json.Unmarshal(data, &saved); err != nil {
			t.Fatal(err)
		}
		restored, err := saved.Restore()
		if err != nil || len(restored.Samples) != len(result.Samples) {
			t.Fatalf("restored %s: %d samples, %v", variant, len(restored.Samples), err)
		}
		for i := range repeats {
			csv, lookup := result.Samples[2*i], result.Samples[2*i+1]
			if csv.Round != i+1 || lookup.Round != i+1 || csv.CaseID != "csv" || lookup.CaseID != "query" ||
				csv.Report.Summary.ToolsStarted != 4 || csv.Report.Summary.Attempts != 5 || statuses(*csv.Report)["TestCSV"] != eval.Pass {
				t.Fatalf("unexpected round %d: %+v %+v", i+1, csv, lookup)
			}
			experiment, err := restored.Experiment(i + 1)
			if err != nil || experiment.ID != fmt.Sprintf("%s/%d", variant, i+1) || len(experiment.Cases) != 2 || len(experiment.Reports) != 2 ||
				experiment.Reports[0].RunID != csv.RunID || experiment.Reports[1].RunID != lookup.RunID {
				t.Fatalf("experiment: %+v %v", experiment, err)
			}
		}
		return restored
	}
	base := runBatch("compatible", "fixed.go")
	candidate := runBatch("regression", "broken.go")
	var first batch.Comparison
	for pass := range 2 {
		comparison, err := batch.Compare(base, candidate)
		want := eval.Totals{Planned: 2 * repeats, Regressed: repeats, BothPassed: repeats}
		if err != nil || len(comparison.Rounds) != repeats || comparison.Totals != want {
			t.Fatalf("batch comparison: %+v %v", comparison, err)
		}
		if pass == 0 {
			first = comparison
		} else if !reflect.DeepEqual(first, comparison) {
			t.Fatal("repeated comparison changed the results")
		}
		for i, diff := range comparison.Rounds {
			if len(diff.Cases) != 2 || diff.Totals.Regressed != 1 || diff.Totals.BothPassed != 1 ||
				diff.BaselineID != fmt.Sprintf("compatible/%d", i+1) || diff.CandidateID != fmt.Sprintf("regression/%d", i+1) {
				t.Fatalf("round %d: %+v", i+1, diff)
			}
			csv, query := diff.Cases[0], diff.Cases[1]
			if csv.Baseline.RunID != base.Samples[2*i].RunID || csv.Candidate.RunID != candidate.Samples[2*i].RunID ||
				query.Baseline.RunID != base.Samples[2*i+1].RunID || query.Candidate.RunID != candidate.Samples[2*i+1].RunID {
				t.Fatalf("wrong run IDs in round %d: %+v", i+1, diff.Cases)
			}
			if csv.CaseID != "csv" || csv.Change != eval.Regressed || query.CaseID != "query" || query.Change != eval.BothPassed ||
				!slices.Contains(csv.Checks, eval.CheckComparison{
					Name: "TestCompatibility", Required: true, Baseline: eval.CheckPassed, Candidate: eval.CheckFailed,
				}) {
				t.Fatalf("unexpected changes: %+v", diff.Cases)
			}
		}
		if modelCalls != 12*repeats || lookups != 2*repeats || collections != 2*repeats {
			t.Fatalf("model calls=%d lookups=%d collections=%d", modelCalls, lookups, collections)
		}
	}
}

var errStaleProject = errors.New("previous sample left files in the project")

func checkCleanProject(p project) error {
	for _, name := range []string{"previous-run", "compat_test.go"} {
		if _, err := os.Stat(filepath.Join(p.dir, name)); err == nil {
			return fmt.Errorf("%w: %s", errStaleProject, name)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func collectMarkedProject(ctx context.Context, p project, id string) ([]eval.Evidence, error) {
	if err := os.WriteFile(filepath.Join(p.dir, "previous-run"), []byte(id), 0600); err != nil {
		return nil, err
	}
	return collectCSV(ctx, p, id)
}

func TestBatchSharedProjectDetectsResidue(t *testing.T) {
	p, err := prepare(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	suite := batch.Suite{Revision: "coding-v1", Cases: []batch.Case{{
		Task: eval.Case{ID: "csv", Input: task}, Checks: csvChecks(), Required: []string{"TestCSV", "TestCompatibility"},
	}}}
	// Deliberately reuse the first project without resetting it.
	result, err := batch.Run(context.Background(), suite, batch.Options{ID: "shared", Variant: "fixed", Repeats: 3},
		func(_ context.Context, s batch.Sample) (batch.Environment, error) {
			if err := checkCleanProject(p); err != nil {
				return batch.Environment{}, err
			}
			return batch.Environment{
				Run: func(ctx context.Context) (trace.Run, error) {
					return runCSV(ctx, p, scripted("fixed.go"), s.Task.Input)
				},
				Collect: func(ctx context.Context, id string) ([]eval.Evidence, error) {
					return collectMarkedProject(ctx, p, id)
				},
			}, nil
		})
	if err != nil || len(result.Samples) != 3 || result.Samples[0].Outcome != eval.CasePassed {
		t.Fatalf("shared project: %+v %v", result.Samples, err)
	}
	for _, s := range result.Samples[1:] {
		if s.Status != batch.Errored || s.RunID != "" || len(s.Errors) != 1 ||
			s.Errors[0].Stage != batch.StagePrepare || !errors.Is(s.Errors[0].Err, errStaleProject) {
			t.Fatalf("missed residue: %+v", s)
		}
	}
	// With the marker removed, the hidden test alone must still be detected.
	if err := os.Remove(filepath.Join(p.dir, "previous-run")); err != nil {
		t.Fatal(err)
	}
	if err := checkCleanProject(p); !errors.Is(err, errStaleProject) {
		t.Fatalf("missed the independent test: %v", err)
	}
}
