package window_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/window"
)

func ExamplePolicy() {
	policy := window.Policy{
		Limit: 4096, Reserve: 512, Strict: true,
		Tools: map[string]window.Reducer{
			"log": window.Excerpt(1, func(line string) bool { return strings.Contains(line, "ERROR") }),
		},
	}
	opts := reins.RunOptions{PrepareMessages: policy.Prepare}
	messages, err := opts.PrepareMessages(context.Background(), sampleRequest())
	if err != nil {
		panic(err)
	}
	fmt.Print(messages[2].Result.Content)
	// Output:
	// start
	// [... omitted ...]
	// ERROR at 42
	// [... omitted ...]
	// end
}

func sampleRequest() reins.Request {
	return reins.Request{System: "policy", Tools: []reins.ToolDefinition{{Name: "log", Parameters: json.RawMessage(`{"type":"object"}`)}}, Messages: []reins.Message{
		{Role: reins.RoleUser, Text: "keep the old API"},
		{Role: reins.RoleAssistant, Calls: []reins.ToolCall{{ID: "a", Name: "log", Arguments: json.RawMessage("{}")}}},
		{Role: reins.RoleTool, Result: &reins.ToolResult{Source: "tool", CallID: "a", Content: "start\n" + strings.Repeat("noise\n", 400) + "ERROR at 42\n" + strings.Repeat("noise\n", 400) + "end\n"}},
		{Role: reins.RoleUser, Text: "tests only"},
		{Role: reins.RoleAssistant, Calls: []reins.ToolCall{{ID: "a", Name: "log", Arguments: json.RawMessage("{}")}}},
		{Role: reins.RoleTool, Result: &reins.ToolResult{Source: "tool", CallID: "a", Content: "recent"}},
	}}
}

func TestPolicyBoundaries(t *testing.T) {
	ctx := context.Background()
	req := sampleRequest()
	b, _ := json.Marshal(req)
	var report window.Report
	calls := 0
	policy := window.Policy{Limit: len(b) + 1, Reserve: 1, Strict: true, Observe: func(r window.Report) { report = r },
		Tools: map[string]window.Reducer{"log": func(_ context.Context, r window.Result) (string, error) {
			calls++
			if r.Index != 2 || r.Call.ID != "a" || r.Content != req.Messages[2].Result.Content {
				t.Fatal("wrong source")
			}
			r.Call.Arguments[0] = '!'
			return "summary", nil
		}}}
	got, err := policy.Prepare(ctx, req)
	if err != nil || !reflect.DeepEqual(got, req.Messages) || calls != 0 || report.BeforeBytes != len(b) || report.After != report.Target {
		t.Fatalf("at target: %+v %v", report, err)
	}
	policy.Limit = 21
	policy.Estimate = func(_ context.Context, r reins.Request) (int, error) {
		if r.System != "policy" || string(r.Tools[0].Parameters) != `{"type":"object"}` || r.OnTextDelta != nil || r.Messages[3].Text != "tests only" {
			t.Fatal("estimate input")
		}
		r.Tools[0].Parameters[0] = '!'
		r.Messages[3].Text = "corrupt"
		if r.Messages[2].Result.Content == "summary" {
			return 20, nil
		}
		r.Messages[2].Result.Content = "corrupt"
		return 21, nil
	}
	got, err = policy.Prepare(ctx, req)
	want := sampleRequest()
	want.Messages[2].Result.Content = "summary"
	after, _ := json.Marshal(want)
	if err != nil || calls != 1 || !reflect.DeepEqual(got, want.Messages) || !reflect.DeepEqual(req, sampleRequest()) ||
		report != (window.Report{BeforeBytes: len(b), AfterBytes: len(after), Before: 21, After: 20, Target: 20, Changed: 1}) {
		t.Fatalf("replacement: %+v %v", report, err)
	}
}

