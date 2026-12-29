package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/neobinary997/reins"
)

func scripted(repair string) reins.Model {
	call := func(id, name string, args map[string]string) reins.ToolCall {
		raw, _ := json.Marshal(args)
		return reins.ToolCall{ID: id, Name: name, Arguments: raw}
	}
	return reins.Model{Name: "scripted", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		m := req.Messages
		now := time.Now()
		attempt := reins.Attempt{Provider: "fixture", Model: "scripted", StartedAt: now, EndedAt: now}
		reply := reins.Reply{FinishReason: reins.FinishToolCalls, Attempts: []reins.Attempt{attempt}}
		result := func(i int, id, part string) bool {
			r := m[i].Result
			return r != nil && r.CallID == id && r.ErrorKind == "" && strings.Contains(r.Content, part)
		}
		switch {
		case len(m) == 1:
			reply.Attempts[0].Err = context.DeadlineExceeded
			reply.Attempts = append(reply.Attempts, attempt)
			reply.Calls = []reins.ToolCall{
				call("1", "search", map[string]string{"query": "ParseLine"}),
				call("2", "read_file", map[string]string{"path": "parser.go"}),
			}
		case len(m) == 4 && result(2, "1", "parser_test.go") && result(3, "2", "strings.Split"):
			src, err := fixture.ReadFile("testdata/" + repair)
			if err != nil {
				return reply, err
			}
			reply.Calls = []reins.ToolCall{call("3", "write_file", map[string]string{"content": string(src)})}
		case len(m) == 6 && result(5, "3", "Updated parser.go"):
			reply.Calls = []reins.ToolCall{call("4", "run_tests", map[string]string{})}
		case len(m) == 8 && result(7, "4", "Tests passed."):
			reply.FinishReason = reins.FinishStop
			reply.Text = "Fixed CSV parsing. Public tests passed."
		default:
			return reply, errors.New("scripted model: missing expected tool result")
		}
		return reply, nil
	}}
}
