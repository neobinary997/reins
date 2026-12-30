package reins_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
)

func TestContextWindowVersionComparison(t *testing.T) {
	const before, after = "// Example: a,b", "// Example: a,\"b,c\""
	const question = "Which examples appeared before and after the rewrite?"
	log := strings.Repeat("PASS TestParse\n", 1024)
	prior := reins.Turn{RunID: "rewrite", Messages: []reins.Message{
		{Role: reins.RoleUser, Text: "Rewrite parser.go and run tests"},
		{Role: reins.RoleAssistant, Calls: []reins.ToolCall{
			{ID: "read", Name: "read_file", Arguments: json.RawMessage(`{"path":"parser.go"}`)},
			{ID: "write", Name: "write_file", Arguments: json.RawMessage(`{"path":"parser.go"}`)},
			{ID: "test", Name: "run_tests", Arguments: json.RawMessage(`{}`)},
		}},
		{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "read", Content: before + "\npackage parser", Source: "tool"}},
		{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "write", Content: after + "\npackage parser", Source: "tool"}},
		{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "test", Content: log, Source: "tool"}},
		{Role: reins.RoleAssistant, Text: "Rewritten and tested."},
	}}
	// The application estimates serialized request bytes, independently of token usage.
	size := func(req reins.Request) int {
		data, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		return len(data)
	}
	const limit = 2048
	var received reins.Request
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		received = req
		old, current := "unknown", "unknown"
		for _, m := range req.Messages {
			if m.Result == nil || !strings.HasPrefix(m.Result.Content, "// Example:") {
				continue
			}
			line, _, _ := strings.Cut(m.Result.Content, "\n")
			switch m.Result.CallID {
			case "read":
				old = line
			case "write":
				current = line
			}
		}
		reported := int64(7)
		return reins.Reply{FinishReason: reins.FinishStop, Text: old + " -> " + current,
			Attempts: []reins.Attempt{{InputTokens: &reported}}}, nil
	}}
	agent, err := reins.New(model)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, old, answer string
	}{
		{"default", "", before + " -> " + after},
		{"discard", "[omitted]", "unknown -> " + after},
		{"summary", before, before + " -> " + after},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, err := agent.RestoreSession([]reins.Turn{prior})
			if err != nil {
				t.Fatal(err)
			}
			opts := reins.RunOptions{System: "Compare both versions."}
			var estimate int
			if tc.old != "" {
				opts.PrepareMessages = func(_ context.Context, req reins.Request) ([]reins.Message, error) {
					if size(req) > limit {
						for _, m := range req.Messages {
							if m.Result == nil {
								continue
							}
							switch m.Result.CallID {
							case "read":
								m.Result.Content = tc.old
							case "test":
								m.Result.Content = "[tests passed]"
							}
						}
					}
					estimate = size(req)
					return req.Messages, nil
				}
			}
			received = reins.Request{}
			got, err := session.RunWith(context.Background(), question, opts)
			if err != nil || got.Output != tc.answer {
				t.Fatalf("answer: %q, %v", got.Output, err)
			}
			history := session.History()
			if len(history) != 2 || !reflect.DeepEqual(history[0], prior) || history[1].Messages[0].Text != question {
				t.Fatal("changed committed messages")
			}
			if got.Usage.InputTokens != 7 || !got.Usage.InputComplete || got.Usage.OutputComplete {
				t.Fatalf("reported usage: %+v", got.Usage)
			}
			if tc.old == "" {
				if size(received) <= limit || !reflect.DeepEqual(received.Messages[:len(prior.Messages)], prior.Messages) {
					t.Fatal("default input lost history")
				}
			} else if estimate != size(received) || estimate > limit || received.Messages[4].Result.Content != "[tests passed]" {
				t.Fatalf("window estimate %d, actual bytes %d", estimate, size(received))
			}
		})
	}
}
