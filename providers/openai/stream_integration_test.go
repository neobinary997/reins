package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/providers/openai"
	"github.com/neobinary997/reins/trace"
)

func streamAgent(t *testing.T, handler http.HandlerFunc, reads *[]string) *reins.Agent {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	model, err := openai.New(openai.Config{
		APIKey: "test", Model: "test", BaseURL: server.URL + "/v1/", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := reins.New(model, reins.Tool{
		Definition: reins.ToolDefinition{Name: "read", Parameters: json.RawMessage(`{"type":"object","properties":{"file":{"type":"string"}},"required":["file"]}`)},
		Execute: func(_ context.Context, args json.RawMessage) (string, error) {
			var request struct{ File string }
			if err := json.Unmarshal(args, &request); err != nil {
				return "", err
			}
			*reads = append(*reads, request.File)
			return "private " + request.File, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

func TestChatCompletionsStreamToolLoop(t *testing.T) {
	var reads []string
	first := make(chan struct{}, 1)
	agent := streamAgent(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream        bool
			StreamOptions struct {
				IncludeUsage bool `json:"include_usage"`
			} `json:"stream_options"`
			Messages []struct {
				Role, Content string
				ToolCallID    string `json:"tool_call_id"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if !req.Stream || !req.StreamOptions.IncludeUsage {
			t.Error("expected streaming with usage")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		m := req.Messages
		switch len(m) {
		case 1:
			fmt.Fprint(w, `data: {"model":"served","choices":[{"index":0,"delta":{"role":"assistant","content":"private "}}]}

`)
			w.(http.Flusher).Flush()
			select {
			case <-first:
			case <-r.Context().Done():
				t.Error("first delta did not arrive before the rest of the response")
				return
			}
			fmt.Fprint(w, `data: {"model":"served","choices":[{"index":0,"delta":{"content":"draft","tool_calls":[{"index":1,"id":"a","type":"function","function":{"name":"read","arguments":"{\"file\":\""}},{"index":0,"id":"b","type":"function","function":{"name":"read","arguments":"{\"file\":\""}}]}}]}

data: {"model":"served","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"B\"}"}},{"index":1,"function":{"arguments":"A\"}"}}]}}]}

data: {"model":"served","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: {"model":"served","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4}}

data: [DONE]

`)
		case 4:
			if m[1].Role != "assistant" || m[1].Content != "private draft" ||
				m[2].Role != "tool" || m[2].ToolCallID != "b" || m[2].Content != "private B" ||
				m[3].Role != "tool" || m[3].ToolCallID != "a" || m[3].Content != "private A" {
				t.Errorf("unexpected history: %+v", m)
			}
			fmt.Fprintf(w, `data: {"model":"served","choices":[{"index":0,"delta":{"role":"assistant","content":%q}}]}

data: {"model":"served","choices":[{"index":0,"delta":{"content":%q}}]}

data: {"model":"served","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: {"model":"served","choices":[],"usage":{"prompt_tokens":20,"completion_tokens":2}}

data: [DONE]

`, m[2].Content, " / "+m[3].Content)
		default:
			t.Errorf("unexpected history: %+v", m)
		}
	}, &reads)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var deltas []reins.TextDelta
	result, err := agent.RunWith(ctx, "private question", reins.RunOptions{
		MaxSteps: 2,
		OnTextDelta: func(_ context.Context, d reins.TextDelta) {
			deltas = append(deltas, d)
			if len(deltas) == 1 {
				first <- struct{}{}
			}
		},
	})
	if err != nil || result.Trace.StopReason != trace.Completed || result.Output != "private B / private A" ||
		!reflect.DeepEqual(reads, []string{"B", "A"}) {
		t.Fatalf("result: %+v, reads: %v, error: %v", result, reads, err)
	}
	summary := result.Trace.Summary()
	if summary.Steps != 2 || summary.ModelCalls != 2 || summary.Attempts != 2 || summary.ToolCalls != 2 || summary.ToolsStarted != 2 ||
		result.Usage != (trace.Usage{InputTokens: 30, OutputTokens: 6, InputComplete: true, OutputComplete: true}) {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	want := []string{"private ", "draft", "private B", " / private A"}
	if len(deltas) != len(want) {
		t.Fatalf("unexpected deltas: %+v", deltas)
	}
	for i, d := range deltas {
		if d.RunID != result.Trace.ID || d.StepID != result.Trace.Steps[i/2].ID || d.Text != want[i] {
			t.Errorf("unexpected delta %d: %+v", i, d)
		}
	}
	data, err := json.Marshal(result.Trace)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "private") || strings.Contains(string(data), "file") {
		t.Fatalf("default trace contains private data: %s", data)
	}
}

func TestChatCompletionsStreamMissingDone(t *testing.T) {
	var reads []string
	agent := streamAgent(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"model":"served","choices":[{"index":0,"delta":{"role":"assistant","content":"partial","tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"read","arguments":"{\"file\":\"A\"}"}}]}}]}

data: {"model":"served","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: {"model":"served","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4}}

`)
	}, &reads)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var text string
	result, err := agent.RunWith(ctx, "question", reins.RunOptions{
		OnTextDelta: func(_ context.Context, d reins.TextDelta) { text += d.Text },
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) || ctx.Err() != nil || text != "partial" || result.Output != "" ||
		len(result.Messages) != 1 || result.Messages[0].Text != "question" || len(reads) != 0 ||
		result.Trace.StopReason != trace.ModelError || result.Trace.Summary().ToolCalls != 0 {
		t.Fatalf("result: %+v, deltas: %q, reads: %v, error: %v", result, text, reads, err)
	}
	call := result.Trace.Steps[0].ModelCall
	if len(call.Attempts) != 1 || call.Attempts[0].Model != "served" || call.Attempts[0].Status != trace.Failed ||
		result.Usage != (trace.Usage{InputTokens: 10, OutputTokens: 4, InputComplete: true, OutputComplete: true}) ||
		call.Reply.State != trace.NotProduced {
		t.Fatalf("unexpected interrupted call: %+v, usage: %+v", call, result.Usage)
	}
}

func TestChatCompletionsStreamCancel(t *testing.T) {
	var reads []string
	closed := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	agent := streamAgent(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"first"}}]}

data: {"choices":[{"index":0,"delta":{"content":"buffered"},"finish_reason":"stop"}]}

data: [DONE]

`)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(closed)
		case <-time.After(5 * time.Second):
			t.Error("stream was not closed on cancellation")
		}
	}, &reads)
	var got string
	result, err := agent.RunWith(ctx, "question", reins.RunOptions{
		OnTextDelta: func(_ context.Context, d reins.TextDelta) {
			got += d.Text
			cancel()
		},
	})
	if !errors.Is(err, context.Canceled) || result.Trace.StopReason != trace.ContextCanceled ||
		got != "first" || result.Output != "" || len(result.Messages) != 1 ||
		result.Trace.Steps[0].ModelCall.Attempts[0].Status != trace.Canceled {
		t.Fatalf("got %q, result %+v, err %v", got, result, err)
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not observe cancellation")
	}
}
