package reins

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/neobinary997/reins/trace"
)

const defaultMaxSteps = 20

// RunOptions configures one invocation without changing the agent.
type RunOptions struct {
	// MaxSteps limits model decisions. Zero selects the default of 20.
	MaxSteps int
	// CheckTool receives an isolated request before execution. False denies
	// the call. A non-nil error stops the run without executing the call.
	CheckTool func(context.Context, ToolCall) (bool, error)
	// Observe receives events synchronously in run order, even during shutdown.
	Observe func(context.Context, Event)
	// Capture is trusted with raw content. Return a zero Content to omit an
	// item. By default no raw content is collected.
	Capture func(context.Context, CaptureItem) trace.Content
	// Metadata is copied verbatim into the run. Use only non-sensitive labels.
	Metadata map[string]string
	// System supplies the instructions for every model request in this run.
	System string
	// History supplies previous messages for a direct Agent.RunWith call.
	// Result.Messages contains only the new messages. Sessions manage their own history.
	History []Message
}

type execution struct {
	agent  *Agent
	opts   RunOptions
	result Result
}

// Run executes up to 20 model decisions synchronously. Each decision includes all
// requested tools. An error after startup includes the partial result.
func (a *Agent) Run(ctx context.Context, input string) (Result, error) {
	return a.RunWith(ctx, input, RunOptions{})
}

// RunWith executes a task with per-run options. Exhausting the step budget is
// a controlled stop, reported by Trace.StopReason rather than a Go error.
func (a *Agent) RunWith(ctx context.Context, input string, opts RunOptions) (Result, error) {
	opts.History = cloneMessages(opts.History)
	if err := validateHistory(opts.History); err != nil {
		return Result{}, err
	}
	return a.run(ctx, input, opts)
}

