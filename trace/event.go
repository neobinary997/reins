package trace

import "time"

// EventKind identifies a lifecycle transition within a run.
type EventKind string

const (
	RunStarted      EventKind = "run_started"
	RunPaused       EventKind = "run_paused"
	RunResumed      EventKind = "run_resumed"
	RunFinished     EventKind = "run_finished"
	StepStarted     EventKind = "step_started"
	StepFinished    EventKind = "step_finished"
	ModelStarting   EventKind = "model_starting"
	ModelFinished   EventKind = "model_finished"
	AttemptReported EventKind = "attempt_reported"
	ToolRequested   EventKind = "tool_requested"
	ToolStarting    EventKind = "tool_starting"
	ToolFinished    EventKind = "tool_finished"
)

// Event is a content-free value snapshot. Starting events precede the last
// cancellation check. Only Trace.StartedAt proves that a callback ran.
type Event struct {
	Kind       EventKind
	At         time.Time
	RunID      string
	StepID     string
	RecordID   string
	Name       string
	CallID     string
	Status     Status
	ErrorKind  string
	StopReason StopReason
}
