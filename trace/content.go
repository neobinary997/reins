package trace

// ContentState describes the evidence available for one piece of content.
// An empty state in a historical trace supplies no evidence.
type ContentState string

const (
	NotProduced ContentState = "not_produced"
	NotCaptured ContentState = "not_captured"
	Redacted    ContentState = "redacted"
	Complete    ContentState = "complete"
)

// Content holds either inline text or an application-owned external reference.
type Content struct {
	State ContentState
	Text  string `json:",omitempty"`
	Ref   string `json:",omitempty"`
}

// ContentKind identifies a potentially sensitive input to the capture policy.
type ContentKind string

const (
	TaskInput     ContentKind = "task_input"
	FinalOutput   ContentKind = "final_output"
	ModelInput    ContentKind = "model_input"
	ModelReply    ContentKind = "model_reply"
	ToolArguments ContentKind = "tool_arguments"
	ToolOutput    ContentKind = "tool_output"
	ErrorText     ContentKind = "error_text"
)

// CaptureItem supplies text to a trusted policy. Structured model inputs and
// replies use JSON, which can include messages, tool arguments and results.
type CaptureItem struct {
	Kind     ContentKind
	RunID    string
	RecordID string
	Text     string
}
