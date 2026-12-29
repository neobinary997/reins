package reins

import (
	"context"
	"errors"
	"fmt"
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
}

// Run executes up to 20 model decisions synchronously. Each decision includes all
// requested tools. An error after startup includes the partial result.
func (a *Agent) Run(ctx context.Context, input string) (Result, error) {
	return a.RunWith(ctx, input, RunOptions{})
}

// RunWith executes a task with per-run options. Exhausting the step budget is
// a controlled stop, reported by Trace.StopReason rather than a Go error.
func (a *Agent) RunWith(ctx context.Context, input string, opts RunOptions) (Result, error) {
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
	result := Result{
		Messages: []Message{{Role: RoleUser, Text: input}},
		Trace: trace.Run{
			Record:  trace.Record{ID: id, StartedAt: time.Now()},
			Version: 1, AgentID: a.id,
		},
	}
	for i := range opts.MaxSteps {
		number := i + 1
		if err := ctx.Err(); err != nil {
			return result.finish(trace.ContextCanceled, err)
		}
		req := Request{Messages: cloneMessages(result.Messages), Tools: cloneDefinitions(a.definitions)}
		if err := ctx.Err(); err != nil {
			return result.finish(trace.ContextCanceled, err)
		}
		step := trace.Step{
			Record: trace.Record{ID: fmt.Sprintf("%s/%d", id, number), StartedAt: time.Now()},
			RunID:  id, Number: number,
		}
		reply, reason, err := a.generate(ctx, req, &step)
		if err == nil {
			calls := cloneCalls(reply.Calls)
			result.Messages = append(result.Messages, Message{Role: RoleAssistant, Text: reply.Text, Calls: calls})
			if len(calls) == 0 {
				result.Output = reply.Text
			} else {
				reason, err = a.executeBatch(ctx, opts, calls, &step, &result)
			}
		}
		finishRecord(&step.Record, reason)
		result.Trace.Steps = append(result.Trace.Steps, step)
		if err != nil || len(reply.Calls) == 0 {
			return result.finish(reason, err)
		}
	}
	return result.finish(trace.StepLimit, nil)
}

func (a *Agent) generate(ctx context.Context, req Request, step *trace.Step) (Reply, trace.StopReason, error) {
	call := trace.ModelCall{
		Record: trace.Record{ID: step.ID + "/model", StartedAt: time.Now()},
		StepID: step.ID, Model: a.model.Name,
	}
	reply, err := a.model.Generate(ctx, req)
	call.Attempts = recordAttempts(call.ID, reply.Attempts)
	switch reply.FinishReason {
	case FinishStop, FinishToolCalls, FinishLength:
		call.FinishReason = reply.FinishReason
	}
	reason := trace.Completed
	switch {
	case ctx.Err() != nil:
		reason, err = trace.ContextCanceled, cancellationError(ctx, err)
	case err != nil:
		reason = trace.ModelError
	case !reply.valid():
		reason, err = trace.InvalidResponse, ErrInvalidResponse
	}
	finishRecord(&call.Record, reason)
	step.ModelCall = call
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
func (reply Reply) valid() bool {
	if len(reply.Calls) == 0 {
		return reply.FinishReason == FinishStop
	}
	if reply.FinishReason != FinishToolCalls {
		return false
	}
	seen := make(map[string]bool, len(reply.Calls))
	for _, call := range reply.Calls {
		if call.ID == "" || seen[call.ID] {
			return false
		}
		seen[call.ID] = true
	}
	return true
}

func (r *Result) finish(reason trace.StopReason, err error) (Result, error) {
	r.Trace.StopReason = reason
	finishRecord(&r.Trace.Record, reason)
	r.Usage = r.Trace.Summary().Usage
	return *r, err
}

func finishRecord(record *trace.Record, reason trace.StopReason) {
	record.EndedAt = time.Now()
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
