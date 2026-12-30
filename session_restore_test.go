package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/neobinary997/reins"
)

func TestRestoreSessionRoundTrip(t *testing.T) {
	ctx := context.Background()
	requests := 0
	var writes []string
	var prior []reins.Message
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		requests++
		m := req.Messages
		switch len(m) {
		case 1, 5:
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
				{ID: "b", Name: "write", Arguments: json.RawMessage(" { } ")},
				{ID: "a", Name: "write", Arguments: json.RawMessage{0xff, '{'}},
			}}, nil
		case 9, 11:
			if !reflect.DeepEqual(m[:8], prior) || m[8].Text != "publish" {
				t.Fatalf("wrong restored history: %+v", m)
			}
			m[1].Calls[0].Arguments[0] = 'X'
			m[2].Result.Content = "changed"
			if len(m) == 9 {
				return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
					{ID: "b", Name: "write", Arguments: json.RawMessage("{}")},
				}}, nil
			}
			if m[10].Result == nil || m[10].Result.CallID != "b" || m[10].Result.Content != "saved" {
				t.Fatalf("wrong approval result: %+v", m[10])
			}
			return reins.Reply{FinishReason: reins.FinishStop, Text: "published"}, nil
		default:
			t.Fatalf("unexpected model input: %+v", m)
			return reins.Reply{}, nil
		}
	}}
	agent, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(_ context.Context, args json.RawMessage) (string, error) {
		writes = append(writes, string(args))
		return "saved", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	original, err := agent.RestoreSession(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"first", "second"} {
		if _, err := original.RunWith(ctx, input, reins.RunOptions{MaxSteps: 1}); err != nil {
			t.Fatal(err)
		}
	}
	want := original.History()
	loaded := original.History()
	for i, turn := range loaded {
		data, err := saveHistory(turn.Messages)
		if err != nil {
			t.Fatal(err)
		}
		loaded[i].Messages, err = loadHistory(data)
		if err != nil {
			t.Fatal(err)
		}
		prior = append(prior, want[i].Messages...)
	}
	session, err := agent.RestoreSession(loaded)
	if err != nil {
		t.Fatal(err)
	}
	loaded[0].RunID = "changed"
	loaded[0].Messages[0].Text = "changed"
	loaded[0].Messages[1].Calls[0].Arguments[0] = 'X'
	loaded[0].Messages[2].Result.Content = "changed"
	snapshot := session.History()
	if !reflect.DeepEqual(snapshot, want) {
		t.Fatalf("restored turns: %+v", snapshot)
	}
	snapshot[1].Messages[1].Calls[1].Arguments[0] = 'X'
	snapshot[1].Messages[3].Result.ErrorKind = "changed"
	if _, err := session.RunWith(ctx, "extra", reins.RunOptions{History: prior}); !errors.Is(err, reins.ErrInvalidHistory) {
		t.Fatalf("accepted extra history: %v", err)
	}
	opts := reins.RunOptions{Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}, CheckTool: requireApproval}
	wait, err := session.RunWith(ctx, "publish", opts)
	if err != nil || wait.Pause == nil || requests != 3 || !reflect.DeepEqual(session.History(), want) ||
		!slices.Equal(writes, []string{" { } ", " { } "}) {
		t.Fatalf("pause: %+v, %v, writes %v", wait, err, writes)
	}
	done, err := session.Resume(ctx, wait.Pause.ID, reins.Approve, opts)
	if err != nil || done.Output != "published" || done.Trace.ID != wait.Trace.ID || requests != 4 ||
		!slices.Equal(writes, []string{" { } ", " { } ", "{}"}) {
		t.Fatalf("resume: %+v, %v, writes %v", done, err, writes)
	}
	want = append(want, reins.Turn{RunID: done.Trace.ID, Messages: done.Messages})
	if got := session.History(); !reflect.DeepEqual(got, want) {
		t.Fatalf("committed turns: %+v", got)
	}
}

func TestRestoreSessionInvalidHistory(t *testing.T) {
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		t.Fatal("unexpected model invocation")
		return reins.Reply{}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		t.Fatal("unexpected tool execution")
		return "", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	user := reins.Message{Role: reins.RoleUser, Text: "write"}
	call := reins.Message{Role: reins.RoleAssistant, Calls: []reins.ToolCall{{ID: "a", Name: "write", Arguments: json.RawMessage("{}")}}}
	result := reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "a"}}
	turn := reins.Turn{RunID: "one", Messages: []reins.Message{user, call, result}}
	for name, turns := range map[string][]reins.Turn{
		"missing run ID":   {{Messages: turn.Messages}},
		"duplicate run ID": {turn, turn},
		"empty turn":       {{RunID: "one"}},
		"missing user":     {{RunID: "one", Messages: []reins.Message{call, result}}},
		"merged turns":     {{RunID: "one", Messages: []reins.Message{user, call, result, {Role: reins.RoleAssistant, Text: "done"}, user}}},
		"missing result":   {{RunID: "one", Messages: []reins.Message{user, call}}},
		"duplicate result": {{RunID: "one", Messages: []reins.Message{user, call, result, result}}},
		"wrong call ID":    {{RunID: "one", Messages: []reins.Message{user, call, {Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "b"}}}}},
		"split batch": {
			{RunID: "one", Messages: []reins.Message{user, call}},
			{RunID: "two", Messages: []reins.Message{result}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if session, err := agent.RestoreSession(turns); session != nil || !errors.Is(err, reins.ErrInvalidHistory) {
				t.Fatalf("restore: %v, %v", session, err)
			}
		})
	}
}
