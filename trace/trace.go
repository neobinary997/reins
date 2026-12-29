// Package trace defines content-free execution records shared by runners and evaluators.
package trace

import "time"

// Status describes the outcome of a recorded operation.
type Status string

const (
	Succeeded Status = "succeeded"
	Failed    Status = "failed"
	Canceled  Status = "canceled"
	Stopped   Status = "stopped"
)

// StopReason explains why execution stopped, independently of task success.
type StopReason string

const (
	Completed       StopReason = "completed"
	ModelError      StopReason = "model_error"
	InvalidResponse StopReason = "invalid_response"
	ContextCanceled StopReason = "context_canceled"
	StepLimit       StopReason = "step_limit"
)

// Record contains the common facts of an operation. ErrorKind never contains raw error text.
type Record struct {
	ID        string
	Status    Status
	StartedAt time.Time
	EndedAt   time.Time
	ErrorKind string
}

// Run records one invocation of an agent.
type Run struct {
	Record
	Version    int
	AgentID    string
	StopReason StopReason
	Steps      []Step
}

// Step groups one model decision and the work it requests.
type Step struct {
	Record
	RunID     string
	Number    int
	ModelCall ModelCall
	ToolCalls []ToolCall
}

// ModelCall records a logical model call, excluding the prompt and reply contents.
type ModelCall struct {
	Record
	StepID       string
	Model        string
	FinishReason string
}

// ToolCall records a request in model order. StartedAt is zero if execution never began.
type ToolCall struct {
	Record
	StepID       string
	CallID       string
	Name         string
	RequestedAt  time.Time
	ResultSource string
}
