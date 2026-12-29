package eval_test

import (
	"fmt"

	"github.com/neobinary997/reins/eval"
)

func ExampleCompare() {
	// The application requires both tests. The instruction check is diagnostic.
	plan := []eval.CaseSpec{{ID: "csv", Required: []string{"TestCSV", "TestCompatibility"}}}
	before := eval.Report{CaseID: "csv", RunID: "run-a", Results: []eval.Result{
		{Name: "TestCSV", Verdict: eval.Verdict{Status: eval.Pass, Reason: "quoted commas parsed"}},
		{Name: "TestCompatibility", Verdict: eval.Verdict{Status: eval.Pass, Reason: "empty input preserved"}},
		{Name: "instruction", Verdict: eval.Verdict{Status: eval.InsufficientEvidence, Reason: "input unavailable"}},
	}}
	after := eval.Report{CaseID: "csv", RunID: "run-b", Results: []eval.Result{
		{Name: "TestCompatibility", Verdict: eval.Verdict{Status: eval.Fail, Reason: "empty input changed"}},
		before.Results[0], before.Results[2],
	}}
	base := eval.Experiment{
		ID: "batch-01", Variant: "compatible", SuiteRevision: "csv-v1",
		Cases: plan, Reports: []eval.Report{before},
	}
	candidate := eval.Experiment{
		ID: "batch-02", Variant: "regression", SuiteRevision: "csv-v1",
		Cases: plan, Reports: []eval.Report{after},
	}
	diff, err := eval.Compare(base, candidate)
	if err != nil {
		panic(err)
	}
	t := diff.Totals
	fmt.Printf("passed %d/%d -> %d/%d\n", t.BaselinePassed(), t.Comparable(), t.CandidatePassed(), t.Comparable())
	for _, c := range diff.Cases {
		fmt.Println(c.CaseID, c.Change, c.Baseline.RunID, c.Candidate.RunID)
		for _, check := range c.Checks {
			if check.Baseline != check.Candidate {
				fmt.Println(check.Name, check.Baseline, check.Candidate)
			}
		}
	}
	// Output:
	// passed 1/1 -> 0/1
	// csv regressed run-a run-b
	// TestCompatibility pass fail
}
