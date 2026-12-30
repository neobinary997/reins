package coding

import (
	"context"
	"encoding/json"
	"os"
	"sync/atomic"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
)

// The script consumes only the last tool result. This compares execution
// and request sizes, not a real model's ability to recover older information.
func TestDockerContextWindow(t *testing.T) {
	if os.Getenv("REINS_TEST_DOCKER") != "1" {
		t.Skip("requires Docker and the pinned Git history")
	}
	run := func(label string, window bool) (batch.Result, int64) {
		t.Helper()
		var size atomic.Int64
		runner := codingRunner{repo: "../..", scripted: "reference", maxSteps: 20}
		runner.prepareMessages = func(_ context.Context, req reins.Request) ([]reins.Message, error) {
			// Each scripted batch contains exactly one call. Keep the original
			// prompt and the last paired request and result.
			if window && len(req.Messages) > 3 {
				req.Messages = append(req.Messages[:1], req.Messages[len(req.Messages)-2:]...)
			}
			data, err := json.Marshal(req)
			if err != nil {
				return nil, err
			}
			size.Add(int64(len(data)))
			return req.Messages, nil
		}
		result, err := runner.run(context.Background(), batch.Options{ID: "window-" + label, Variant: label, Parallelism: 2})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range result.Samples {
			if s.Outcome != eval.CasePassed || s.Report == nil || len(s.Report.Errors) > 0 {
				t.Fatalf("%s %s: outcome=%s errors=%v report=%+v", label, s.CaseID, s.Outcome, s.Errors, s.Report)
			}
			summary := s.Report.Summary
			t.Logf("%s %s: %s calls=%d tools=%d duration=%v usage=%+v", label, s.CaseID, s.Outcome, summary.ModelCalls, summary.ToolsStarted, summary.Duration, summary.Usage)
		}
		t.Logf("%s request bytes=%d", label, size.Load())
		return result, size.Load()
	}
	base, full := run("full", false)
	candidate, reduced := run("latest", true)
	diff, err := batch.Compare(base, candidate)
	if err != nil || diff.Rates.Pairs != 3 || diff.Baseline.Passed != 3 || diff.Candidate.Passed != 3 || reduced <= 0 || reduced >= full {
		t.Fatalf("comparison %+v bytes %d -> %d err %v", diff.Statistics, full, reduced, err)
	}
	t.Logf("paired %+v", diff.Statistics)
}
