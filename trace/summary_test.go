package trace_test

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/neobinary997/reins/trace"
)

func TestSummary(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	zero, input, output := int64(0), int64(7), int64(3)
	run := trace.Run{
		Record: trace.Record{StartedAt: start, EndedAt: start.Add(time.Second)},
		Steps: []trace.Step{
			{
				ModelCall: trace.ModelCall{Attempts: []trace.Attempt{
					{Record: trace.Record{Status: trace.Failed}, InputTokens: &input, OutputTokens: &zero},
					{InputTokens: &input, OutputTokens: &output},
				}},
				ToolCalls: []trace.ToolCall{
					{Record: trace.Record{StartedAt: start, Status: trace.Failed}},
					{Record: trace.Record{Status: trace.Canceled}, RequestedAt: start},
				},
			},
			{ModelCall: trace.ModelCall{Attempts: []trace.Attempt{{InputTokens: &zero}}}},
		},
	}
	before, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	want := trace.Summary{
		Steps: 2, ModelCalls: 2, Attempts: 3, ToolCalls: 2, ToolsStarted: 1,
		Duration: time.Second,
		Usage:    trace.Usage{InputTokens: 14, OutputTokens: 3, InputComplete: true},
	}
	if got := run.Summary(); got != want {
		t.Fatalf("Summary() = %+v, want %+v", got, want)
	}
	after, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("Summary modified the run")
	}
}

func TestSummaryHistoricalV1(t *testing.T) {
	var run trace.Run
	if err := json.Unmarshal([]byte(`{"Version":1,"Steps":[{"ModelCall":{"ID":"call-1","Status":"succeeded"}}]}`), &run); err != nil {
		t.Fatal(err)
	}
	want := trace.Summary{Steps: 1, ModelCalls: 1}
	if got := run.Summary(); got != want {
		t.Fatalf("Summary() = %+v, want %+v", got, want)
	}
}

func TestSummaryUsage(t *testing.T) {
	zero, negative, known := int64(0), int64(-1), int64(5)
	max := int64(math.MaxInt64)
	for _, tc := range []struct {
		name     string
		attempts []trace.Attempt
		want     trace.Usage
	}{
		{"explicit zero", []trace.Attempt{{InputTokens: &zero, OutputTokens: &zero}}, trace.Usage{InputComplete: true, OutputComplete: true}},
		{"negative input", []trace.Attempt{{InputTokens: &negative, OutputTokens: &known}}, trace.Usage{OutputTokens: 5, OutputComplete: true}},
		{"negative output", []trace.Attempt{{InputTokens: &known, OutputTokens: &negative}}, trace.Usage{InputTokens: 5, InputComplete: true}},
		{"unknown input", []trace.Attempt{{OutputTokens: &zero}}, trace.Usage{OutputComplete: true}},
		{"overflow", []trace.Attempt{{InputTokens: &max, OutputTokens: &zero}, {InputTokens: &known, OutputTokens: &known}}, trace.Usage{InputTokens: math.MaxInt64, OutputTokens: 5, OutputComplete: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := trace.Run{Steps: []trace.Step{{ModelCall: trace.ModelCall{Attempts: tc.attempts}}}}
			if got := run.Summary().Usage; got != tc.want {
				t.Fatalf("Usage = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSummaryWithoutModelCalls(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, record := range []trace.Record{
		{StartedAt: start},
		{EndedAt: start},
		{StartedAt: start, EndedAt: start.Add(-time.Second)},
	} {
		run := trace.Run{Record: record, Steps: []trace.Step{{}}}
		want := trace.Summary{Steps: 1, Usage: trace.Usage{InputComplete: true, OutputComplete: true}}
		if got := run.Summary(); got != want {
			t.Fatalf("Summary() = %+v, want %+v", got, want)
		}
	}
}
