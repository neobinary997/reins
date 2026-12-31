// Package trace defines execution records shared by runners and evaluators.
package trace

import "time"

// Status describes the outcome of a recorded operation.
type Status string

const (
	Pending   Status = "pending"
	Running   Status = "running"
	Rejected  Status = "rejected"
	Succeeded Status = "succeeded"
	Failed    Status = "failed"
	Canceled  Status = "canceled"
	Stopped   Status = "stopped"
	Paused    Status = "paused"
)

// StopReason explains why execution stopped, independently of task success.
type StopReason string

const (
	Completed        StopReason = "completed"
	PreparationError StopReason = "preparation_error"
	ModelError       StopReason = "model_error"
	InvalidResponse  StopReason = "invalid_response"
	ContextCanceled  StopReason = "context_canceled"
	StepLimit        StopReason = "step_limit"
	TokenLimit       StopReason = "token_limit"
	UsageUnknown     StopReason = "usage_unknown"
	CheckError       StopReason = "check_error"
	AwaitingApproval StopReason = "awaiting_approval"
	StepPaused       StopReason = "step_paused"
	CheckpointError  StopReason = "checkpoint_error"
)

// Record contains the common facts of an operation. ErrorKind never contains raw error text.
type Record struct {
	ID        string
	Status    Status
	StartedAt time.Time
	EndedAt   time.Time
	ErrorKind string
	ErrorText Content
}

// Run records one invocation of an agent.
type Run struct {
	Record
	Version    int
	AgentID    string
	StopReason StopReason
	// MaxTokens is the per-run decision threshold. Zero disables it.
	MaxTokens int64 `json:",omitempty"`
	Steps     []Step
	Input     Content
	Output    Content
	Metadata  map[string]string `json:",omitempty"`
	Artifacts []Artifact        `json:",omitempty"`
}

// Artifact links external evidence to its enclosing run. RecordID optionally
// identifies a specific step or call. Readers need not resolve Ref.
type Artifact struct {
	Name     string
	Ref      string
	RecordID string `json:",omitempty"`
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
	Attempts     []Attempt
	Input        Content
	Reply        Content
}

// Attempt is a provider request observed by the adapter. A nil token count
// means unknown, independently for input and output.
type Attempt struct {
	Record
	ModelCallID  string
	Number       int
	Provider     string
	Model        string
	InputTokens  *int64
	OutputTokens *int64
}

// ToolCall records a request in model order. StartedAt is zero if execution never began.
type ToolCall struct {
	Record
	StepID       string
	CallID       string
	Name         string
	RequestedAt  time.Time
	ResultSource string
	Arguments    Content
	Result       Content
	// Approval records a human decision separately from the tool outcome.
	Approval string `json:",omitempty"`
}
