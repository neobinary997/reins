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

// Keep every accepted request paired, including the tail of an interrupted batch.
func (a *Agent) executeBatch(ctx context.Context, opts RunOptions, calls []ToolCall, step *trace.Step, result *Result) (trace.StopReason, error) {
	var failure error
	for i, call := range calls {
		record := trace.ToolCall{
			Record: trace.Record{ID: fmt.Sprintf("%s/tool/%d", step.ID, i+1), Status: trace.Pending},
			StepID: step.ID, Name: call.Name, CallID: call.ID, RequestedAt: step.ModelCall.EndedAt, ResultSource: "loop",
		}
		value := ToolResult{CallID: call.ID}
		if failure != nil || ctx.Err() != nil {
			record.Status, record.ErrorKind = trace.Canceled, "not_executed"
		} else {
			value.Content, failure = a.execute(ctx, opts, call, &record)
		}
		value.ErrorKind = record.ErrorKind
		record.EndedAt = time.Now()
		step.ToolCalls = append(step.ToolCalls, record)
		result.Messages = append(result.Messages, Message{Role: RoleTool, Result: &value})
	}
	if ctx.Err() != nil {
		return trace.ContextCanceled, cancellationError(ctx, failure)
	}
	if failure != nil {
		return trace.CheckError, failure
	}
	return trace.Completed, nil
}

func (a *Agent) execute(ctx context.Context, opts RunOptions, call ToolCall, record *trace.ToolCall) (string, error) {
	tool, found := a.tools[call.Name]
	if !found {
		record.Status, record.ErrorKind = trace.Failed, "unknown_tool"
		return "", nil
	}
	if !json.Valid(call.Arguments) {
		record.Status, record.ErrorKind = trace.Failed, "invalid_arguments"
		return "", nil
	}
	if opts.CheckTool != nil && ctx.Err() == nil {
		snapshot := call
		snapshot.Arguments = slices.Clone(call.Arguments)
		allowed, err := opts.CheckTool(ctx, snapshot)
		switch {
		case ctx.Err() != nil:
			record.Status, record.ErrorKind = trace.Canceled, "not_executed"
			return "", err
		case err != nil:
			record.Status, record.ErrorKind = trace.Failed, "check_error"
			return "", err
		case !allowed:
			record.Status, record.ErrorKind = trace.Rejected, "rejected"
			return "", nil
		}
	}
	if ctx.Err() != nil {
		record.Status, record.ErrorKind = trace.Canceled, "not_executed"
		return "", nil
	}
	record.StartedAt = time.Now()
	record.ResultSource = "tool"
	content, err := tool.Execute(ctx, slices.Clone(call.Arguments))
	switch {
	case err == nil:
		record.Status = trace.Succeeded
	case ctx.Err() != nil:
		record.Status, record.ErrorKind = trace.Canceled, "outcome_unknown"
		record.ResultSource = "loop"
		return "", err
	default:
		record.Status, record.ErrorKind = trace.Failed, "tool_error"
	}
	return content, nil
}
