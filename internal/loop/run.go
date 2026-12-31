// Package loop executes one run against a caller-owned agent definition.
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/neobinary997/reins/model"
	"github.com/neobinary997/reins/trace"
)

// ErrInvalidResponse indicates that the model did not provide a usable reply.
var ErrInvalidResponse = errors.New("reins: invalid model response")

// ErrApprovalRequired asks the caller to persist a pending tool decision.
var ErrApprovalRequired = errors.New("reins: tool requires approval")

// Execute runs one registered tool.
type Execute func(context.Context, json.RawMessage) (string, error)

// Execution owns the mutable state of a single run. The model, tool registry
// and history are read-only. Only this run appends messages and trace records.
type Execution struct {
	Model       model.Model
	Definitions []model.ToolDefinition
	Tools       map[string]Execute

	MaxSteps        int
	History         []model.Message
	System          string
	CheckTool       func(context.Context, model.ToolCall) (bool, error)
	RejectionReason func(context.Context, model.ToolCall, bool) string
	Observe         func(context.Context, trace.Event)
	OnTextDelta     func(stepID, text string)
	Capture         func(context.Context, trace.CaptureItem) trace.Content

	Save            func(context.Context) error
	PauseAfterStep  bool
	ToolParallelism int
	ParallelTools   []string
	PrepareMessages func(context.Context, model.Request) ([]model.Message, error)
	DecisionHint    func(context.Context, model.DecisionInput) string
	TakeSteering    func(context.Context) ([]model.Message, error)
	ToolContext     func(context.Context, string, model.ToolCall) (context.Context, func())

	Trace    trace.Run
	Messages []model.Message
	Output   string
}

// Run populates the trace and new messages, including on failure.
func (x *Execution) Run(ctx context.Context, input string) error {
	id := x.Trace.ID
	x.Messages = []model.Message{{Role: model.RoleUser, Text: input}}
	x.Trace.Input = x.capture(ctx, id, trace.TaskInput, input)
	x.Trace.Output = trace.Content{State: trace.NotProduced}
	x.Trace.ErrorText = trace.Content{State: trace.NotProduced}
	x.emit(ctx, trace.RunStarted, "", x.Trace.Record, "", "")
	return x.advance(ctx, nil, false)
}

// CancelPaused terminates a claimed checkpoint without a new model decision
// or a tool policy callback. Completed steps have already emitted their end.
func (x *Execution) CancelPaused(ctx context.Context) error {
	step := &x.Trace.Steps[len(x.Trace.Steps)-1]
	x.Trace.Status = trace.Running
	x.emit(ctx, trace.RunResumed, step.ID, x.Trace.Record, "", "")
	if x.Trace.StopReason == trace.AwaitingApproval {
		x.Trace.StopReason = ""
		for i := range step.ToolCalls {
			record := &step.ToolCalls[i]
			if record.Status == trace.Pending {
				record.Status, record.ErrorKind, record.Approval = trace.Canceled, "not_executed", ""
				x.finishTool(ctx, record, model.ToolResult{CallID: record.CallID}, trace.ContextCanceled)
			}
		}
		finishRecord(&step.Record, trace.ContextCanceled)
		x.emit(ctx, trace.StepFinished, step.ID, step.Record, "", "")
	}
	return x.finish(ctx, trace.ContextCanceled, nil)
}

// Resume continues a validated and exclusively claimed run. A pending batch
// must still be paired if cancellation wins immediately after the claim.
func (x *Execution) Resume(ctx context.Context, approve bool) error {
	last := len(x.Trace.Steps) - 1
	step := x.Trace.Steps[last]
	x.Trace.Status = trace.Running
	x.emit(ctx, trace.RunResumed, step.ID, x.Trace.Record, "", "")
	reason := x.Trace.StopReason
	x.Trace.StopReason = ""
	if reason == trace.AwaitingApproval {
		x.Trace.Steps = x.Trace.Steps[:last]
		step.Status = trace.Running
		return x.advance(ctx, &step, approve)
	}
	return x.advance(ctx, nil, false)
}

