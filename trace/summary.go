package trace

import "time"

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
// every attempt reports a nonnegative count for that direction.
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
	for _, step := range r.Steps {
		s.ToolCalls += len(step.ToolCalls)
		for _, tool := range step.ToolCalls {
			if !tool.StartedAt.IsZero() {
				s.ToolsStarted++
			}
		}
		call := step.ModelCall
		if call.Record == (Record{}) && call.StepID == "" && call.Model == "" &&
			call.FinishReason == "" && len(call.Attempts) == 0 {
			continue
		}
		s.ModelCalls++
		s.Attempts += len(call.Attempts)
		if len(call.Attempts) == 0 {
			s.Usage.InputComplete = false
			s.Usage.OutputComplete = false
		}
		for _, attempt := range call.Attempts {
			if attempt.InputTokens == nil || *attempt.InputTokens < 0 {
				s.Usage.InputComplete = false
			} else {
				s.Usage.InputTokens += *attempt.InputTokens
			}
			if attempt.OutputTokens == nil || *attempt.OutputTokens < 0 {
				s.Usage.OutputComplete = false
			} else {
				s.Usage.OutputTokens += *attempt.OutputTokens
			}
		}
	}
	return s
}
