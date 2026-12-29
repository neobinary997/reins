package reins

import "github.com/neobinary997/reins/trace"

// TextDelta is a provisional fragment of assistant text from one model step.
// It can contain sensitive data and is never recorded as a trace event.
type TextDelta struct {
	RunID  string
	StepID string
	Text   string
}

// Event callbacks use the lifecycle types from package trace.
type (
	EventKind = trace.EventKind
	Event     = trace.Event
)

const (
	RunStarted      = trace.RunStarted
	RunPaused       = trace.RunPaused
	RunResumed      = trace.RunResumed
	RunFinished     = trace.RunFinished
	StepStarted     = trace.StepStarted
	StepFinished    = trace.StepFinished
	ModelStarting   = trace.ModelStarting
	ModelFinished   = trace.ModelFinished
	AttemptReported = trace.AttemptReported
	ToolRequested   = trace.ToolRequested
	ToolStarting    = trace.ToolStarting
	ToolFinished    = trace.ToolFinished
)

// Capture callbacks receive potentially sensitive content.
type (
	ContentKind = trace.ContentKind
	CaptureItem = trace.CaptureItem
)

const (
	TaskInput     = trace.TaskInput
	FinalOutput   = trace.FinalOutput
	ModelInput    = trace.ModelInput
	ModelReply    = trace.ModelReply
	ToolArguments = trace.ToolArguments
	ToolOutput    = trace.ToolOutput
	ErrorText     = trace.ErrorText
)
