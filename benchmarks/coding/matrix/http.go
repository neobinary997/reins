// Package matrix provides offline fixtures for cross-version comparisons.
package matrix

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/providers/openai"
)

// HTTP serves one sample's script over loopback Chat Completions. The script
// sees only the decoded wire request. Each successful response reports a
// synthetic 8 input and 2 output tokens for testing budget accounting.
// calls counts requests received, including failures. Close the server after use.
func HTTP(script reins.Model) (model reins.Model, calls func() int, closeServer func(), err error) {
	if script.Generate == nil {
		return reins.Model{}, nil, nil, errors.New("matrix: missing script")
	}
	var count atomic.Int64
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		var wire request
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" ||
			json.NewDecoder(r.Body).Decode(&wire) != nil || wire.Model != script.Name || wire.Stream {
			http.Error(w, "invalid chat request", http.StatusBadRequest)
			return
		}
		input, ok := wire.decode()
		if !ok {
			http.Error(w, "invalid conversation", http.StatusBadRequest)
			return
		}
		mu.Lock()
		reply, err := script.Generate(r.Context(), input)
		mu.Unlock()
		if err != nil {
			http.Error(w, "script failed", http.StatusBadRequest)
			return
		}
		msg := message{Role: "assistant", Content: reply.Text}
		for _, c := range reply.Calls {
			msg.Calls = append(msg.Calls, call{
				ID: c.ID, Type: "function", Function: function{Name: c.Name, Arguments: string(c.Arguments)},
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": msg, "finish_reason": reply.FinishReason}},
			"usage":   map[string]int{"prompt_tokens": 8, "completion_tokens": 2},
		})
	}))
	model, err = openai.New(openai.Config{
		Model: script.Name, APIKey: "test", BaseURL: server.URL, HTTPClient: server.Client(),
	})
	if err != nil {
		server.Close()
		return reins.Model{}, nil, nil, err
	}
	return model, func() int { return int(count.Load()) }, server.Close, nil
}

type request struct {
	Model    string    `json:"model"`
	Stream   bool      `json:"stream"`
	Messages []message `json:"messages"`
	Tools    []struct {
		Type     string `json:"type"`
		Function struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"function"`
	} `json:"tools"`
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Calls   []call `json:"tool_calls,omitempty"`
	CallID  string `json:"tool_call_id,omitempty"`
}

type call struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Function function `json:"function"`
}

type function struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func (wire request) decode() (reins.Request, bool) {
	var input reins.Request
	for _, tool := range wire.Tools {
		if tool.Type != "function" || tool.Function.Name == "" {
			return reins.Request{}, false
		}
		f := tool.Function
		input.Tools = append(input.Tools, reins.ToolDefinition{
			Name: f.Name, Description: f.Description, Parameters: f.Parameters,
		})
	}
	pending := make(map[string]bool)
	for i, m := range wire.Messages {
		if i == 0 && m.Role == "system" {
			input.System = m.Content
			continue
		}
		msg := reins.Message{Role: reins.Role(m.Role), Text: m.Content}
		if len(pending) > 0 && msg.Role != reins.RoleTool {
			return reins.Request{}, false
		}
		switch msg.Role {
		case reins.RoleUser:
		case reins.RoleAssistant:
			for _, c := range m.Calls {
				if c.Type != "function" || c.ID == "" || pending[c.ID] || c.Function.Name == "" {
					return reins.Request{}, false
				}
				pending[c.ID] = true
				msg.Calls = append(msg.Calls, reins.ToolCall{
					ID: c.ID, Name: c.Function.Name, Arguments: json.RawMessage(c.Function.Arguments),
				})
			}
		case reins.RoleTool:
			if !pending[m.CallID] {
				return reins.Request{}, false
			}
			delete(pending, m.CallID)
			msg.Text = ""
			msg.Result = &reins.ToolResult{CallID: m.CallID, Source: "tool", Content: m.Content}
			// The adapter encodes errors in the text and omits provenance.
			if rest, ok := strings.CutPrefix(m.Content, "Tool error ("); ok {
				if kind, body, ok := strings.Cut(rest, "): "); ok {
					msg.Result.ErrorKind, msg.Result.Content = kind, body
				}
			}
		default:
			return reins.Request{}, false
		}
		input.Messages = append(input.Messages, msg)
	}
	return input, len(input.Messages) > 0 && len(pending) == 0
}
