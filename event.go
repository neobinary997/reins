package reins

import (
	"context"
	"time"

	"github.com/neobinary997/reins/trace"
)

// EventKind identifies a lifecycle transition within a run.
type EventKind string

const (
	RunStarted      EventKind = "run_started"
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
	Status     trace.Status
	ErrorKind  string
	StopReason trace.StopReason
}

func (x *execution) emit(ctx context.Context, kind EventKind, stepID string, record trace.Record, name, callID string) {
	if x.opts.Observe == nil {
		return
	}
	x.opts.Observe(ctx, Event{
		Kind: kind, At: time.Now(), RunID: x.result.Trace.ID, StepID: stepID,
		RecordID: record.ID, Name: name, CallID: callID, Status: record.Status,
		ErrorKind: record.ErrorKind, StopReason: x.result.Trace.StopReason,
	})
}
