package trace

import (
	"math"
	"time"
)

// Summary describes the recorded work in a run. Duration is zero when the
// run timestamps are missing or reversed.
type Summary struct {
	Steps        int
	ModelCalls   int
	Attempts     int
	ToolCalls    int
	ToolsStarted int
	Duration     time.Duration
	Usage        Usage
}

// Usage totals known tokens across visible attempts, including failed ones.
// Each direction is complete only if every model call reports attempts and
// every attempt reports a nonnegative count for that direction. Detectable
// gaps make both totals incomplete. Overflow saturates the affected total
// and marks that direction incomplete.
type Usage struct {
	InputTokens    int64
	OutputTokens   int64
	InputComplete  bool
	OutputComplete bool
}

// Summary computes counts, elapsed time, and usage from the recorded facts.
func (r Run) Summary() Summary {
	s := Summary{
		Steps: len(r.Steps),
		Usage: Usage{InputComplete: true, OutputComplete: true},
	}
	if !r.StartedAt.IsZero() && !r.EndedAt.IsZero() && !r.EndedAt.Before(r.StartedAt) {
		s.Duration = r.EndedAt.Sub(r.StartedAt)
	}
	var missingRecords, lastRequestedTools bool
	for i, step := range r.Steps {
		// Older records can omit numbers. Explicit ordinals are one-based.
		if step.Number != 0 && step.Number != i+1 {
			missingRecords = true
		}
		s.ToolCalls += len(step.ToolCalls)
		for _, tool := range step.ToolCalls {
			if !tool.StartedAt.IsZero() {
				s.ToolsStarted++
			}
		}
		call := step.ModelCall
		if !step.hasModelCall() {
			continue
		}
		s.ModelCalls++
		lastRequestedTools = len(step.ToolCalls) > 0 || call.FinishReason == "tool_calls"
		s.Attempts += len(call.Attempts)
		if len(call.Attempts) == 0 {
			missingRecords = true
		}
		for j, attempt := range call.Attempts {
			if attempt.Number != 0 && attempt.Number != j+1 {
				missingRecords = true
			}
			addTokens(&s.Usage.InputTokens, &s.Usage.InputComplete, attempt.InputTokens)
			addTokens(&s.Usage.OutputTokens, &s.Usage.OutputComplete, attempt.OutputTokens)
		}
	}
	// A final answer requires a separate decision after any tool batch.
	// Preserve visible counts even if that decision or all calls are missing.
	finalAnswer := produced(r.Output) || r.StopReason == Completed
	if missingRecords || (s.ModelCalls == 0 && r.StopReason.requiresModel()) ||
		(finalAnswer && (s.ModelCalls == 0 || lastRequestedTools)) {
		s.Usage.InputComplete, s.Usage.OutputComplete = false, false
	}
	return s
}

func (reason StopReason) requiresModel() bool {
	switch reason {
	case Completed, ModelError, InvalidResponse, StepLimit, CheckError:
		return true
	}
	return false
}

// A partial Trace v1 may retain the evidence of a call but none of its attempts.
func (step *Step) hasModelCall() bool {
	c := &step.ModelCall
	if len(c.Attempts) > 0 || !c.StartedAt.IsZero() || c.FinishReason != "" ||
		len(step.ToolCalls) > 0 || produced(c.Input) || produced(c.Reply) {
		return true
	}
	// The loop also creates a pending record when canceled before dispatch.
	return c.Status != Canceled && (c.Record != (Record{}) || c.StepID != "" || c.Model != "")
}

func produced(c Content) bool {
	return c.State == Complete || c.State == Redacted || c.State == NotCaptured
}

func addTokens(total *int64, complete *bool, count *int64) {
	switch {
	case count == nil || *count < 0:
		*complete = false
	case *count > math.MaxInt64-*total:
		*total, *complete = math.MaxInt64, false
	default:
		*total += *count
	}
}
