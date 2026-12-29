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
	// Source identifies the tool or the loop that supplied this result.
	Source string `json:",omitempty"`
	// InterruptedBy explains an unstarted call or an uncertain outcome.
	InterruptedBy trace.StopReason `json:",omitempty"`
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
func (x *execution) executeBatch(ctx context.Context, calls []ToolCall, step *trace.Step) (trace.StopReason, error) {
	var failure error
	step.ToolCalls = make([]trace.ToolCall, len(calls))
	for i, call := range calls {
		step.ToolCalls[i] = trace.ToolCall{
			Record: trace.Record{ID: fmt.Sprintf("%s/tool/%d", step.ID, i+1), Status: trace.Pending},
			StepID: step.ID, Name: call.Name, CallID: call.ID, RequestedAt: step.ModelCall.EndedAt, ResultSource: "loop",
		}
		record := &step.ToolCalls[i]
		record.ErrorText = trace.Content{State: trace.NotProduced}
		record.Arguments = x.capture(ctx, record.ID, ToolArguments, []byte(call.Arguments))
		x.emit(ctx, ToolRequested, step.ID, step.ToolCalls[i].Record, call.Name, call.ID)
	}
	for i, call := range calls {
		record := &step.ToolCalls[i]
		value := ToolResult{CallID: call.ID}
		if failure != nil || ctx.Err() != nil {
			record.Status, record.ErrorKind = trace.Canceled, "not_executed"
		} else {
			value.Content, failure = x.execute(ctx, call, record)
		}
		value.ErrorKind = record.ErrorKind
		value.Source = record.ResultSource
		if record.Status == trace.Canceled {
			value.InterruptedBy = trace.ContextCanceled
			if failure != nil && ctx.Err() == nil {
				value.InterruptedBy = trace.CheckError
			}
		}
		if record.EndedAt.IsZero() {
			record.EndedAt = time.Now()
		}
		record.Result = trace.Content{State: trace.NotProduced}
		if record.ResultSource == "tool" {
			record.Result = x.capture(ctx, record.ID, ToolOutput, value.Content)
		}
		x.result.Messages = append(x.result.Messages, Message{Role: RoleTool, Result: &value})
		x.emit(ctx, ToolFinished, step.ID, record.Record, call.Name, call.ID)
	}
	if ctx.Err() != nil {
		return trace.ContextCanceled, cancellationError(ctx, failure)
	}
	if failure != nil {
		return trace.CheckError, failure
	}
	return trace.Completed, nil
}

func (x *execution) execute(ctx context.Context, call ToolCall, record *trace.ToolCall) (string, error) {
	tool, found := x.agent.tools[call.Name]
	if !found {
		record.Status, record.ErrorKind = trace.Failed, "unknown_tool"
		return "", nil
	}
	if !json.Valid(call.Arguments) {
		record.Status, record.ErrorKind = trace.Failed, "invalid_arguments"
		return "", nil
	}
	if x.opts.CheckTool != nil && ctx.Err() == nil {
		snapshot := call
		snapshot.Arguments = slices.Clone(call.Arguments)
		allowed, err := x.opts.CheckTool(ctx, snapshot)
		record.ErrorText = x.capture(ctx, record.ID, ErrorText, err)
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
	if ctx.Err() == nil {
		record.Status = trace.Running
		x.emit(ctx, ToolStarting, record.StepID, record.Record, call.Name, call.ID)
	}
	if ctx.Err() != nil {
		record.Status, record.ErrorKind = trace.Canceled, "not_executed"
		return "", nil
	}
	record.StartedAt = time.Now()
	record.ResultSource = "tool"
	content, err := tool.Execute(ctx, slices.Clone(call.Arguments))
	record.EndedAt = time.Now()
	switch {
	case err == nil:
		record.Status = trace.Succeeded
	case ctx.Err() != nil:
		record.Status, record.ErrorKind = trace.Canceled, "outcome_unknown"
		record.ResultSource = "loop"
	default:
		record.Status, record.ErrorKind = trace.Failed, "tool_error"
	}
	record.ErrorText = x.capture(ctx, record.ID, ErrorText, err)
	if record.Status == trace.Canceled {
		return "", err
	}
	return content, nil
}
