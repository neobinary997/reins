package trace_test

import (
	"reflect"
	"testing"

	"github.com/neobinary997/reins/trace"
)

func TestRunCloneIsolation(t *testing.T) {
	record := func() trace.Run {
		input, output := int64(7), int64(0)
		return trace.Run{
			Version:   1,
			Metadata:  map[string]string{"case": "original"},
			Artifacts: []trace.Artifact{{Ref: "report"}},
			Steps: []trace.Step{{
				Number: 1,
				ModelCall: trace.ModelCall{Attempts: []trace.Attempt{
					{Number: 1, InputTokens: &input, OutputTokens: &output},
				}},
				ToolCalls: []trace.ToolCall{{Name: "test"}},
			}},
		}
	}
	run := record()
	clone := run.Clone()
	if !reflect.DeepEqual(clone, run) {
		t.Fatal("clone differs from original")
	}
	clone.Metadata["case"] = "changed"
	clone.Artifacts[0].Ref = "changed"
	step := &clone.Steps[0]
	step.Number = 2
	step.ToolCalls[0].Name = "changed"
	attempt := &step.ModelCall.Attempts[0]
	attempt.Number = 2
	*attempt.InputTokens = 8
	*attempt.OutputTokens = 1
	if !reflect.DeepEqual(run, record()) {
		t.Fatal("editing the clone changed the original run")
	}
}

func TestRunClonePreservesMissingFields(t *testing.T) {
	for _, run := range []trace.Run{
		{},
		{Version: 1, Steps: []trace.Step{
			{},
			{ModelCall: trace.ModelCall{Attempts: []trace.Attempt{{}}}},
		}},
		{Metadata: map[string]string{}, Artifacts: []trace.Artifact{}, Steps: []trace.Step{}},
	} {
		if clone := run.Clone(); !reflect.DeepEqual(clone, run) {
			t.Fatalf("clone = %#v, want %#v", clone, run)
		}
	}
}
