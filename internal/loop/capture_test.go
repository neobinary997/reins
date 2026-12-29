package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/internal/testutil"
	"github.com/neobinary997/reins/trace"
)

func TestCapturePolicy(t *testing.T) {
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if len(req.Messages) == 1 {
			req.Messages[0].Text = "changed"
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "a", Name: "read", Arguments: json.RawMessage(`{"file":"private"}`)}}}, nil
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: req.Messages[2].Result.Content}, nil
	}}
	tool := reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		return "private output", errors.New("private error")
	}}
	agent, err := reins.New(model, tool)
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.Run(context.Background(), "private input")
	if err != nil {
		t.Fatal(err)
	}
	testutil.AssertPrivate(t, result.Trace)
	step := result.Trace.Steps[0]
	call := step.ToolCalls[0]
	for _, item := range []trace.Content{result.Trace.Input, result.Trace.Output, step.ModelCall.Input, step.ModelCall.Reply, call.Arguments, call.Result, call.ErrorText} {
		if item.State != trace.NotCaptured {
			t.Fatalf("unexpected default: %+v", item)
		}
	}
	var capturedInput string
	opts := reins.RunOptions{Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
		if item.RecordID == "" || item.RunID == "" {
			t.Fatal("missing capture association")
		}
		switch item.Kind {
		case reins.ModelInput:
			if capturedInput == "" {
				capturedInput = item.Text
			}
			return trace.Content{State: trace.Redacted, Text: "filtered"}
		case reins.ToolOutput:
			return trace.Content{State: trace.Complete, Text: item.Text, Ref: "report/1"}
		case reins.ErrorText:
			if item.Text != "private error" {
				t.Fatalf("wrong error: %q", item.Text)
			}
			return trace.Content{State: trace.Redacted, Text: "hidden"}
		default:
			return trace.Content{Text: item.Text}
		}
	}}
	result, err = agent.RunWith(context.Background(), "private input", opts)
	if err != nil {
		t.Fatal(err)
	}
	step = result.Trace.Steps[0]
	call = step.ToolCalls[0]
	if !strings.Contains(capturedInput, "private input") || strings.Contains(capturedInput, "changed") ||
		step.ModelCall.Input != (trace.Content{State: trace.Redacted, Text: "filtered"}) ||
		call.Result != (trace.Content{State: trace.Complete, Ref: "report/1"}) || call.ErrorText.Text != "hidden" ||
		result.Output != "private output" || result.Trace.Output.State != trace.NotCaptured {
		t.Fatalf("unexpected capture: %+v", result)
	}
	testutil.AssertPrivate(t, result.Trace)
}

func TestCapturePartialFailure(t *testing.T) {
	failure := errors.New("private failure")
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		return reins.Reply{Attempts: []reins.Attempt{{Err: failure}}}, failure
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.RunWith(context.Background(), "input", reins.RunOptions{Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
		return trace.Content{State: trace.Complete, Text: item.Text}
	}})
	call := result.Trace.Steps[0].ModelCall
	if !errors.Is(err, failure) || result.Trace.Output.State != trace.NotProduced || call.Reply.State != trace.NotProduced ||
		call.ErrorText.Text != failure.Error() || call.Attempts[0].ErrorText.Text != failure.Error() || result.Trace.Input.Text != "input" {
		t.Fatalf("wrong failure capture: %+v", result.Trace)
	}
}

func TestCaptureMalformedArguments(t *testing.T) {
	bad := json.RawMessage("{")
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if len(req.Messages) == 1 {
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "1", Name: "read", Arguments: bad}}}, nil
		}
		if string(req.Messages[1].Calls[0].Arguments) != "{" || req.Messages[2].Result.ErrorKind != "invalid_arguments" {
			t.Fatal("changed the live conversation")
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: "done"}, nil
	}}
	agent, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		t.Fatal("executed invalid arguments")
		return "", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.RunWith(context.Background(), "input", reins.RunOptions{Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
		return trace.Content{State: trace.Complete, Text: item.Text}
	}})
	if err != nil {
		t.Fatal(err)
	}
	steps := result.Trace.Steps
	type call struct{ InvalidArguments []byte }
	var reply struct{ Calls []call }
	var request struct{ Messages []struct{ Calls []call } }
	if err := json.Unmarshal([]byte(steps[0].ModelCall.Reply.Text), &reply); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(steps[1].ModelCall.Input.Text), &request); err != nil {
		t.Fatal(err)
	}
	if string(reply.Calls[0].InvalidArguments) != "{" || string(request.Messages[1].Calls[0].InvalidArguments) != "{" {
		t.Fatal("missing original argument bytes")
	}
}
