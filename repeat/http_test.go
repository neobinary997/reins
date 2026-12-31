package repeat_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/providers/openai"
	"github.com/neobinary997/reins/repeat"
	"github.com/neobinary997/reins/trace"
	"github.com/neobinary997/reins/window"
)

func TestRepeatHTTP(t *testing.T) {
	for _, tc := range []struct {
		mode         string
		steps        int
		tokens       int64
		calls, tools int
		hints        []int
		stop         trace.StopReason
	}{
		{"observe", 6, 0, 6, 6, nil, trace.StepLimit},
		{"follow", 6, 0, 4, 3, []int{4}, trace.Completed},
		{"ignore", 6, 0, 6, 6, []int{4}, trace.StepLimit},
		{"retry", 7, 0, 6, 5, []int{6}, trace.Completed},
		{"steer", 8, 0, 7, 6, []int{7}, trace.Completed},
		{"tokens", 6, 6, 3, 3, nil, trace.TokenLimit},
		{"steps", 3, 0, 3, 3, nil, trace.StepLimit},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			const answer = "private catalog answer"
			var mu sync.Mutex
			var hints []int
			calls, tools, observations := 0, 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Messages []struct{ Role, Content string }
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				calls++
				m := req.Messages
				if len(m) < 2 || m[0].Role != "system" || m[1].Content != "find" {
					t.Error("missing original instructions")
					return
				}
				system := m[0].Content
				hinted := system != "base"
				if hinted {
					hints = append(hints, calls)
					if !strings.HasPrefix(system, "base\n\n") || strings.Contains(system, "private") || !strings.Contains(system, fmt.Sprintf("%d decisions left", tc.steps-calls+1)) {
						t.Errorf("unexpected hint %q", system)
					}
				}
				users, excerpts := 0, 0
				for _, msg := range m[1:] {
					if msg.Role == "user" {
						users++
					}
					if msg.Content == "[excerpt]" {
						excerpts++
					}
				}
				wantUsers := 1
				if tc.mode == "steer" && calls >= 4 {
					wantUsers++
				}
				if users != wantUsers || calls >= 3 && excerpts == 0 {
					t.Errorf("request %d users=%d excerpts=%d", calls, users, excerpts)
				}
				choice := `"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"r","type":"function","function":{"name":"lookup","arguments":"{\"key\":\"private query\"}"}}]}`
				if hinted && tc.mode != "ignore" {
					choice = `"finish_reason":"stop","message":{"role":"assistant","content":"done"}`
				}
				fmt.Fprintf(w, `{"choices":[{%s}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`, choice)
			}))
			defer server.Close()
			model, err := openai.New(openai.Config{Model: "local", BaseURL: server.URL, APIKey: "test"})
			if err != nil {
				t.Fatal(err)
			}
			var q reins.Steering
			a, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "lookup"}, Execute: func(context.Context, json.RawMessage) (string, error) {
				tools++
				if tc.mode == "steer" && tools == 3 {
					q.Submit("please repeat the query")
				}
				if tc.mode == "retry" && tools == 2 {
					return answer, errors.New("retry")
				}
				return answer, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			policy := repeat.Policy{Classify: func(r repeat.Result) repeat.Fact {
				if r.Content != answer {
					t.Fatal("classified a prepared result")
				}
				return repeat.Fact{Operation: string(r.Call.Arguments), Outcome: r.Content, Progress: "same version"}
			}}
			trim := window.Policy{Limit: 1, Tools: map[string]window.Reducer{"lookup": func(context.Context, window.Result) (string, error) { return "[excerpt]", nil }}}
			opts := reins.RunOptions{System: "base", MaxSteps: tc.steps, MaxTokens: tc.tokens, Steering: &q, PrepareMessages: trim.Prepare, DecisionHint: policy.Hint}
			if tc.mode == "observe" {
				opts.DecisionHint = func(_ context.Context, d reins.DecisionInput) string {
					if _, ok := policy.Detect(d.Messages); ok {
						observations++
					}
					return ""
				}
			}
			result, err := a.RunWith(context.Background(), "find", opts)
			mu.Lock()
			defer mu.Unlock()
			t.Logf("requests=%d tools=%d hints=%v stop=%s", calls, tools, hints, result.Trace.StopReason)
			if err != nil || calls != tc.calls || tools != tc.tools || !reflect.DeepEqual(hints, tc.hints) || result.Trace.StopReason != tc.stop || tc.mode == "observe" && observations != 1 {
				t.Fatalf("observations=%d err=%v", observations, err)
			}
			data, err := json.Marshal(result.Trace)
			if err != nil || strings.Contains(string(data), "private") || strings.Contains(string(data), "recorded progress") {
				t.Fatal("trace leaked query, result or hint")
			}
			for _, m := range result.Messages {
				if m.Result != nil && m.Result.Content != answer || strings.Contains(m.Text, "recorded progress") {
					t.Fatal("changed run history")
				}
			}
		})
	}
}
