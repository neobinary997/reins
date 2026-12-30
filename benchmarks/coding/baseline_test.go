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
