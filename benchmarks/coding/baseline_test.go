package coding_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/benchmarks/coding"
)

// A saved live run can be inspected offline, without model credentials or Docker.
func ExampleRunCLI() {
	var out bytes.Buffer
	err := coding.RunCLI(context.Background(), "", []string{
		"summary", "-json", "baselines/deepseek-v4.1-flash-1017.json",
	}, &out)
	if err != nil {
		panic(err)
	}
	var summary batch.Summary
	if err := json.Unmarshal(out.Bytes(), &summary); err != nil {
		panic(err)
	}
	for _, c := range summary.Cases {
		fmt.Printf("%s passed=%d covered=%d\n", c.CaseID, c.Passed, c.Covered)
	}
	// Output:
	// batch-paused-run passed=0 covered=1
	// csv-acceptance-order passed=1 covered=1
	// eval-snapshot-isolation passed=1 covered=1
}

// A budget interruption leaves the comparison inconclusive even when
// the provider accounted for every attempt in both runs.
func ExampleRunCLI_compare() {
	const dir = "baselines/qwen4-35b-a3b-eval-snapshot/"
	var out bytes.Buffer
	err := coding.RunCLI(context.Background(), "", []string{
		"compare", "-json", dir + "base.json", dir + "search.json",
	}, &out)
	if err != nil {
		panic(err)
	}
	var diff batch.Comparison
	if err := json.Unmarshal(out.Bytes(), &diff); err != nil {
		panic(err)
	}
	fmt.Printf("pairs=%d inconclusive=%d\n", diff.Rates.Pairs, diff.Totals.Inconclusive)
	for _, c := range diff.Rounds[0].Cases {
		fmt.Println(c.CaseID, c.Change, c.Baseline.Outcome, c.Candidate.Outcome)
	}
	// Output:
	// pairs=0 inconclusive=1
	// eval-snapshot-isolation inconclusive pass unknown
}
