package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func TestOmitReplacedReads(t *testing.T) {
	const (
		parser  = `{"path":"parser.go"}`
		tests   = `{"path":"parser_test.go"}`
		source  = `{"content":"package csv"}`
		updated = "Updated parser.go"
	)
	large := strings.Repeat("é", 512) + "x"
	read := func(id, path string) reins.ToolCall {
		return reins.ToolCall{ID: id, Name: "read_file", Arguments: json.RawMessage(path)}
	}
	write := func(id, args string) reins.ToolCall {
		return reins.ToolCall{ID: id, Name: "write_file", Arguments: json.RawMessage(args)}
	}
	batch := func(calls ...reins.ToolCall) reins.Message {
		return reins.Message{Role: reins.RoleAssistant, Calls: calls}
	}
	result := func(id, content string) reins.Message {
		return reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: id, Content: content, Source: "tool"}}
	}
	check := func(t *testing.T, messages []reins.Message, omitted ...int) {
		t.Helper()
		want := make([]reins.Message, len(messages))
		for i, m := range messages {
			want[i] = m
			want[i].Calls = append([]reins.ToolCall(nil), m.Calls...)
			for j, call := range m.Calls {
				want[i].Calls[j].Arguments = slices.Clone(call.Arguments)
			}
			if m.Result != nil {
				cloned := *m.Result
				want[i].Result = &cloned
			}
		}
		for _, i := range omitted {
			want[i].Result.Content = "[omitted]"
		}
		if n := omitReplacedReads(messages); n != len(omitted) {
			t.Errorf("omitted %d results, want %d", n, len(omitted))
		}
		for i, m := range messages {
			if !reflect.DeepEqual(m, want[i]) {
				t.Errorf("unexpected change at message %d", i)
			}
		}
	}
	t.Run("execution order and reused IDs", func(t *testing.T) {
		messages := []reins.Message{
			batch(read("a", parser), read("b", tests), read("limit", parser), read("failed", parser)),
			result("a", large), result("b", large), result("limit", large[:1024]), result("failed", large),
			batch(read("b", parser), write("a", source), read("new", parser)),
			result("b", large), result("a", updated), result("new", large),
			batch(read("a", tests)),
			result("a", large),
		}
		messages[4].Result.ErrorKind = "tool_error"
		check(t, messages, 1, 6)
	})
	t.Run("latest batch", func(t *testing.T) {
		check(t, []reins.Message{
			batch(read("r", parser)), result("r", large),
			batch(read("r", parser), write("w", source)),
			result("r", large), result("w", updated),
		}, 1)
	})
	for _, tc := range []struct {
		name, args, body, kind, origin string
		missing                        bool
		interrupted                    trace.StopReason
	}{
		{name: "failed", args: source, body: updated, kind: "tool_error"},
		{name: "interrupted", args: source, body: updated, interrupted: trace.ContextCanceled},
		{name: "unknown", args: source, body: updated, kind: "outcome_unknown", origin: "loop"},
		{name: "missing result", args: source, missing: true},
		{name: "missing confirmation", args: source, body: ""},
		{name: "wrong confirmation", args: source, body: "Updated parser_test.go"},
		{name: "missing arguments", body: updated},
		{name: "invalid JSON", args: `{"content":`, body: updated},
		{name: "empty source", args: `{"content":""}`, body: updated},
		{name: "omitted source", args: `{"content":"[omitted]"}`, body: updated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			messages := []reins.Message{
				batch(read("r", parser)), result("r", large),
				batch(write("w", source)), result("w", updated),
				batch(write("w", tc.args)),
			}
			if !tc.missing {
				m := result("w", tc.body)
				m.Result.ErrorKind = tc.kind
				m.Result.InterruptedBy = tc.interrupted
				if tc.origin != "" {
					m.Result.Source = tc.origin
				}
				messages = append(messages, m)
			}
			check(t, append(messages, batch(read("r", parser)), result("r", large)))
		})
	}
}
