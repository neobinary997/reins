package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/providers/openai"
	"github.com/neobinary997/reins/trace"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func newAgent(t *testing.T, send transport, tools ...reins.Tool) *reins.Agent {
	t.Helper()
	model, err := openai.New(openai.Config{
		Model: "demo", APIKey: "private-key", HTTPClient: &http.Client{Transport: send},
	})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := reins.New(model, tools...)
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

func TestInvalidConfig(t *testing.T) {
	for _, cfg := range []openai.Config{
		{APIKey: "private-key"},
		{Model: "demo", APIKey: " "},
		{Model: "demo", APIKey: "private-key", BaseURL: "relative"},
		{Model: "demo", APIKey: "private-key", BaseURL: "http://example.org"},
		{Model: "demo", APIKey: "private-key", BaseURL: "https://user:private@example.org"},
		{Model: "demo", APIKey: "private-key", BaseURL: "https://example.org/?key=private"},
	} {
		if _, err := openai.New(cfg); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("expected configuration error without credentials, got %v", err)
		}
	}
}

func TestDefaultEndpoint(t *testing.T) {
	agent := newAgent(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://api.openai.com/v1/chat/completions" {
			t.Fatalf("wrong endpoint: %s", req.URL)
		}
		var input map[string]json.RawMessage
		if err := json.NewDecoder(req.Body).Decode(&input); err != nil || input["tools"] != nil ||
			input["stream"] != nil || input["stream_options"] != nil || req.Header.Get("Accept") == "text/event-stream" {
			t.Fatalf("expected default non-streaming request without tools: %s, %v", input, err)
		}
		return response(200, `{"choices":[{"message":{"role":"assistant","content":null,"refusal":"declined"},"finish_reason":"stop"}],"usage":{"prompt_tokens":0}}`), nil
	})
	result, err := agent.Run(context.Background(), "hello")
	if err != nil || result.Output != "declined" || result.Usage != (trace.Usage{InputComplete: true}) {
		t.Fatalf("unexpected response or usage: %+v, %v", result, err)
	}
	attempt := result.Trace.Steps[0].ModelCall.Attempts[0]
	if attempt.Provider != "openai" || attempt.Model != "demo" || attempt.StartedAt.IsZero() || attempt.EndedAt.Before(attempt.StartedAt) {
		t.Fatalf("unexpected attempt: %+v", attempt)
	}
}

func TestHTTPFailures(t *testing.T) {
	for _, status := range []int{302, 307, 401, 429, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			count := 0
			agent := newAgent(t, func(req *http.Request) (*http.Response, error) {
				count++
				resp := response(status, "private error response")
				resp.Header.Set("Location", "https://api.openai.com/other")
				if status == 302 {
					resp.Header.Set("Location", "https://example.org/%invalid/private")
				}
				return resp, nil
			})
			result, err := agent.Run(context.Background(), "private input")
			var failure *openai.HTTPError
			if !errors.As(err, &failure) || failure.StatusCode != status || strings.Contains(err.Error(), "private") ||
				count != 1 || result.Trace.StopReason != trace.ModelError || result.Trace.Summary().Attempts != 1 {
				t.Fatalf("unexpected error: %v, count %d, trace %+v", err, count, result.Trace)
			}
			if result.Trace.Steps[0].ModelCall.Attempts[0].Status != trace.Failed || result.Usage != (trace.Usage{}) {
				t.Fatalf("failed request lost or counted as known usage: %+v", result)
			}
		})
	}
}

func TestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent := newAgent(t, func(req *http.Request) (*http.Response, error) {
		cancel()
		if req.Context().Err() == nil {
			t.Fatal("request did not inherit cancellation")
		}
		return nil, req.Context().Err()
	})
	result, err := agent.Run(ctx, "hello")
	if !errors.Is(err, context.Canceled) || result.Trace.StopReason != trace.ContextCanceled ||
		result.Trace.Summary().Attempts != 1 || result.Trace.Steps[0].ModelCall.Attempts[0].Status != trace.Canceled {
		t.Fatalf("unexpected cancellation: %+v, %v", result.Trace, err)
	}
}

func TestClientTimeout(t *testing.T) {
	client := &http.Client{
		Timeout: time.Second,
		Transport: transport(func(req *http.Request) (*http.Response, error) {
			if _, ok := req.Context().Deadline(); !ok {
				t.Fatal("custom transport did not receive the client timeout")
			}
			return nil, context.DeadlineExceeded
		}),
	}
	model, err := openai.New(openai.Config{APIKey: "key", Model: "demo", HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := model.Generate(context.Background(), reins.Request{})
	if !errors.Is(err, context.DeadlineExceeded) || len(reply.Attempts) != 1 ||
		!errors.Is(reply.Attempts[0].Err, context.DeadlineExceeded) {
		t.Fatalf("unexpected timeout: %+v, %v", reply, err)
	}
}

func TestInvalidResponseNeverExecutesTools(t *testing.T) {
	const call = `{"id":"x","type":"function","function":{"name":"write","arguments":"{}"}}`
	const incomplete = `{"id":"y","type":"function","function":{}}`
	batch := func(reason, calls string) string {
		return fmt.Sprintf(`{"choices":[{"finish_reason":%q,"message":{"role":"assistant","content":null,"tool_calls":[%s]}}]}`, reason, calls)
	}
	for name, tc := range map[string]struct{ body, finish string }{
		"truncated":        {batch("length", call), "length"},
		"truncated name":   {batch("length", incomplete), "length"},
		"duplicate ID":     {batch("tool_calls", call+","+call), "tool_calls"},
		"unsupported tool": {batch("tool_calls", call+`,{"id":"y","type":"custom"}`), "tool_calls"},
		"missing name":     {batch("tool_calls", call+","+incomplete), "tool_calls"},
		"wrong finish":     {batch("stop", call), ""},
		"invalid stop":     {batch("stop", incomplete), ""},
		"stop with text":   {strings.Replace(batch("stop", incomplete), "null", `"draft"`, 1), ""},
		"no choices":       {`{"choices":[]}`, ""},
		"missing message":  {`{"choices":[{"finish_reason":"stop"}]}`, ""},
		"trailing data":    {batch("tool_calls", call) + "{}", ""},
	} {
		t.Run(name, func(t *testing.T) {
			agent := newAgent(t, func(*http.Request) (*http.Response, error) {
				return response(200, tc.body), nil
			}, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(context.Context, json.RawMessage) (string, error) {
				t.Fatal("invalid batch executed")
				return "", nil
			}})
			result, err := agent.Run(context.Background(), "hello")
			if err == nil || result.Trace.Summary().Attempts != 1 || result.Trace.Summary().ToolCalls != 0 ||
				len(result.Messages) != 1 || result.Output != "" {
				t.Fatalf("unexpected trace: %+v, %v", result.Trace, err)
			}
			if got := result.Trace.Steps[0].ModelCall.FinishReason; got != tc.finish {
				t.Fatalf("finish reason = %q, want %q", got, tc.finish)
			}
			if name == "trailing data" {
				if result.Trace.StopReason != trace.ModelError || result.Trace.Steps[0].ModelCall.Attempts[0].Status != trace.Failed {
					t.Fatalf("expected decode failure: %+v", result.Trace)
				}
			} else if !errors.Is(err, reins.ErrInvalidResponse) || result.Trace.StopReason != trace.InvalidResponse {
				t.Fatalf("expected invalid response: %+v, %v", result.Trace, err)
			}
		})
	}
}
