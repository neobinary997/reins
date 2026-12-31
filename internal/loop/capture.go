package loop

import (
	"context"
	"encoding/json"

	"github.com/neobinary997/reins/model"
	"github.com/neobinary997/reins/trace"
)

func (x *Execution) capture(ctx context.Context, id string, kind trace.ContentKind, value any) trace.Content {
	if value == nil {
		return trace.Content{State: trace.NotProduced}
	}
	skipped := trace.Content{State: trace.NotCaptured}
	if x.Capture == nil {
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
		data, err := MarshalSnapshot(v)
		if err != nil {
			return skipped
		}
		text = string(data)
	}
	out := x.Capture(ctx, trace.CaptureItem{Kind: kind, RunID: x.Trace.ID, RecordID: id, Text: text})
	if out.State != trace.Complete && out.State != trace.Redacted {
		return skipped
	}
	if out.Ref != "" {
		out.Text = ""
	}
	return out
}

// MarshalSnapshot captures malformed arguments as bytes, without changing the conversation or
// allowing a single invalid RawMessage to suppress the rest of the evidence.
func MarshalSnapshot(value any) ([]byte, error) {
	type call struct {
		model.ToolCall
		InvalidArguments *[]byte `json:",omitempty"`
	}
	calls := func(src []model.ToolCall) []call {
		if src == nil {
			return nil
		}
		out := make([]call, len(src))
		for i, original := range src {
			out[i].ToolCall = original
			if original.Arguments != nil && !json.Valid(original.Arguments) {
				raw := []byte(original.Arguments)
				out[i].InvalidArguments = &raw
				out[i].Arguments = nil
			}
		}
		return out
	}
	switch v := value.(type) {
	case model.Reply:
		return json.Marshal(struct {
			model.Reply
			Calls []call
		}{v, calls(v.Calls)})
	case model.Request:
		type message struct {
			model.Message
			Calls []call
		}
		messages := make([]message, len(v.Messages))
		for i, m := range v.Messages {
			messages[i] = message{m, calls(m.Calls)}
		}
		return json.Marshal(struct {
			model.Request
			Messages []message
		}{v, messages})
	default:
		return json.Marshal(value)
	}
}
