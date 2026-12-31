package loop

import (
	"context"
	"time"

	"github.com/neobinary997/reins/model"
	"github.com/neobinary997/reins/trace"
)

func (x *Execution) generate(ctx context.Context, req model.Request, step *trace.Step) (model.Reply, trace.StopReason, error) {
	if err := ctx.Err(); err != nil {
		return model.Reply{}, trace.ContextCanceled, err
	}
	call := trace.ModelCall{
		Record: trace.Record{ID: step.ID + "/model", Status: trace.Pending},
		StepID: step.ID, Model: x.Model.Name,
		Input: trace.Content{State: trace.NotProduced}, Reply: trace.Content{State: trace.NotProduced},
	}
	snapshot := CloneRequest(req)
	x.emit(ctx, trace.ModelStarting, step.ID, call.Record, call.Model, "")
	// Claim queued input only at dispatch, after the last cancelable hook.
	err := ctx.Err()
	if err == nil && step.Number > 1 && x.TakeSteering != nil {
		var extra []model.Message
		extra, err = x.TakeSteering(ctx)
		if len(extra) > 0 {
			// The hint was computed before this new user instruction.
			req.System, snapshot.System = x.System, x.System
		}
		x.Messages = append(x.Messages, extra...)
		req.Messages = append(req.Messages, extra...)
		snapshot.Messages = append(snapshot.Messages, extra...)
	}
	if err != nil {
		finishRecord(&call.Record, trace.ContextCanceled)
		step.ModelCall = call
		x.emit(ctx, trace.ModelFinished, step.ID, call.Record, call.Model, "")
		return model.Reply{}, trace.ContextCanceled, err
	}
	emit := x.OnTextDelta
	sent := false
	if emit != nil {
		stepID := step.ID
		snapshot.OnTextDelta = func(text string) {
			if emit != nil && text != "" && ctx.Err() == nil {
				sent = true
				emit(stepID, text)
			}
		}
	}
	call.StartedAt = time.Now()
	reply, err := x.Model.Generate(ctx, snapshot)
	emit = nil // A retained request must not publish into a later step.
	// Take ownership before capture or event callbacks can reuse adapter buffers.
	reply.Calls = cloneCalls(reply.Calls)
	var failures []error
	call.Attempts, failures = recordAttempts(call.ID, reply.Attempts)
	var modelErr any = err
	if err != nil && x.Capture != nil {
		modelErr = err.Error()
	}
	var attemptErrors []string
	if failures != nil && x.Capture != nil {
		attemptErrors = make([]string, len(failures))
		for i, failure := range failures {
			if failure != nil {
				attemptErrors[i] = failure.Error()
			}
		}
	}
	switch reply.FinishReason {
	case model.FinishStop, model.FinishToolCalls, model.FinishLength:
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
	if accepted && !sent && x.OnTextDelta != nil && reply.Text != "" && ctx.Err() == nil {
		x.OnTextDelta(step.ID, reply.Text)
	}
	call.Input = x.capture(ctx, call.ID, trace.ModelInput, req)
	if modelErr == nil || reply.FinishReason != "" || reply.Text != "" || len(reply.Calls) > 0 {
		call.Reply = x.capture(ctx, call.ID, trace.ModelReply, reply)
	}
	call.ErrorText = x.capture(ctx, call.ID, trace.ErrorText, modelErr)
	for i, text := range attemptErrors {
		attempt := &call.Attempts[i]
		if attempt.ErrorKind != "" {
			attempt.ErrorText = x.capture(ctx, attempt.ID, trace.ErrorText, text)
		}
	}
	step.ModelCall = call
	for _, attempt := range call.Attempts {
		x.emit(ctx, trace.AttemptReported, step.ID, attempt.Record, attempt.Model, "")
	}
	x.emit(ctx, trace.ModelFinished, step.ID, call.Record, call.Model, "")
	return reply, reason, err
}

// Validate the whole batch before any tool can produce side effects.
func validReply(reply model.Reply) bool {
	if len(reply.Calls) == 0 {
		return reply.FinishReason == model.FinishStop
	}
	if reply.FinishReason != model.FinishToolCalls {
		return false
	}
	_, ok := callIDs(reply.Calls)
	return ok
}
