package model

import (
	"encoding/json"

	"github.com/neobinary997/reins/trace"
)

// ToolDefinition describes a tool to the model. Parameters is an optional JSON schema.
type ToolDefinition struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// ToolCall is a model request with a unique ID within its reply.
type ToolCall struct {
	ID        string
	Name      string
	Arguments json.RawMessage
}

// ToolResult pairs a response with its request. ErrorKind is empty on success.
type ToolResult struct {
	CallID    string
	Content   string
	ErrorKind string
	// Source identifies the tool or the loop that supplied this result.
	Source string `json:",omitempty"`
	// InterruptedBy explains an unstarted call or an uncertain outcome.
	InterruptedBy trace.StopReason `json:",omitempty"`
}