func TestPolicyEligibility(t *testing.T) {
	req := sampleRequest()
	req.Messages[1].Calls = append(req.Messages[1].Calls,
		reins.ToolCall{ID: "b", Name: "write"}, reins.ToolCall{ID: "c", Name: "log"}, reins.ToolCall{ID: "d", Name: "log"}, reins.ToolCall{ID: "e", Name: "log"})
	extra := []reins.Message{}
	for _, r := range []reins.ToolResult{
		{CallID: "e", Source: "tool", InterruptedBy: "context_canceled"},
		{CallID: "d", Source: "loop", ErrorKind: "denied"},
		{CallID: "c", Source: "tool", ErrorKind: "tool_error"},
		{CallID: "b", Source: "tool"},
	} {
		r.Content = "protected"
		extra = append(extra, reins.Message{Role: reins.RoleTool, Result: &r})
	}
	req.Messages = append(req.Messages[:2:2], append(extra, req.Messages[2:]...)...)
	req.Messages[1].Calls[1].Arguments = json.RawMessage("{")
	var report window.Report
	p := window.Policy{Limit: 1, Observe: func(r window.Report) { report = r }, Tools: map[string]window.Reducer{"log": func(_ context.Context, r window.Result) (string, error) {
		if r.Index != 6 {
			t.Fatalf("unexpected edit at %d", r.Index)
		}
		return "short", nil
	}}}
	got, err := p.Prepare(context.Background(), req)
	if err != nil || report.Changed != 1 || report.After <= report.Target || got[6].Result.Content != "short" {
		t.Fatalf("soft limit: %+v %v", report, err)
	}
	got[6].Result.Content = req.Messages[6].Result.Content
	if !reflect.DeepEqual(got, req.Messages) {
		t.Fatal("changed protected entries")
	}
	p.Strict = true
	if got, err := p.Prepare(context.Background(), req); got != nil || !errors.Is(err, window.ErrTooLarge) {
		t.Fatalf("strict: %v", err)
	}
}

func TestPolicyFailures(t *testing.T) {
	fail := errors.New("failed")
	for _, tc := range []struct {
		p    window.Policy
		want error
	}{
		{window.Policy{}, nil}, {window.Policy{Limit: 1, Reserve: 1}, nil}, {window.Policy{Limit: 1, Reserve: -1}, nil},
		{window.Policy{Limit: 1, Estimate: func(context.Context, reins.Request) (int, error) { return -1, nil }}, nil},
		{window.Policy{Limit: 1, Estimate: func(context.Context, reins.Request) (int, error) { return 0, fail }}, fail},
		{window.Policy{Limit: 1, Tools: map[string]window.Reducer{"log": func(context.Context, window.Result) (string, error) { return "", fail }}}, fail},
	} {
		if got, err := tc.p.Prepare(context.Background(), sampleRequest()); got != nil || err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
			t.Fatalf("unexpected %v", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := window.Policy{Limit: 1, Tools: map[string]window.Reducer{"log": func(context.Context, window.Result) (string, error) { cancel(); return "short", nil }}}
	if _, err := p.Prepare(ctx, sampleRequest()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	req := sampleRequest()
	req.Messages[2].Result.CallID = "bad"
	if _, err := p.Prepare(context.Background(), req); !errors.Is(err, reins.ErrInvalidHistory) {
		t.Fatal(err)
	}
}

func TestPolicyOrderAndRollback(t *testing.T) {
	req := sampleRequest()
	req.Messages = append(req.Messages, reins.Message{Role: reins.RoleUser, Text: "next"})
	req.Messages[5].Result.Content = strings.Repeat("second", 100)
	for _, rejectFirst := range []bool{false, true} {
		var tried []int
		p := window.Policy{Limit: 1, Strict: true, Tools: map[string]window.Reducer{
			"log": func(_ context.Context, r window.Result) (string, error) {
				tried = append(tried, r.Index)
				return "summary", nil
			},
		}, Estimate: func(_ context.Context, r reins.Request) (int, error) {
			if r.Messages[2].Result.Content == "summary" {
				if rejectFirst {
					return 3, nil
				}
				return 1, nil
			}
			if r.Messages[5].Result.Content == "summary" {
				return 1, nil
			}
			return 2, nil
		}}
		got, err := p.Prepare(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if rejectFirst {
			if !reflect.DeepEqual(tried, []int{2, 5}) || got[2].Result.Content != req.Messages[2].Result.Content || got[5].Result.Content != "summary" {
				t.Fatal("failed to roll back expensive replacement")
			}
		} else if !reflect.DeepEqual(tried, []int{2}) || got[5].Result.Content != req.Messages[5].Result.Content {
			t.Fatal("continued after reaching target")
		}
	}
}

func TestPolicyRetainedInput(t *testing.T) {
	for _, hook := range []string{"estimate", "observe"} {
		t.Run(hook, func(t *testing.T) {
			req := sampleRequest()
			mutate := func() {
				req.Messages[0].Text = strings.Repeat("too large", 4096)
				req.Messages[1].Calls[0].Arguments[0] = '!'
				req.Messages[2].Result.Content = "changed"
			}
			p := window.Policy{Limit: 8192, Strict: true}
			if hook == "estimate" {
				p.Estimate = func(_ context.Context, r reins.Request) (int, error) {
					mutate()
					b, err := json.Marshal(r)
					return len(b), err
				}
			} else {
				p.Observe = func(window.Report) { mutate() }
			}
			got, err := p.Prepare(context.Background(), req)
			if err != nil || !reflect.DeepEqual(got, sampleRequest().Messages) {
				t.Fatalf("callback changed measured messages: %v", err)
			}
		})
	}
}
