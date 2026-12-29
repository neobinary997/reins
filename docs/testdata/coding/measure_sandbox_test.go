// Copy this file into each exported examples/coding directory for comparison.
package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestMeasureSandboxRun(t *testing.T) {
	if os.Getenv("REINS_TEST_DOCKER") != "1" {
		t.Skip("requires a local sandbox image")
	}
	ctx := context.Background()
	dir := t.TempDir()
	start := time.Now()
	p, err := prepare(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	// The baseline predates warmCache. Both versions otherwise run the same case.
	if cached, ok := any(&p).(interface{ warmCache(context.Context, string) }); ok {
		cache := os.Getenv("REINS_BENCH_CACHE")
		if cache == "" {
			t.Fatal("set REINS_BENCH_CACHE to a private temporary directory")
		}
		cached.warmCache(ctx, cache)
	}
	ready := time.Now()
	a, err := run(ctx, p, scripted("fixed.go"))
	end := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	s := a.Input.Trace.Summary()
	if s.Steps != 4 || s.Attempts != 5 || s.ToolsStarted != 4 || a.Input.Trace.StopReason != trace.Completed ||
		len(a.Report.Results) != 4 || a.Report.Results[0].Status != eval.Pass ||
		a.Report.Results[1].Status != eval.Pass || len(a.Report.Errors) != 0 {
		t.Fatalf("unexpected acceptance report: %+v", a.Report)
	}
	t.Logf("prepare=%s independent=%s total=%s", ready.Sub(start), end.Sub(a.Input.Trace.EndedAt), end.Sub(start))
}
