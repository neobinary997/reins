package reins

import (
	"context"
	"encoding/json"

	"github.com/neobinary997/reins/trace"
)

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

func (x *execution) capture(ctx context.Context, id string, kind ContentKind, value any) trace.Content {
	if value == nil {
		return trace.Content{State: trace.NotProduced}
	}
	skipped := trace.Content{State: trace.NotCaptured}
	if x.opts.Capture == nil {
		return skipped
	}
	var text string
	switch v := value.(type) {
	case string:
		text = v
	case []byte:
		text = string(v)
	case error:
		text = v.Error()
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return skipped
		}
		text = string(data)
	}
	out := x.opts.Capture(ctx, CaptureItem{Kind: kind, RunID: x.result.Trace.ID, RecordID: id, Text: text})
	if out.State != trace.Complete && out.State != trace.Redacted {
		return skipped
	}
	if out.Ref != "" {
		out.Text = ""
	}
	return out
}
