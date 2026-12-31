// Package model defines the messages and callbacks shared by adapters and the agent loop.
package model

import (
	"context"
	"time"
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

// DecisionInput describes the next eligible decision after a tool batch.
// Messages is a private copy of this run's unprepared messages, excluding
// prior turns and pending steering. RemainingSteps includes this decision.
type DecisionInput struct {
	RunID          string
	Messages       []Message
	RemainingSteps int
}

// Request is a snapshot of the conversation for one model decision.
type Request struct {
	Messages []Message
	Tools    []ToolDefinition
	// System accompanies each decision without becoming a history entry.
	System string
	// OnTextDelta requests incremental assistant text when non-nil. Call it
	// synchronously, in order, only during Generate. Always return the full
	// reply on success. Do not stream tool arguments or retry after emitting.
	OnTextDelta func(string) `json:"-"`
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

// Attempt describes one provider request in chronological order. Adapters
// supply the actual times and identifiers, leaving unobserved values unset.
// Nil token counts mean unknown. Err describes this attempt, not the whole call.
type Attempt struct {
	Provider     string
	Model        string
	StartedAt    time.Time
	EndedAt      time.Time
	InputTokens  *int64
	OutputTokens *int64
	Err          error
}
