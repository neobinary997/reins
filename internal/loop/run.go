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

// Execute runs one registered tool.
type Execute func(context.Context, json.RawMessage) (string, error)

// Execution owns the mutable state of a single run. The model, tool registry
// and history are read-only. Only this run appends messages and trace records.
type Execution struct {
	Model       model.Model
	Definitions []model.ToolDefinition
	Tools       map[string]Execute

	MaxSteps    int
	History     []model.Message
	System      string
	CheckTool   func(context.Context, model.ToolCall) (bool, error)
	Observe     func(context.Context, trace.Event)
	OnTextDelta func(stepID, text string)
	Capture     func(context.Context, trace.CaptureItem) trace.Content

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
	x.emit(ctx, trace.RunStarted, "", x.Trace.Record, "", "")
	for i := range x.MaxSteps {
		number := i + 1
		if err := ctx.Err(); err != nil {
			return x.finish(ctx, trace.ContextCanceled, err)
		}
		messages := x.Messages
		if len(x.History) > 0 {
			messages = append(x.History, x.Messages...)
		}
		req := model.Request{Messages: messages, Tools: x.Definitions, System: x.System}
		step := trace.Step{
			Record: trace.Record{ID: fmt.Sprintf("%s/%d", id, number), StartedAt: time.Now(), Status: trace.Running},
			RunID:  id, Number: number,
		}
		x.emit(ctx, trace.StepStarted, step.ID, step.Record, "", "")
		reply, reason, err := x.generate(ctx, req, &step)
		if err == nil {
			calls := reply.Calls
			x.Messages = append(x.Messages, model.Message{Role: model.RoleAssistant, Text: reply.Text, Calls: calls})
			if len(calls) == 0 {
				x.Output = reply.Text
				x.Trace.Output = x.capture(ctx, id, trace.FinalOutput, reply.Text)
				if ctx.Err() != nil {
					reason, err = trace.ContextCanceled, ctx.Err()
				}
			} else {
				reason, err = x.executeBatch(ctx, calls, &step)
			}
		}
		finishRecord(&step.Record, reason)
		x.Trace.Steps = append(x.Trace.Steps, step)
		x.emit(ctx, trace.StepFinished, step.ID, step.Record, "", "")
		if err != nil || len(reply.Calls) == 0 {
			return x.finish(ctx, reason, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return x.finish(ctx, trace.ContextCanceled, err)
	}
	return x.finish(ctx, trace.StepLimit, nil)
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
	case trace.StepLimit:
		record.Status = trace.Stopped
	case trace.ContextCanceled:
		record.Status = trace.Canceled
		record.ErrorKind = string(reason)
	default:
		record.Status = trace.Failed
		record.ErrorKind = string(reason)
	}
}
