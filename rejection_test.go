package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/providers/openai"
	"github.com/neobinary997/reins/trace"
)

func ExampleRunOptions_rejectionReason() {
	a, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if last := req.Messages[len(req.Messages)-1].Result; last != nil {
			return reins.Reply{Text: last.Content, FinishReason: reins.FinishStop}, nil
		}
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "1", Name: "edit", Arguments: json.RawMessage("{}")}}}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "edit"}, Execute: func(context.Context, json.RawMessage) (string, error) { panic("unexpected edit") }})
	if err != nil {
		panic(err)
	}
	result, err := a.RunWith(context.Background(), "Edit", reins.RunOptions{
		CheckTool: func(context.Context, reins.ToolCall) (bool, error) { return false, nil },
		RejectionReason: func(_ context.Context, call reins.ToolCall, manual bool) string {
			if call.Name == "edit" {
				return "Only update the tests."
			}
			return ""
		},
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Output)
	// Output: Only update the tests.
}

func TestRejectionReasonHTTP(t *testing.T) {
	ctx := context.Background()
	const human = "private tests only"
	const policy = "private read only"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string
				ID      string `json:"tool_call_id"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(req.Messages) == 1 {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"a","type":"function","function":{"name":"edit","arguments":"{}"}},{"id":"b","type":"function","function":{"name":"edit","arguments":"{}"}}]}}]}`)
			return
		}
		m := req.Messages
		if len(m) != 4 || m[2].ID != "a" || m[3].ID != "b" || m[2].Content != "Tool error (rejected): "+human || m[3].Content != "Tool error (rejected): "+policy {
			t.Errorf("messages: %+v", m)
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer server.Close()
	model, err := openai.New(openai.Config{Model: "test", APIKey: "test", BaseURL: server.URL, HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	a, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "edit"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		t.Fatal("rejected tool started")
		return "", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	var events []reins.Event
	var checks string
	opts := reins.RunOptions{Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}, CheckTool: func(_ context.Context, c reins.ToolCall) (bool, error) {
		checks += c.ID
		if c.ID == "a" {
			return false, reins.ErrApprovalRequired
		}
		return false, nil
	}, Observe: func(_ context.Context, e reins.Event) { events = append(events, e) }}
	s := a.NewSession()
	wait, err := s.RunWith(ctx, "edit", opts)
	if err != nil || wait.Pause == nil {
		t.Fatalf("pause: %+v %v", wait, err)
	}
	opts.RejectionReason = func(_ context.Context, c reins.ToolCall, manual bool) string {
		c.Arguments[0] = 'X'
		if manual {
			return human
		}
		return policy
	}
	done, err := s.Resume(ctx, wait.Pause.ID, reins.Reject, opts)
	if err != nil || done.Output != "ok" || checks != "ab" || done.Trace.Summary().ToolsStarted != 0 {
		t.Fatalf("result %+v checks %s err %v", done, checks, err)
	}
	m := s.History()[0].Messages
	if m[2].Result.Content != human || m[3].Result.Content != policy || string(m[1].Calls[0].Arguments) != "{}" || string(m[1].Calls[1].Arguments) != "{}" {
		t.Fatalf("messages: %+v", m)
	}
	data, err := json.Marshal([]any{events, done.Trace})
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatalf("leaked content: %s %v", data, err)
	}
}

func TestRejectionReasonAtLimit(t *testing.T) {
	writes := 0
	a := approvalAgent(t, &writes, "test")
	failure := errors.New("private policy failure")
	for _, checkErr := range []error{nil, failure} {
		result, err := a.RunWith(context.Background(), "edit", reins.RunOptions{MaxSteps: 1, CheckTool: func(_ context.Context, c reins.ToolCall) (bool, error) { return c.ID == "2", checkErr }, RejectionReason: func(_ context.Context, c reins.ToolCall, manual bool) string {
			if checkErr != nil || manual || c.ID != "1" {
				t.Fatal("unexpected reason callback")
			}
			return "private reason"
		}})
		if !errors.Is(err, checkErr) {
			t.Fatal(err)
		}
		if checkErr == nil {
			if result.Trace.StopReason != trace.StepLimit || result.Messages[2].Result.Content != "private reason" || result.Messages[3].Result.Content != "written" {
				t.Fatalf("limit: %+v", result)
			}
		} else if result.Trace.StopReason != trace.CheckError || result.Messages[2].Result.Content != "" || result.Messages[3].Result.Content != "" {
			t.Fatalf("check error: %+v", result)
		}
	}
	if writes != 1 {
		t.Fatalf("writes %d", writes)
	}
}
