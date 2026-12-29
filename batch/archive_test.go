package batch_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func archiveFixture(t *testing.T) batch.Result {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	suite := lifecycleSuite(eval.OutputEquals("ok"), eval.Check{
		Name: "diagnostic", Evaluate: func(context.Context, eval.Input) (eval.Verdict, error) {
			return eval.Verdict{}, errors.New("private diagnostic error")
		},
	})
	suite.Cases[0].Task.Input = "private task"
	opts := batch.Options{ID: "base", Variant: "v", Repeats: 2}
	r, err := batch.Run(ctx, suite, opts, func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		if s.Task.ID == "next" {
			return batch.Environment{}, errors.New("private preparation error")
		}
		return batch.Environment{Run: func(context.Context) (trace.Run, error) {
			if s.Round == 2 {
				cancel()
				run := lifecycleTrace("interrupted")
				run.StopReason = trace.ContextCanceled
				return run, ctx.Err()
			}
			run := lifecycleTrace("completed")
			run.Output = trace.Content{State: trace.Complete, Text: "ok"}
			run.Metadata = map[string]string{"data": "private trace"}
			return run, nil
		}}, nil
	})
	if !errors.Is(err, context.Canceled) || len(r.Samples) != 4 {
		t.Fatalf("unexpected fixture: %+v, %v", r.Samples, err)
	}
	return r
}

func TestArchiveRoundTrip(t *testing.T) {
	r := archiveFixture(t)
	a, err := r.Archive()
	if err != nil {
		t.Fatal(err)
	}
	if a.Samples[0].Report.Errors[0].Err != nil || r.Samples[0].Report.Errors[0].Err == nil {
		t.Fatal("archive retained raw errors or modified the live report")
	}
	slices.Reverse(a.Samples)
	data, err := json.Marshal(a)
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatalf("unexpected archive: %s, %v", data, err)
	}
	var saved batch.Archive
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	restored, err := saved.Restore()
	if err != nil || len(restored.Samples) != len(r.Samples) {
		t.Fatalf("restore: %+v, %v", restored, err)
	}
	for i, got := range restored.Samples {
		want := r.Samples[i]
		if got.Round != want.Round || got.CaseID != want.CaseID || got.Status != want.Status ||
			got.Outcome != want.Outcome || got.RunID != want.RunID || got.StopReason != want.StopReason ||
			got.Input != nil || len(got.Errors) != len(want.Errors) {
			t.Fatalf("sample %d: %+v, want %+v", i, got, want)
		}
		for j, failure := range got.Errors {
			if failure.Stage != want.Errors[j].Stage || failure.Err != nil {
				t.Fatalf("unexpected stage error: %+v", failure)
			}
		}
	}
	for round := 1; round <= r.Repeats; round++ {
		e, err := restored.Experiment(round)
		if err != nil || len(e.Reports) != 2-round {
			t.Fatalf("round %d: %+v, %v", round, e, err)
		}
	}
	slices.Reverse(a.Samples)
	again, err := restored.Archive()
	if err != nil || !reflect.DeepEqual(again, a) {
		t.Fatalf("archive changed after restoration: %+v, %v", again, err)
	}
}

