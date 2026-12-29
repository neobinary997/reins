package reins_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/neobinary997/reins"
)

// The application stores Arguments as bytes. JSON encodes them as base64,
// preserving whitespace and malformed input as well as nil and empty slices.
type savedCall struct {
	ID, Name  string
	Arguments []byte
}

type savedMessage struct {
	reins.Message
	Calls []savedCall // Shadows Message.Calls in JSON.
}

func saveHistory(messages []reins.Message) ([]byte, error) {
	saved := make([]savedMessage, len(messages))
	for i, m := range messages {
		saved[i].Message = m
		if m.Calls == nil {
			continue
		}
		saved[i].Calls = make([]savedCall, len(m.Calls))
		for j, c := range m.Calls {
			saved[i].Calls[j] = savedCall{ID: c.ID, Name: c.Name, Arguments: c.Arguments}
		}
	}
	return json.Marshal(saved)
}

func loadHistory(data []byte) ([]reins.Message, error) {
	var saved []savedMessage
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, err
	}
	messages := make([]reins.Message, len(saved))
	for i, m := range saved {
		messages[i] = m.Message
		if m.Calls == nil {
			continue
		}
		messages[i].Calls = make([]reins.ToolCall, len(m.Calls))
		for j, c := range m.Calls {
			messages[i].Calls[j] = reins.ToolCall{ID: c.ID, Name: c.Name, Arguments: c.Arguments}
		}
	}
	return messages, nil
}

func ExampleAgent_RunWith_historyJSON() {
	writes := 0
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if len(req.Messages) == 1 {
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
				{ID: "a", Name: "write", Arguments: json.RawMessage(" { } ")},
				{ID: "b", Name: "write", Arguments: json.RawMessage("{")},
			}}, nil
		}
		calls := req.Messages[1].Calls
		first, second := req.Messages[2].Result, req.Messages[3].Result
		if first.CallID != calls[0].ID || second.CallID != calls[1].ID {
			return reins.Reply{}, fmt.Errorf("unpaired result")
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: first.Content + " / " + second.ErrorKind}, nil
	}}
	agent, err := reins.New(model, reins.Tool{
		Definition: reins.ToolDefinition{Name: "write"},
		Execute: func(context.Context, json.RawMessage) (string, error) {
			writes++
			return "written", nil
		},
	})
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	first, err := agent.RunWith(ctx, "Write twice", reins.RunOptions{MaxSteps: 1})
	if err != nil {
		panic(err)
	}
	data, err := saveHistory(first.Messages)
	if err != nil {
		panic(err)
	}
	history, err := loadHistory(data)
	if err != nil {
		panic(err)
	}
	next, err := agent.RunWith(ctx, "What happened?", reins.RunOptions{History: history})
	if err != nil {
		panic(err)
	}
	fmt.Println(next.Output)
	fmt.Println("Writes:", writes)
	// Output:
	// written / invalid_arguments
	// Writes: 1
}

func TestHistoryJSONRoundTrip(t *testing.T) {
	calls := []reins.ToolCall{
		{ID: "a", Name: "write", Arguments: json.RawMessage(` { "key" : 1 } `)},
		{ID: "b", Name: "write", Arguments: json.RawMessage{0xff, '{'}},
		{ID: "c", Name: "write", Arguments: nil},
		{ID: "d", Name: "write", Arguments: json.RawMessage{}},
	}
	messages := []reins.Message{{Role: reins.RoleUser, Text: "write"}, {Role: reins.RoleAssistant, Calls: calls}}
	for _, c := range calls {
		messages = append(messages, reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: c.ID}})
	}
	data, err := saveHistory(messages)
	if err != nil {
		t.Fatal(err)
	}
	got, err := loadHistory(data)
	if err != nil || !reflect.DeepEqual(got, messages) {
		t.Fatalf("history round trip: %+v, %v", got, err)
	}
}
