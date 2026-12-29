package reins

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"

	"github.com/neobinary997/reins/trace"
)

// Role identifies the sender of a message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is a conversation entry, separate from the content-free trace.
type Message struct {
	Role   Role
	Text   string
	Calls  []ToolCall
	Result *ToolResult
}

// Request is a snapshot of the conversation for one model decision.
type Request struct {
	Messages []Message
	Tools    []ToolDefinition
	// System accompanies each decision without becoming a history entry.
	System string
}

// Model adapters normalize provider finish reasons to these values.
const (
	FinishStop      = "stop"
	FinishToolCalls = "tool_calls"
	FinishLength    = "length"
)

// Reply is a structured model response. Adapters must explicitly signal completion.
type Reply struct {
	Text         string
	Calls        []ToolCall
	FinishReason string
	// Attempts lists requests observed by the adapter, even when Generate fails.
	Attempts []Attempt `json:"-"`
}

// Model describes an application-provided model adapter.
type Model struct {
	Name     string
	Generate func(context.Context, Request) (Reply, error)
}

// Agent holds a reusable definition. Each Run owns its conversation and trace.
type Agent struct {
	id          string
	model       Model
	definitions []ToolDefinition
	tools       map[string]Tool
}

// New validates the agent definition.
func New(model Model, tools ...Tool) (*Agent, error) {
	if model.Name == "" || model.Generate == nil {
		return nil, errors.New("reins: model name and Generate are required")
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	a := &Agent{id: id, model: model, tools: make(map[string]Tool, len(tools))}
	for _, tool := range tools {
		if err := a.register(tool); err != nil {
			return nil, err
		}
	}
	return a, nil
}

func newID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

// Result contains the available output, new conversation entries and execution facts.
type Result struct {
	Output   string
	Messages []Message
	Trace    trace.Run
	Usage    trace.Usage
}

// ErrInvalidResponse indicates that the model did not provide a usable reply.
var ErrInvalidResponse = errors.New("reins: invalid model response")
