package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/neobinary997/reins/model"
	"github.com/neobinary997/reins/trace"
)

// Keep every accepted request paired, including the tail of an interrupted batch.
func (x *Execution) executeBatch(ctx context.Context, calls []model.ToolCall, step *trace.Step) (trace.StopReason, error) {
	step.ToolCalls = make([]trace.ToolCall, len(calls))
	for i, call := range calls {
		step.ToolCalls[i] = trace.ToolCall{
			Record: trace.Record{ID: fmt.Sprintf("%s/tool/%d", step.ID, i+1), Status: trace.Pending},
			StepID: step.ID, Name: call.Name, CallID: call.ID, RequestedAt: step.ModelCall.EndedAt, ResultSource: "loop",
		}
		record := &step.ToolCalls[i]
		record.ErrorText = trace.Content{State: trace.NotProduced}
		record.Result = trace.Content{State: trace.NotProduced}
		record.Arguments = x.capture(ctx, record.ID, trace.ToolArguments, []byte(call.Arguments))
		x.emit(ctx, trace.ToolRequested, step.ID, step.ToolCalls[i].Record, call.Name, call.ID)
	}
	return x.dispatch(ctx, calls, step, 0, nil)
}

func (x *Execution) dispatch(ctx context.Context, calls []model.ToolCall, step *trace.Step, start int, decision *bool) (trace.StopReason, error) {
	// Once dispatch stops, callbacks cannot change why the remaining calls
	// were skipped. Late cancellation is still visible in the returned error.
	reason := trace.Completed
	var failure error
	for i := start; i < len(calls); i++ {
		call := calls[i]
		record := &step.ToolCalls[i]
		if decision != nil {
			record.Approval = "rejected"
			if *decision {
				record.Approval = "approved"
			}
		}
		value := model.ToolResult{CallID: call.ID}
		if reason == trace.Completed && ctx.Err() != nil {
			reason = trace.ContextCanceled
		}
		if reason != trace.Completed {
			record.Status, record.ErrorKind = trace.Canceled, "not_executed"
		} else {
			value.Content, failure = x.execute(ctx, call, record, decision)
			switch {
			case record.Status == trace.Pending && failure == ErrApprovalRequired:
				record.Approval = "pending"
				if failure = x.pause(ctx, step); failure == nil {
					return trace.AwaitingApproval, nil
				}
				record.Approval = ""
				reason, record.Status, record.ErrorKind = trace.CheckpointError, trace.Failed, "checkpoint_error"
				if ctx.Err() != nil {
					reason, record.Status, record.ErrorKind = trace.ContextCanceled, trace.Canceled, "not_executed"
				}
				record.ErrorText = x.capture(ctx, record.ID, trace.ErrorText, failure)
			case record.Status == trace.Canceled:
				reason = trace.ContextCanceled
			case failure != nil:
				reason = trace.CheckError
			}
		}
		if record.Status == trace.Rejected && x.RejectionReason != nil {
			call.Arguments = slices.Clone(call.Arguments)
			value.Content = x.RejectionReason(ctx, call, record.Approval == "rejected")
		}
		decision = nil // Never authorize the next request with this decision.
		x.finishTool(ctx, record, value, reason)
	}
	if ctx.Err() != nil {
		if reason == trace.Completed {
			reason = trace.ContextCanceled
		}
		failure = cancellationError(ctx, failure)
	}
	return reason, failure
}

func (x *Execution) execute(ctx context.Context, call model.ToolCall, record *trace.ToolCall, decision *bool) (string, error) {
	tool, found := x.Tools[call.Name]
	if !found {
		record.Status, record.ErrorKind = trace.Failed, "unknown_tool"
		return "", nil
	}
	if !json.Valid(call.Arguments) {
		record.Status, record.ErrorKind = trace.Failed, "invalid_arguments"
		return "", nil
	}
	if decision != nil && !*decision {
		record.Status, record.ErrorKind = trace.Rejected, "rejected"
		return "", nil
	}
	if x.CheckTool != nil && ctx.Err() == nil {
		snapshot := call
		snapshot.Arguments = slices.Clone(call.Arguments)
		allowed, err := x.CheckTool(ctx, snapshot)
		switch {
		case ctx.Err() != nil:
			record.Status, record.ErrorKind = trace.Canceled, "not_executed"
		case err == ErrApprovalRequired && x.Save != nil:
			// Even when approved, a new hard denial or check error wins.
			if decision == nil {
				return "", err
			}
		case err != nil:
			record.Status, record.ErrorKind = trace.Failed, "check_error"
		case !allowed:
			record.Status, record.ErrorKind = trace.Rejected, "rejected"
		}
		if record.Status != trace.Pending {
			record.ErrorText = x.capture(ctx, record.ID, trace.ErrorText, err)
			return "", err
		}
	}
	if ctx.Err() == nil {
		record.Status = trace.Running
		x.emit(ctx, trace.ToolStarting, record.StepID, record.Record, call.Name, call.ID)
	}
	if ctx.Err() != nil {
		record.Status, record.ErrorKind = trace.Canceled, "not_executed"
		return "", nil
	}
	record.StartedAt = time.Now()
	record.ResultSource = "tool"
	content, err := tool(ctx, slices.Clone(call.Arguments))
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
	record.ErrorText = x.capture(ctx, record.ID, trace.ErrorText, err)
	if record.Status == trace.Canceled {
		return "", err
	}
	return content, nil
}

func (x *Execution) finishTool(ctx context.Context, record *trace.ToolCall, value model.ToolResult, reason trace.StopReason) {
	value.ErrorKind = record.ErrorKind
	value.Source = record.ResultSource
	if record.Status == trace.Canceled {
		value.InterruptedBy = reason
	}
	if record.EndedAt.IsZero() {
		record.EndedAt = time.Now()
	}
	if record.ResultSource == "tool" {
		record.Result = x.capture(ctx, record.ID, trace.ToolOutput, value.Content)
	}
	x.Messages = append(x.Messages, model.Message{Role: model.RoleTool, Result: &value})
	x.emit(ctx, trace.ToolFinished, record.StepID, record.Record, record.Name, record.CallID)
}
