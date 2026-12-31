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
	// A final reply can survive cancellation or the loss of all step records.
	end := r.StopReason
	if produced(r.Output) {
		end = Completed
	}
	missingRecords := len(r.Steps) == 0 && end.requiresModel()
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
		last := i == len(r.Steps)-1
		if !step.hasModelCall() {
			// Only a terminal step can be canceled before dispatch.
			if !last || step.Status == Succeeded || step.Status == Failed || end.requiresModel() {
				missingRecords = true
			}
			continue
		}
		call := step.ModelCall
		s.ModelCalls++
		s.Attempts += len(call.Attempts)
		if len(call.Attempts) == 0 || (last && step.conflictsWithEnd(end)) {
			missingRecords = true
		}
		allFailed := true
		for j, attempt := range call.Attempts {
			if attempt.Number != 0 && attempt.Number != j+1 {
				missingRecords = true
			}
			if !attempt.failed() {
				allFailed = false
			}
			addTokens(&s.Usage.InputTokens, &s.Usage.InputComplete, attempt.InputTokens)
			addTokens(&s.Usage.OutputTokens, &s.Usage.OutputComplete, attempt.OutputTokens)
		}
		// A reply can fail validation after the request itself succeeded.
		invalidReply := end == InvalidResponse && call.FinishReason != ""
		if allFailed && (invalidReply || step.acceptedReply() || !last || end.requiresReply()) {
			missingRecords = true
		}
	}
	// A truncated run can still end in a perfectly paired tool batch.
	// Check the visible totals against the recorded decision boundary.
	u := s.Usage
	if end == TokenLimit && r.MaxTokens > 0 && u.InputTokens < r.MaxTokens-u.OutputTokens ||
		end == UsageUnknown && u.InputComplete && u.OutputComplete {
		missingRecords = true
	}
	if missingRecords {
		s.Usage.InputComplete, s.Usage.OutputComplete = false, false
	}
	return s
}

func (a *Attempt) failed() bool {
	// An archived error can outlive its status. Missing both proves nothing.
	return a.Status == Failed || a.Status == Canceled || (a.Status == "" && a.ErrorKind != "")
}

func (step *Step) acceptedReply() bool {
	return step.Status == Succeeded || step.ModelCall.Status == Succeeded || len(step.ToolCalls) > 0
}

// A missing last step leaves all visible ordinals intact. Only use facts
// that contradict the recorded outcome, since v1 records can omit statuses.
func (step *Step) conflictsWithEnd(end StopReason) bool {
	call := &step.ModelCall
	switch end {
	case Completed:
		return len(step.ToolCalls) > 0 || call.FinishReason == "tool_calls" || call.Status == Failed
	case ModelError, InvalidResponse:
		// An invalid reply can still carry a provider finish reason.
		return step.acceptedReply()
	case CheckError:
		// A check fails after a successful model call, but fails the step.
		return step.Status == Succeeded || call.Status == Failed || call.FinishReason == "stop"
	case AwaitingApproval, StepPaused, CheckpointError, TokenLimit, UsageUnknown:
		return len(step.ToolCalls) == 0 || call.Status == Failed || call.FinishReason == "stop" ||
			(end == AwaitingApproval && step.Status != Paused)
	}
	return false
}

func (reason StopReason) requiresModel() bool {
	return reason.requiresReply() || reason == ModelError || reason == InvalidResponse
}

func (reason StopReason) requiresReply() bool {
	switch reason {
	case Completed, StepLimit, TokenLimit, UsageUnknown, CheckError, AwaitingApproval, StepPaused, CheckpointError:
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