func (a *Agent) run(ctx context.Context, input string, opts RunOptions) (Result, error) {
	if opts.MaxSteps < 0 {
		return Result{}, errors.New("reins: MaxSteps must not be negative")
	}
	if opts.MaxSteps == 0 {
		opts.MaxSteps = defaultMaxSteps
	}
	id, err := newID()
	if err != nil {
		return Result{}, err
	}
	x := execution{agent: a, opts: opts}
	x.result = Result{
		Messages: []Message{{Role: RoleUser, Text: input}},
		Trace: trace.Run{
			Record:  trace.Record{ID: id, StartedAt: time.Now(), Status: trace.Running},
			Version: 1, AgentID: a.id,
			Metadata: maps.Clone(opts.Metadata),
		},
	}
	result := &x.result
	result.Trace.Input = x.capture(ctx, id, TaskInput, input)
	result.Trace.Output = trace.Content{State: trace.NotProduced}
	x.emit(ctx, RunStarted, "", result.Trace.Record, "", "")
	for i := range opts.MaxSteps {
		number := i + 1
		if err := ctx.Err(); err != nil {
			return x.finish(ctx, trace.ContextCanceled, err)
		}
		messages := result.Messages
		if len(opts.History) > 0 {
			messages = append(opts.History, result.Messages...)
		}
		req := Request{Messages: messages, Tools: a.definitions, System: opts.System}
		step := trace.Step{
			Record: trace.Record{ID: fmt.Sprintf("%s/%d", id, number), StartedAt: time.Now(), Status: trace.Running},
			RunID:  id, Number: number,
		}
		x.emit(ctx, StepStarted, step.ID, step.Record, "", "")
		reply, reason, err := x.generate(ctx, req, &step)
		if err == nil {
			calls := reply.Calls
			result.Messages = append(result.Messages, Message{Role: RoleAssistant, Text: reply.Text, Calls: calls})
			if len(calls) == 0 {
				result.Output = reply.Text
				result.Trace.Output = x.capture(ctx, id, FinalOutput, reply.Text)
				if ctx.Err() != nil {
					reason, err = trace.ContextCanceled, ctx.Err()
				}
			} else {
				reason, err = x.executeBatch(ctx, calls, &step)
			}
		}
		finishRecord(&step.Record, reason)
		result.Trace.Steps = append(result.Trace.Steps, step)
		x.emit(ctx, StepFinished, step.ID, step.Record, "", "")
		if err != nil || len(reply.Calls) == 0 {
			return x.finish(ctx, reason, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return x.finish(ctx, trace.ContextCanceled, err)
	}
	return x.finish(ctx, trace.StepLimit, nil)
}

func (x *execution) generate(ctx context.Context, req Request, step *trace.Step) (Reply, trace.StopReason, error) {
	if err := ctx.Err(); err != nil {
		return Reply{}, trace.ContextCanceled, err
	}
	call := trace.ModelCall{
		Record: trace.Record{ID: step.ID + "/model", Status: trace.Pending},
		StepID: step.ID, Model: x.agent.model.Name,
		Input: trace.Content{State: trace.NotProduced}, Reply: trace.Content{State: trace.NotProduced},
	}
	snapshot := Request{Messages: cloneMessages(req.Messages), Tools: cloneDefinitions(req.Tools), System: req.System}
	x.emit(ctx, ModelStarting, step.ID, call.Record, call.Model, "")
	if err := ctx.Err(); err != nil {
		finishRecord(&call.Record, trace.ContextCanceled)
		step.ModelCall = call
		x.emit(ctx, ModelFinished, step.ID, call.Record, call.Model, "")
		return Reply{}, trace.ContextCanceled, err
	}
	call.StartedAt = time.Now()
	reply, err := x.agent.model.Generate(ctx, snapshot)
	// Take ownership before capture or event callbacks can reuse adapter buffers.
	reply.Calls = cloneCalls(reply.Calls)
	modelErr := err
	call.Attempts = recordAttempts(call.ID, reply.Attempts)
	switch reply.FinishReason {
	case FinishStop, FinishToolCalls, FinishLength:
		call.FinishReason = reply.FinishReason
	}
	reason := trace.Completed
	// A complete reply can arrive concurrently with cancellation. Accept it
	// before stopping so its tool requests can be paired without dispatch.
	accepted := err == nil && validReply(reply)
	switch {
	case !accepted && ctx.Err() != nil:
		reason, err = trace.ContextCanceled, cancellationError(ctx, err)
	case err != nil:
		reason = trace.ModelError
	case !accepted:
		reason, err = trace.InvalidResponse, ErrInvalidResponse
	}
	finishRecord(&call.Record, reason)
	call.Input = x.capture(ctx, call.ID, ModelInput, req)
	if modelErr == nil || reply.FinishReason != "" || reply.Text != "" || len(reply.Calls) > 0 {
		call.Reply = x.capture(ctx, call.ID, ModelReply, reply)
	}
	call.ErrorText = x.capture(ctx, call.ID, ErrorText, modelErr)
	for i, report := range reply.Attempts {
		attempt := &call.Attempts[i]
		attempt.ErrorText = x.capture(ctx, attempt.ID, ErrorText, report.Err)
	}
	step.ModelCall = call
	for _, attempt := range call.Attempts {
		x.emit(ctx, AttemptReported, step.ID, attempt.Record, attempt.Model, "")
	}
	x.emit(ctx, ModelFinished, step.ID, call.Record, call.Model, "")
	return reply, reason, err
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

// Validate the whole batch before any tool can produce side effects.
func validReply(reply Reply) bool {
	if len(reply.Calls) == 0 {
		return reply.FinishReason == FinishStop
	}
	if reply.FinishReason != FinishToolCalls {
		return false
	}
	_, ok := callIDs(reply.Calls)
	return ok
}

func (x *execution) finish(ctx context.Context, reason trace.StopReason, err error) (Result, error) {
	r := &x.result
	r.Trace.StopReason = reason
	finishRecord(&r.Trace.Record, reason)
	r.Usage = r.Trace.Summary().Usage
	x.emit(ctx, RunFinished, "", r.Trace.Record, "", "")
	return *r, err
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
