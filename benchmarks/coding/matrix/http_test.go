package matrix

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/providers/openai"
)

func TestHTTPRoundTrip(t *testing.T) {
	input := reins.Request{
		System: "Use the latest result.\nSummarize.",
		Tools: []reins.ToolDefinition{{
			Name: "read", Description: "Read a file", Parameters: json.RawMessage(`{"type":"object"}`),
		}},
		Messages: []reins.Message{{Role: reins.RoleUser, Text: "Read two files."}},
	}
	calls := []reins.ToolCall{
		{ID: "b", Name: "read", Arguments: json.RawMessage(`{"path": "b.go"}`)},
		{ID: "a", Name: "read", Arguments: json.RawMessage(`{"path":"a.go"}`)},
	}
	script := reins.Model{Name: "local", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if !reflect.DeepEqual(input, req) {
			return reins.Reply{}, errors.New("wire request differed")
		}
		if len(req.Messages) == 1 {
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: calls}, nil
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: req.Messages[2].Result.Content}, nil
	}}
	model, count, closeServer, err := HTTP(script)
	if err != nil {
		t.Fatal(err)
	}
	defer closeServer()
	generate := func() reins.Reply {
		reply, err := model.Generate(context.Background(), input)
		if err != nil {
			t.Fatal(err)
		}
		if len(reply.Attempts) != 1 || reply.Attempts[0].InputTokens == nil || *reply.Attempts[0].InputTokens != 8 ||
			reply.Attempts[0].OutputTokens == nil || *reply.Attempts[0].OutputTokens != 2 {
			t.Fatalf("unexpected synthetic usage: %+v", reply.Attempts)
		}
		return reply
	}
	first := generate()
	if first.FinishReason != reins.FinishToolCalls || !reflect.DeepEqual(first.Calls, calls) {
		t.Fatalf("unexpected tool calls: %+v", first)
	}
	input.Messages = append(input.Messages,
		reins.Message{Role: reins.RoleAssistant, Calls: first.Calls},
		reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "a", Source: "tool", Content: "result A"}},
		reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "b", Source: "tool", ErrorKind: "tool_error", Content: "missing"}},
	)
	last := generate()
	if last.FinishReason != reins.FinishStop || last.Text != "result A" || count() != 2 {
		t.Fatalf("unexpected completion or count: %+v, %d", last, count())
	}
}

func TestHTTPRejectsInvalidHistoryAndRedactsErrors(t *testing.T) {
	script := reins.Model{Name: "local", Generate: func(_ context.Context, _ reins.Request) (reins.Reply, error) {
		return reins.Reply{}, errors.New("private script details")
	}}
	model, count, closeServer, err := HTTP(script)
	if err != nil {
		t.Fatal(err)
	}
	defer closeServer()
	for _, messages := range [][]reins.Message{
		{{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "orphan"}}},
		{{Role: reins.RoleUser, Text: "request"}},
	} {
		reply, err := model.Generate(context.Background(), reins.Request{Messages: messages})
		var status *openai.HTTPError
		if !errors.As(err, &status) || status.StatusCode != http.StatusBadRequest || strings.Contains(err.Error(), "private") ||
			len(reply.Attempts) != 1 || reply.Attempts[0].InputTokens != nil || reply.Attempts[0].OutputTokens != nil {
			t.Fatalf("unexpected failure: %+v, %v", reply, err)
		}
	}
	if count() != 2 {
		t.Fatalf("received %d requests", count())
	}
}
