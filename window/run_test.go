package window_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/providers/openai"
	"github.com/neobinary997/reins/trace"
	"github.com/neobinary997/reins/window"
)

func TestWindowHTTPResume(t *testing.T) {
	ctx := context.Background()
	old := sampleRequest().Messages[:3]
	original := old[2].Result.Content
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct {
				Role, Content string
				ID            string `json:"tool_call_id"`
			}
			Tools []struct{ Function struct{ Name string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		m := input.Messages
		n := count.Add(1)
		if n == 3 {
			if len(m) != 9 || m[2].Content != original || m[6].Content != "only tests" || m[8].Content != "again" {
				t.Error("follow-up lost history")
			}
		} else {
			if len(m) < 5 || m[0].Content != "system" || m[1].Content != "keep the old API" || m[3].ID != "a" ||
				!strings.Contains(m[3].Content, "ERROR at 42") || !strings.Contains(m[3].Content, "[... omitted ...]") || strings.Contains(m[3].Content, "noise") ||
				m[4].Content != "edit" || len(input.Tools) != 1 || input.Tools[0].Function.Name != "edit" {
				t.Error("unexpected prepared HTTP request")
			}
			if n == 2 && (len(m) != 8 || m[6].ID != "w" || m[6].Content != "saved" || m[7].Content != "only tests") {
				t.Error("missing approved result or steering")
			}
		}
		if n == 1 {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"w","type":"function","function":{"name":"edit","arguments":"{}"}}]}}],"usage":{"prompt_tokens":7,"completion_tokens":1}}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":8,"completion_tokens":2}}`)
	}))
	defer srv.Close()
	adapter, err := openai.New(openai.Config{Model: "local", BaseURL: srv.URL, APIKey: "test"})
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	a, err := reins.New(adapter, reins.Tool{Definition: reins.ToolDefinition{Name: "edit"}, Execute: func(context.Context, json.RawMessage) (string, error) { writes++; return "saved", nil }})
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.RestoreSession([]reins.Turn{{RunID: "prior", Messages: old}})
	if err != nil {
		t.Fatal(err)
	}
	var q reins.Steering
	var reports []window.Report
	p := window.Policy{Limit: 512, Reserve: 128, Strict: true, Tools: map[string]window.Reducer{"log": window.Excerpt(1, func(s string) bool { return strings.Contains(s, "ERROR") })},
		Estimate: func(_ context.Context, req reins.Request) (int, error) {
			b, err := json.Marshal(req)
			return (len(b) + 3) / 4, err
		},
		Observe: func(r window.Report) { reports = append(reports, r) }}
	opts := reins.RunOptions{System: "system", Revision: "window-v1", PrepareMessages: p.Prepare, Steering: &q, Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()},
		CheckTool: func(context.Context, reins.ToolCall) (bool, error) { return false, reins.ErrApprovalRequired }}
	paused, err := s.RunWith(ctx, "edit", opts)
	if err != nil || paused.Pause == nil || paused.Trace.StopReason != trace.AwaitingApproval || writes != 0 {
		t.Fatalf("pause: %v", err)
	}
	s = a.NewSession()
	q.Submit("only tests")
	done, err := s.Resume(ctx, paused.Pause.ID, reins.Approve, opts)
	if err != nil || done.Output != "ok" || done.Usage.InputTokens != 15 || done.Usage.OutputTokens != 3 || writes != 1 || len(reports) != 2 || len(q.Pending()) != 0 || !reflect.DeepEqual(s.History()[0].Messages, old) {
		t.Fatalf("resume: %v usage=%+v reports=%+v", err, done.Usage, reports)
	}
	for _, r := range reports {
		if r.Changed != 1 || r.After > r.Target || r.After != (r.AfterBytes+3)/4 || r.Before <= r.Target {
			t.Fatal(r)
		}
	}
	data, err := json.Marshal(done.Trace)
	if err != nil || strings.Contains(string(data), "ERROR at 42") || strings.Contains(string(data), "only tests") {
		t.Fatal("trace disclosed input")
	}
	if _, err := s.Run(ctx, "again"); err != nil || count.Load() != 3 {
		t.Fatalf("follow-up: %v", err)
	}
}

func TestWindowStrictSteering(t *testing.T) {
	var q reins.Steering
	calls := 0
	a, err := reins.New(reins.Model{Name: "local", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		calls++
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "a", Name: "log", Arguments: json.RawMessage("{}")}}}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "log"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		q.Submit("pending")
		return sampleRequest().Messages[2].Result.Content, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	p := window.Policy{Limit: 1024, Strict: true, Tools: map[string]window.Reducer{"log": window.Excerpt(1, nil)}}
	r, err := a.RunWith(context.Background(), "start", reins.RunOptions{PrepareMessages: p.Prepare, Steering: &q})
	if !errors.Is(err, window.ErrTooLarge) || r.Trace.StopReason != trace.PreparationError || calls != 1 || len(r.Trace.Steps) != 1 || !reflect.DeepEqual(q.Pending(), []string{"pending"}) {
		t.Fatalf("strict overflow: %v calls=%d pending=%v", err, calls, q.Pending())
	}
}
