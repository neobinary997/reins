package trace

import (
	"maps"
	"slices"
)

// Clone returns an independent copy of the run, preserving missing fields.
func (r Run) Clone() Run {
	r.Metadata = maps.Clone(r.Metadata)
	r.Artifacts = slices.Clone(r.Artifacts)
	r.Steps = slices.Clone(r.Steps)
	for i := range r.Steps {
		step := &r.Steps[i]
		step.ToolCalls = slices.Clone(step.ToolCalls)
		step.ModelCall.Attempts = slices.Clone(step.ModelCall.Attempts)
		for j := range step.ModelCall.Attempts {
			attempt := &step.ModelCall.Attempts[j]
			attempt.InputTokens = cloneTokens(attempt.InputTokens)
			attempt.OutputTokens = cloneTokens(attempt.OutputTokens)
		}
	}
	return r
}

func cloneTokens(tokens *int64) *int64 {
	if tokens == nil {
		return nil
	}
	count := *tokens
	return &count
}