func TestArchiveSnapshots(t *testing.T) {
	r := archiveFixture(t)
	a, err := r.Archive()
	if err != nil {
		t.Fatal(err)
	}
	a.Samples[0].Report.Errors[0].Err = errors.New("private error injected into archive")
	restored, err := a.Restore()
	if err != nil {
		t.Fatal(err)
	}
	if restored.Samples[0].Report.Errors[0].Err != nil || a.Samples[0].Report.Errors[0].Err == nil {
		t.Fatal("restore retained raw errors or changed the caller's archive")
	}
	r.Cases[0].Required[0] = "changed"
	r.Samples[0].Report.Results[0].Status = eval.Fail
	a.Cases[0].Required[0] = "changed"
	a.Samples[0].Report.Results[0].Status = eval.Fail
	a.Samples[0].Report.Errors[0].Name = "changed"
	a.Samples[1].Stages[0] = batch.StageRun
	if restored.Cases[0].Required[0] != "output_equals" || restored.Samples[0].Report.Results[0].Status != eval.Pass ||
		restored.Samples[0].Report.Errors[0].Name != "diagnostic" || restored.Samples[1].Errors[0].Stage != batch.StagePrepare {
		t.Fatal("restored result shares archive buffers")
	}
	restored.Samples[0].Report.Results[0].Status = eval.Fail
	for _, result := range []batch.Result{r, restored} {
		got, err := result.Archive()
		if err != nil || got.Cases[0].Required[0] != "output_equals" || got.Samples[0].Report.Results[0].Status != eval.Pass ||
			got.Samples[0].Report.Errors[0].Name != "diagnostic" || got.Samples[1].Stages[0] != batch.StagePrepare {
			t.Fatalf("archive snapshot changed: %+v, %v", got, err)
		}
	}
}

func TestArchiveRejectsInvalidSamples(t *testing.T) {
	r := archiveFixture(t)
	for _, tc := range []struct {
		name   string
		change func(*batch.Archive)
	}{
		{"missing", func(a *batch.Archive) { a.Samples = a.Samples[:3] }},
		{"duplicate position", func(a *batch.Archive) { a.Samples[3].CaseID = "first" }},
		{"unknown case", func(a *batch.Archive) { a.Samples[3].CaseID = "other" }},
		{"zero round", func(a *batch.Archive) { a.Samples[0].Round = 0 }},
		{"out of range", func(a *batch.Archive) { a.Samples[3].Round = 3 }},
		{"wrong report case", func(a *batch.Archive) { a.Samples[0].Report.CaseID = "next" }},
		{"wrong report run", func(a *batch.Archive) { a.Samples[0].Report.RunID = "other" }},
		{"reused unreported run", func(a *batch.Archive) { a.Samples[2].RunID = a.Samples[0].RunID }},
		{"missing completed report", func(a *batch.Archive) { a.Samples[0].Report = nil }},
		{"lost report after cleanup error", func(a *batch.Archive) {
			a.Samples[0].Status = batch.Errored
			a.Samples[0].Stages = []batch.Stage{batch.StageClose}
			a.Samples[0].Report = nil
		}},
		{"unstarted with run", func(a *batch.Archive) { a.Samples[3].RunID = "other" }},
		{"unknown stage", func(a *batch.Archive) { a.Samples[1].Stages[0] = "other" }},
		{"duplicate check", func(a *batch.Archive) { a.Samples[0].Report.Errors[0].Name = "output_equals" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := r.Archive()
			if err != nil {
				t.Fatal(err)
			}
			tc.change(&a)
			got, err := a.Restore()
			if !errors.Is(err, eval.ErrInvalidInput) || len(got.Samples) != 0 {
				t.Fatalf("accepted invalid archive: %+v, %v", got, err)
			}
		})
	}
}

func TestArchivedUsagePresence(t *testing.T) {
	for _, tc := range []struct {
		usage string
		valid bool
	}{
		{`{"InputComplete":true}`, false},
		{`{"OutputComplete":true}`, false},
		{`{"InputComplete":true,"InputTokens":null}`, false},
		{`{"OutputComplete":true,"OutputTokens":null}`, false},
		{`{"InputComplete":true,"InputTokens":0}`, true},
		{`{"OutputComplete":true,"OutputTokens":0}`, true},
		{`{"InputComplete":false,"OutputComplete":false}`, true},
	} {
		data := []byte(`{"Report":{"Summary":{"Usage":` + tc.usage + `}}}`)
		var sample batch.ArchivedSample
		err := json.Unmarshal(data, &sample)
		if tc.valid && err != nil || !tc.valid && !errors.Is(err, eval.ErrInvalidInput) {
			t.Fatalf("usage %s, valid=%v: %v", tc.usage, tc.valid, err)
		}
	}
}
