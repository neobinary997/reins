package reins

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/neobinary997/reins/trace"
)

// ToolDefinition describes a tool to the model. Parameters is an optional JSON schema.
type ToolDefinition struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// Tool pairs a model-visible definition with an application callback.
// Execute validates the arguments against its own requirements. Its returned
// content is visible to the model, including on failure. Raw errors are not.
type Tool struct {
	Definition ToolDefinition
	Execute    func(context.Context, json.RawMessage) (string, error)
}

func (a *Agent) register(tool Tool) error {
	def := tool.Definition
	if def.Name == "" || tool.Execute == nil {
		return fmt.Errorf("reins: tool name and Execute are required")
	}
	if _, exists := a.tools[def.Name]; exists {
		return fmt.Errorf("reins: duplicate tool %q", def.Name)
	}
	if def.Parameters != nil && !json.Valid(def.Parameters) {
		return fmt.Errorf("reins: invalid parameters JSON for tool %q", def.Name)
	}
	def.Parameters = slices.Clone(def.Parameters)
	tool.Definition = def
	a.definitions = append(a.definitions, def)
	a.tools[def.Name] = tool
	return nil
}

func cloneDefinitions(defs []ToolDefinition) []ToolDefinition {
	out := slices.Clone(defs)
	for i := range out {
		out[i].Parameters = slices.Clone(out[i].Parameters)
	}
	return out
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
}

func cloneCalls(calls []ToolCall) []ToolCall {
	out := slices.Clone(calls)
	for i := range out {
		out[i].Arguments = slices.Clone(out[i].Arguments)
	}
	return out
}

func cloneMessages(messages []Message) []Message {
	out := slices.Clone(messages)
	for i := range out {
		out[i].Calls = cloneCalls(out[i].Calls)
		if out[i].Result != nil {
			result := *out[i].Result
			out[i].Result = &result
		}
	}
	return out
}

func (a *Agent) execute(ctx context.Context, call ToolCall, step *trace.Step, index int) (ToolResult, trace.ToolCall) {
	record := trace.ToolCall{
		Record: trace.Record{ID: fmt.Sprintf("%s/tool/%d", step.ID, index+1)},
		StepID: step.ID, Name: call.Name, CallID: call.ID,
		RequestedAt: step.ModelCall.EndedAt, ResultSource: "loop",
	}
	result := ToolResult{CallID: call.ID}
	tool, found := a.tools[call.Name]
	switch {
	case ctx.Err() != nil:
		record.Status, result.ErrorKind = trace.Canceled, "not_executed"
	case !found:
		record.Status, result.ErrorKind = trace.Failed, "unknown_tool"
	case !json.Valid(call.Arguments):
		record.Status, result.ErrorKind = trace.Failed, "invalid_arguments"
	default:
		record.StartedAt = time.Now()
		record.ResultSource = "tool"
		content, err := tool.Execute(ctx, slices.Clone(call.Arguments))
		switch {
		case err == nil:
			record.Status, result.Content = trace.Succeeded, content
		case ctx.Err() != nil:
			record.Status, result.ErrorKind = trace.Canceled, "outcome_unknown"
			record.ResultSource = "loop"
		default:
			record.Status, result.ErrorKind = trace.Failed, "tool_error"
			result.Content = content
		}
	}
	record.ErrorKind = result.ErrorKind
	record.EndedAt = time.Now()
	return result, record
}
