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
