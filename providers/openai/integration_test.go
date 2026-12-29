package openai_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/providers/openai"
	"github.com/neobinary997/reins/trace"
)

func TestChatCompletionsToolLoop(t *testing.T) {
	const (
		system = "private instructions"
		input  = "private question"
		key    = "private key"
		schema = `{"type":"object","properties":{"file":{"type":"string"}},"required":["file"]}`
	)
	type function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	type call struct {
		ID       string   `json:"id"`
		Type     string   `json:"type"`
		Function function `json:"function"`
	}
	type message struct {
		Role       string `json:"role"`
		Content    string `json:"content"`
		ToolCalls  []call `json:"tool_calls,omitempty"`
		ToolCallID string `json:"tool_call_id,omitempty"`
	}
	calls := []call{
		{ID: "b", Type: "function", Function: function{Name: "read", Arguments: `{"file":"private B"}`}},
		{ID: "a", Type: "function", Function: function{Name: "read", Arguments: `{"file":"private A"}`}},
		{ID: "bad", Type: "function", Function: function{Name: "read", Arguments: "private malformed"}},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request method, path or headers: %s %s", r.Method, r.URL.Path)
		}
		var req struct {
			Model    string    `json:"model"`
			Messages []message `json:"messages"`
			Tools    []struct {
				Type     string `json:"type"`
				Function struct {
					Name        string         `json:"name"`
					Description string         `json:"description"`
					Parameters  map[string]any `json:"parameters"`
				} `json:"function"`
			} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		var parameters map[string]any
		if err := json.Unmarshal([]byte(schema), &parameters); err != nil {
			t.Error(err)
			return
		}
		if req.Model != "requested" || len(req.Tools) != 1 || req.Tools[0].Type != "function" ||
			req.Tools[0].Function.Name != "read" || req.Tools[0].Function.Description != "Read a file" ||
			!reflect.DeepEqual(req.Tools[0].Function.Parameters, parameters) {
			t.Errorf("unexpected model or tools: %+v", req)
		}
		messages := req.Messages
		if len(messages) < 2 || messages[0].Role != "system" || messages[0].Content != system ||
			messages[1].Role != "user" || messages[1].Content != input {
			t.Errorf("unexpected conversation: %+v", messages)
			return
		}
		reply := message{Role: "assistant", Content: "private draft", ToolCalls: calls}
		finish, prompt, completion := "tool_calls", 10, 4
		if len(messages) != 2 {
			if len(messages) != 6 || !reflect.DeepEqual(messages[2], reply) ||
				messages[3].Role != "tool" || messages[3].ToolCallID != "b" ||
				messages[4].Role != "tool" || messages[4].ToolCallID != "a" ||
				messages[5].Role != "tool" || messages[5].ToolCallID != "bad" ||
				!strings.Contains(messages[5].Content, "invalid_arguments") {
				t.Errorf("unexpected tool history: %+v", messages)
				return
			}
			reply = message{Role: "assistant", Content: messages[3].Content + " / " + messages[4].Content}
			finish, prompt, completion = "stop", 20, 2
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"model":   "served",
			"choices": []any{map[string]any{"index": 0, "message": reply, "finish_reason": finish}},
			"usage":   map[string]int{"prompt_tokens": prompt, "completion_tokens": completion},
		}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()

	model, err := openai.New(openai.Config{
		APIKey: key, Model: "requested", BaseURL: server.URL + "/v1/", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := reins.New(model, reins.Tool{
		Definition: reins.ToolDefinition{Name: "read", Description: "Read a file", Parameters: json.RawMessage(schema)},
		Execute: func(_ context.Context, args json.RawMessage) (string, error) {
			var request struct{ File string }
			if err := json.Unmarshal(args, &request); err != nil {
				return "", err
			}
			return "contents of " + request.File, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.RunWith(context.Background(), input, reins.RunOptions{System: system, MaxSteps: 2})
	if err != nil || result.Trace.StopReason != trace.Completed || result.Output != "contents of private B / contents of private A" {
		t.Fatalf("unexpected result: %+v, %v", result, err)
	}
	summary := result.Trace.Summary()
	if summary.Steps != 2 || summary.Attempts != 2 || summary.ToolCalls != 3 || summary.ToolsStarted != 2 ||
		result.Usage != (trace.Usage{InputTokens: 30, OutputTokens: 6, InputComplete: true, OutputComplete: true}) {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	for _, step := range result.Trace.Steps {
		attempts := step.ModelCall.Attempts
		if len(attempts) != 1 || attempts[0].Model != "served" || attempts[0].Status != trace.Succeeded {
			t.Fatalf("unexpected attempts: %+v", attempts)
		}
	}
	data, err := json.Marshal(result.Trace)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "private") {
		t.Fatalf("default trace contains private data: %s", data)
	}
}