func (x *Execution) advance(ctx context.Context, pending *trace.Step, approve bool) error {
	for len(x.Trace.Steps) < x.MaxSteps {
		var step trace.Step
		var reason trace.StopReason
		var err error
		if pending != nil {
			step, pending = *pending, nil
			start := 0
			for step.ToolCalls[start].Status != trace.Pending {
				start++
			}
			calls := x.Messages[len(x.Messages)-1-start].Calls
			reason, err = x.dispatch(ctx, calls, &step, start, &approve)
		} else {
			if err := ctx.Err(); err != nil {
				return x.finish(ctx, trace.ContextCanceled, err)
			}
			req, errPrepare := x.prepareRequest(ctx)
			if ctx.Err() != nil {
				return x.finish(ctx, trace.ContextCanceled, cancellationError(ctx, errPrepare))
			}
			if errPrepare != nil {
				return x.finish(ctx, trace.PreparationError, errPrepare)
			}
			number := len(x.Trace.Steps) + 1
			step = trace.Step{
				Record: trace.Record{ID: fmt.Sprintf("%s/%d", x.Trace.ID, number), StartedAt: time.Now(), Status: trace.Running},
				RunID:  x.Trace.ID, Number: number,
			}
			x.emit(ctx, trace.StepStarted, step.ID, step.Record, "", "")
			reason, err = x.decide(ctx, &step, req)
		}
		if reason == trace.AwaitingApproval {
			return nil
		}
		finishRecord(&step.Record, reason)
		x.Trace.Steps = append(x.Trace.Steps, step)
		x.emit(ctx, trace.StepFinished, step.ID, step.Record, "", "")
		if err != nil || len(step.ToolCalls) == 0 {
			return x.finish(ctx, reason, err)
		}
		if len(x.Trace.Steps) == x.MaxSteps {
			break
		}
		if err := ctx.Err(); err != nil {
			return x.finish(ctx, trace.ContextCanceled, err)
		}
		if stop := TokenStop(x.Trace); stop != "" {
			return x.finish(ctx, stop, nil)
		}
		if x.PauseAfterStep {
			if err := x.pause(ctx, nil); err != nil {
				if ctx.Err() != nil {
					return x.finish(ctx, trace.ContextCanceled, cancellationError(ctx, err))
				}
				return x.finish(ctx, trace.CheckpointError, err)
			}
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		return x.finish(ctx, trace.ContextCanceled, err)
	}
	return x.finish(ctx, trace.StepLimit, nil)
}

// TokenStop checks eligibility for a new decision after a completed batch.
// The trace includes pre-pause attempts exactly once, even after a restart.
func TokenStop(run trace.Run) trace.StopReason {
	if run.MaxTokens <= 0 {
		return ""
	}
	u := run.Summary().Usage
	if u.InputTokens >= run.MaxTokens-u.OutputTokens {
		return trace.TokenLimit
	}
	if !u.InputComplete || !u.OutputComplete {
		return trace.UsageUnknown
	}
	return ""
}

func (x *Execution) prepareRequest(ctx context.Context) (model.Request, error) {
	messages := x.Messages
	if len(x.History) > 0 {
		messages = append(x.History, x.Messages...)
	}
	req := model.Request{Messages: messages, Tools: x.Definitions, System: x.System}
	if x.PrepareMessages != nil {
		prepared, err := x.PrepareMessages(ctx, CloneRequest(req))
		if err != nil {
			return model.Request{}, err
		}
		req.Messages = CloneMessages(prepared)
		if err := ValidateHistory(req.Messages); err != nil {
			return model.Request{}, err
		}
	}
	if x.DecisionHint != nil && len(x.Trace.Steps) > 0 && ctx.Err() == nil {
		hint := x.DecisionHint(ctx, model.DecisionInput{
			RunID: x.Trace.ID, Messages: CloneMessages(x.Messages),
			RemainingSteps: x.MaxSteps - len(x.Trace.Steps),
		})
		if hint != "" {
			if req.System != "" {
				req.System += "\n\n"
			}
			req.System += hint
		}
	}
	return req, nil
}

func (x *Execution) decide(ctx context.Context, step *trace.Step, req model.Request) (trace.StopReason, error) {
	reply, reason, err := x.generate(ctx, req, step)
	if err != nil {
		return reason, err
	}
	x.Messages = append(x.Messages, model.Message{Role: model.RoleAssistant, Text: reply.Text, Calls: reply.Calls})
	if len(reply.Calls) > 0 {
		return x.executeBatch(ctx, reply.Calls, step)
	}
	x.Output = reply.Text
	x.Trace.Output = x.capture(ctx, x.Trace.ID, trace.FinalOutput, reply.Text)
	if ctx.Err() != nil {
		return trace.ContextCanceled, ctx.Err()
	}
	return trace.Completed, nil
}

// A save is the commit point. Only publish a pause after persistence succeeds.
// On failure restore the in-flight records so the normal error path can pair them.
func (x *Execution) pause(ctx context.Context, pending *trace.Step) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	x.Trace.Status, x.Trace.StopReason = trace.Paused, trace.StepPaused
	if pending != nil {
		pending.Status = trace.Paused
		pending.ErrorText = trace.Content{State: trace.NotProduced}
		x.Trace.StopReason = trace.AwaitingApproval
		x.Trace.Steps = append(x.Trace.Steps, *pending)
	}
	if err := x.Save(ctx); err != nil {
		if pending != nil {
			x.Trace.Steps = x.Trace.Steps[:len(x.Trace.Steps)-1]
			pending.Status = trace.Running
		}
		x.Trace.Status, x.Trace.StopReason = trace.Running, ""
		return err
	}
	step := x.Trace.Steps[len(x.Trace.Steps)-1]
	x.emit(ctx, trace.RunPaused, step.ID, x.Trace.Record, "", "")
	return nil
}

func cancellationError(ctx context.Context, err error) error {
	if err == nil {
		return ctx.Err()
	}
	if errors.Is(err, ctx.Err()) {
		return err
	}
	return errors.Join(ctx.Err(), err)
}

func (x *Execution) finish(ctx context.Context, reason trace.StopReason, err error) error {
	x.Trace.StopReason = reason
	finishRecord(&x.Trace.Record, reason)
	x.emit(ctx, trace.RunFinished, "", x.Trace.Record, "", "")
	return err
}

func finishRecord(record *trace.Record, reason trace.StopReason) {
	record.EndedAt = time.Now()
	record.ErrorText = trace.Content{State: trace.NotProduced}
	switch reason {
	case trace.Completed:
		record.Status = trace.Succeeded
	case trace.StepLimit, trace.TokenLimit, trace.UsageUnknown:
		record.Status = trace.Stopped
	case trace.ContextCanceled:
		record.Status = trace.Canceled
		record.ErrorKind = string(reason)
	default:
		record.Status = trace.Failed
		record.ErrorKind = string(reason)
	}
}
