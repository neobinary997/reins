package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

const done = "data: [DONE]\n\n"

func part(delta, reason string) string {
	return fmt.Sprintf("data: {\"choices\":[{\"index\":0,\"delta\":%s,\"finish_reason\":%q}]}\n\n", delta, reason)
}

func TestStreamText(t *testing.T) {
	long := strings.Repeat("好", 24<<10)
	for name, tc := range map[string]struct {
		body string
		want []string
	}{
		"BOM": {"\ufeff" + part(`{"content":"first"}`, "") + part(`{"content":"second"}`, "stop"), []string{"first", "second"}},
		"CR":  {strings.ReplaceAll(part(`{"content":"first"}`, "")+part(`{"content":"second"}`, "stop"), "\n", "\r"), []string{"first", "second"}},
		"multiline": {
			": keep-alive\r\n\r\nevent: message\r\ndata:{\"choices\":[\r\ndata: {\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\r\n\r\n" +
				part(`{"content":"你"}`, "") + part(`{"content":"好"}`, "stop"),
			[]string{"你", "好"},
		},
		"refusal":     {part(`{"refusal":"no"}`, "") + part(`{"refusal":"!"}`, "stop"), []string{"no", "!"}},
		"large delta": {part(fmt.Sprintf(`{"content":%q}`, long), "stop"), []string{long}},
	} {
		t.Run(name, func(t *testing.T) {
			agent := newAgent(t, func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("Accept") != "text/event-stream" {
					t.Fatal("expected SSE request")
				}
				return response(200, tc.body+done), nil
			})
			var got []string
			result, err := agent.RunWith(context.Background(), "question", reins.RunOptions{
				OnTextDelta: func(_ context.Context, d reins.TextDelta) { got = append(got, d.Text) },
			})
			if err != nil || !slices.Equal(got, tc.want) || result.Output != strings.Join(tc.want, "") ||
				result.Usage != (trace.Usage{}) || result.Trace.Summary().Attempts != 1 {
				t.Fatalf("got %d deltas, %d bytes, usage %+v, err %v", len(got), len(result.Output), result.Usage, err)
			}
		})
	}
}

func TestBrokenStreamNeverExecutesTools(t *testing.T) {
	const call = `{"index":0,"id":"a","type":"function","function":{"name":"write","arguments":"{}"}}`
	tools := func(calls string) string { return part(`{"role":"assistant","tool_calls":[`+calls+`]}`, "") }
	start, end := tools(call), part(`{}`, "tool_calls")
	for name, tc := range map[string]struct {
		body string
		stop trace.StopReason
	}{
		"missing finish":      {start, trace.InvalidResponse},
		"length":              {start + part(`{}`, "length"), trace.InvalidResponse},
		"wrong finish":        {start + part(`{"content":"private"}`, "stop"), trace.InvalidResponse},
		"duplicate id":        {tools(call+","+strings.Replace(call, `"index":0`, `"index":1`, 1)) + end, trace.InvalidResponse},
		"sparse index":        {tools(call+`,{"index":999999999,"id":"b","type":"function","function":{"name":"write","arguments":"{}"}}`) + end, trace.InvalidResponse},
		"no index":            {start + tools(`{"id":"b"}`) + end, trace.ModelError},
		"negative index":      {start + tools(`{"index":-1}`) + end, trace.ModelError},
		"changed id":          {start + tools(`{"index":0,"id":"b"}`) + end, trace.ModelError},
		"changed name":        {start + tools(`{"index":0,"function":{"name":"other"}}`) + end, trace.ModelError},
		"wrong role":          {start + part(`{"role":"user"}`, "tool_calls"), trace.ModelError},
		"refused":             {start + part(`{"refusal":"private"}`, "tool_calls"), trace.ModelError},
		"choice after finish": {start + end + part(`{"content":"private"}`, ""), trace.ModelError},
		"extra choice":        {start + "data: {\"choices\":[{},{}]}\n\n" + end, trace.ModelError},
		"provider error":      {start + end + "data: {\"error\":{\"message\":\"private\"}}\n\n", trace.ModelError},
		"BOM error":           {"\ufeffdata: {\"error\":{\"message\":\"private\"}}\n\n" + start + end, trace.ModelError},
		"invalid UTF-8":       {tools(strings.Replace(call, "{}", "{\\\"file\\\":\\\"\xff\\\"}", 1)) + end, trace.ModelError},
		"bad JSON":            {start + end + "data: private\n\n", trace.ModelError},
		"mixed streams": {strings.Replace(start, `{"choices"`, `{"id":"one","choices"`, 1) +
			strings.Replace(end, `{"choices"`, `{"id":"two","choices"`, 1), trace.ModelError},
	} {
		t.Run(name, func(t *testing.T) {
			agent := newAgent(t, func(*http.Request) (*http.Response, error) {
				return response(200, tc.body+done), nil
			}, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(context.Context, json.RawMessage) (string, error) {
				t.Fatal("invalid stream dispatched a tool")
				return "", nil
			}})
			result, err := agent.RunWith(context.Background(), "question", reins.RunOptions{
				OnTextDelta: func(context.Context, reins.TextDelta) {},
			})
			if err == nil || strings.Contains(err.Error(), "private") || result.Trace.StopReason != tc.stop ||
				errors.Is(err, reins.ErrInvalidResponse) != (tc.stop == trace.InvalidResponse) ||
				len(result.Messages) != 1 || result.Output != "" || result.Trace.Summary().ToolCalls != 0 {
				t.Fatalf("unexpected result: %+v, error: %v", result, err)
			}
		})
	}
}

func TestStreamResponseLimit(t *testing.T) {
	tail := "\n\n" + part(`{"content":"ok"}`, "stop") + done
	for _, extra := range []int{0, 1} {
		agent := newAgent(t, func(*http.Request) (*http.Response, error) {
			padding := ":" + strings.Repeat("x", (16<<20)-1-len(tail)+extra)
			return response(200, padding+tail), nil
		})
		result, err := agent.RunWith(context.Background(), "question", reins.RunOptions{
			OnTextDelta: func(context.Context, reins.TextDelta) {},
		})
		if extra == 0 && (err != nil || result.Output != "ok") ||
			extra != 0 && (err == nil || !strings.Contains(err.Error(), "16 MiB") || result.Output != "") {
			t.Fatalf("extra %d, output %q, err %v", extra, result.Output, err)
		}
	}
}
