package reins

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"time"

	"github.com/neobinary997/reins/trace"
)

// Role identifies the sender of a message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// Message is a conversation entry, separate from the content-free trace.
type Message struct {
	Role Role
	Text string
}

// Request is a snapshot of the conversation for one model decision.
type Request struct {
	Messages []Message
	Tools    []ToolDefinition
}

// FinishStop signals a complete answer.
const FinishStop = "stop"

// Reply is a structured model response. Adapters must explicitly signal completion.
type Reply struct {
	Text         string
	FinishReason string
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
}

// ErrInvalidResponse indicates that the model did not provide a usable reply.
var ErrInvalidResponse = errors.New("reins: invalid model response")

// Run executes a task synchronously. An error after startup includes the partial result.
func (a *Agent) Run(ctx context.Context, input string) (Result, error) {
	id, err := newID()
	if err != nil {
		return Result{}, err
	}
	result := Result{
		Messages: []Message{{Role: RoleUser, Text: input}},
		Trace: trace.Run{
			Record:  trace.Record{ID: id, StartedAt: time.Now()},
			Version: 1, AgentID: a.id,
		},
	}
	if err := ctx.Err(); err != nil {
		return result.finish(trace.ContextCanceled, err)
	}

	step := trace.Step{
		Record: trace.Record{ID: id + "/1", StartedAt: time.Now()},
		RunID:  id, Number: 1,
	}
	call := trace.ModelCall{
		Record: trace.Record{ID: step.ID + "/model", StartedAt: time.Now()},
		StepID: step.ID, Model: a.model.Name,
	}
	reply, err := a.model.Generate(ctx, Request{Messages: slices.Clone(result.Messages), Tools: cloneDefinitions(a.definitions)})
	reason := trace.Completed
	switch {
	case ctx.Err() != nil:
		reason, err = trace.ContextCanceled, ctx.Err()
	case err != nil:
		reason = trace.ModelError
	case reply.FinishReason != FinishStop:
		reason, err = trace.InvalidResponse, ErrInvalidResponse
	default:
		call.FinishReason = reply.FinishReason
		result.Output = reply.Text
		result.Messages = append(result.Messages, Message{Role: RoleAssistant, Text: reply.Text})
	}
	finishRecord(&call.Record, reason)
	step.ModelCall = call
	finishRecord(&step.Record, reason)
	result.Trace.Steps = append(result.Trace.Steps, step)
	return result.finish(reason, err)
}

func (r *Result) finish(reason trace.StopReason, err error) (Result, error) {
	r.Trace.StopReason = reason
	finishRecord(&r.Trace.Record, reason)
	return *r, err
}

func finishRecord(record *trace.Record, reason trace.StopReason) {
	record.EndedAt = time.Now()
	switch reason {
	case trace.Completed:
		record.Status = trace.Succeeded
	case trace.ContextCanceled:
		record.Status = trace.Canceled
		record.ErrorKind = string(reason)
	default:
		record.Status = trace.Failed
		record.ErrorKind = string(reason)
	}
}
