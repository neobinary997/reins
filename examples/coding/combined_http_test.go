//go:build !reins_pre_repeat && !reins_pre_window

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/providers/openai"
)

const (
	combinedSystem  = "Use the available tools and report only verified results."
	combinedSummary = "Updated parser.go and verified the public tests."
)

type combinedCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type combinedMessage struct {
	Role    string         `json:"role"`
	Content string         `json:"content"`
	Calls   []combinedCall `json:"tool_calls,omitempty"`
	CallID  string         `json:"tool_call_id,omitempty"`
}

// The server uses only the received conversation to choose the next action.
// Its usage reports are fixed so both runs reach the same budget boundary.
func combinedModel(t *testing.T, original, log, updated string) (reins.Model, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, readErr := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, string(raw))
		mu.Unlock()
		var request struct {
			Messages []combinedMessage `json:"messages"`
		}
		if readErr != nil || json.Unmarshal(raw, &request) != nil {
			t.Error("invalid chat request")
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		reply, err := combinedReply(request.Messages, original, log, updated)
		if err != nil {
			t.Error(err)
			http.Error(w, "unexpected conversation", http.StatusBadRequest)
			return
		}
		message := combinedMessage{Role: "assistant", Content: reply.Text}
		for _, c := range reply.Calls {
			call := combinedCall{ID: c.ID, Type: "function"}
			call.Function.Name, call.Function.Arguments = c.Name, string(c.Arguments)
			message.Calls = append(message.Calls, call)
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": message, "finish_reason": reply.FinishReason}},
			"usage":   map[string]int{"prompt_tokens": 8, "completion_tokens": 2},
		}); err != nil {
			t.Error("failed to send scripted response")
		}
	}))
	t.Cleanup(server.Close)
	model, err := openai.New(openai.Config{Model: "local", BaseURL: server.URL, APIKey: "test", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return model, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(requests)
	}
}

func combinedPair(pair []combinedMessage, name string) (string, string, error) {
	if len(pair) >= 2 && pair[0].Role == "assistant" && len(pair[0].Calls) == 1 && pair[1].Role == "tool" {
		c := pair[0].Calls[0]
		if c.Type == "function" && c.Function.Name == name && c.ID != "" && pair[1].CallID == c.ID {
			return c.Function.Arguments, pair[1].Content, nil
		}
	}
	return "", "", fmt.Errorf("expected a paired %s result", name)
}

func combinedReply(wire []combinedMessage, original, log, updated string) (reins.Reply, error) {
	invalid := errors.New("unexpected chat history or system instruction")
	if len(wire) < 2 || wire[0].Role != "system" || wire[1].Role != "user" || wire[1].Content != task {
		return reins.Reply{}, invalid
	}
	system, tail := wire[0].Content, wire[2:]
	write, _ := json.Marshal(map[string]string{"content": updated})
	actions := []struct{ name, args string }{
		{"read_file", `{"path":"parser.go"}`}, {"read_log", "{}"}, {"write_file", string(write)},
		{"run_tests", "{}"}, {"run_tests", "{}"}, {"run_tests", "{}"},
	}
	var readBody, writeArgs string
	for n, action := range actions {
		if len(tail) == 0 {
			if system != combinedSystem || n > 0 && readBody != original {
				return reins.Reply{}, invalid
			}
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{
				ID: fmt.Sprintf("call-%d", n+1), Name: action.name, Arguments: json.RawMessage(action.args),
			}}}, nil
		}
		args, body, err := combinedPair(tail, action.name)
		if err != nil {
			return reins.Reply{}, err
		}
		if args != action.args {
			return reins.Reply{}, fmt.Errorf("unexpected %s arguments", action.name)
		}
		tail = tail[2:]
		switch action.name {
		case "read_file":
			readBody = body
		case "read_log":
			if len(tail) == 0 {
				if body != log {
					return reins.Reply{}, errors.New("missing full recent log")
				}
			} else if len(body) >= len(log) || strings.Count(body, "[... omitted ...]") != 2 || !strings.Contains(body, combinedDiagnostic) {
				return reins.Reply{}, errors.New("missing diagnostic or log excerpt")
			}
		case "write_file":
			if body != "Updated parser.go" {
				return reins.Reply{}, errors.New("missing write confirmation")
			}
			writeArgs = args
		case "run_tests":
			if body != "Tests passed." {
				return reins.Reply{}, errors.New("missing public test pass")
			}
		}
	}
	if len(tail) == 0 {
		hint, ok := strings.CutPrefix(system, combinedSystem+"\n\n")
		if !ok || readBody != original || !strings.Contains(hint, "3 times") || !strings.Contains(hint, "2 decisions left") || !strings.Contains(hint, "summarize") {
			return reins.Reply{}, errors.New("missing repetition hint after three public passes")
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: combinedSummary}, nil
	}
	// Only the run with budget left has an assistant summary in history.
	if tail[0].Role == "assistant" && tail[0].Content == combinedSummary && len(tail[0].Calls) == 0 {
		tail = tail[1:]
	}
	if system != combinedSystem || (len(tail) != 1 && len(tail) != 3) || tail[0].Role != "user" || tail[0].Content != revisionTask {
		return reins.Reply{}, invalid
	}
	if !strings.Contains(readBody, "[... omitted ...]") || !strings.Contains(readBody, "read_snapshot using ref ") || strings.Contains(readBody, "client-731") {
		return reins.Reply{}, errors.New("missing archived read or exposed old value")
	}
	lookup, err := revisionReply(readBody, json.RawMessage(writeArgs), nil)
	if err != nil || len(lookup.Calls) != 1 {
		return reins.Reply{}, invalid
	}
	if len(tail) == 1 {
		return lookup, nil
	}
	args, body, err := combinedPair(tail[1:], "read_snapshot")
	if err != nil || args != string(lookup.Calls[0].Arguments) || body != oldExample {
		return reins.Reply{}, errors.New("missing original snapshot line")
	}
	return revisionReply(readBody, json.RawMessage(writeArgs), &reins.ToolResult{Content: body})
}
