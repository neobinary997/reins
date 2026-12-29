package openai

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/neobinary997/reins/model"
)

type message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type toolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function functionCall `json:"function"`
}

type functionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type tool struct {
	Type     string     `json:"type"`
	Function definition `json:"function"`
}

type definition struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

func encodeRequest(name string, input model.Request) ([]byte, error) {
	req := struct {
		Model         string         `json:"model"`
		Messages      []message      `json:"messages"`
		Tools         []tool         `json:"tools,omitempty"`
		Stream        bool           `json:"stream,omitempty"`
		StreamOptions *streamOptions `json:"stream_options,omitempty"`
	}{Model: name}
	if input.OnTextDelta != nil {
		req.Stream = true
		req.StreamOptions = &streamOptions{IncludeUsage: true}
	}
	if input.System != "" {
		req.Messages = append(req.Messages, message{Role: "system", Content: input.System})
	}
	for _, m := range input.Messages {
		msg := message{Role: string(m.Role), Content: m.Text}
		switch m.Role {
		case model.RoleUser:
		case model.RoleAssistant:
			for _, c := range m.Calls {
				msg.ToolCalls = append(msg.ToolCalls, toolCall{
					ID: c.ID, Type: "function",
					Function: functionCall{Name: c.Name, Arguments: string(c.Arguments)},
				})
			}
		case model.RoleTool:
			if m.Result == nil {
				return nil, errors.New("openai: missing tool result")
			}
			msg.ToolCallID, msg.Content = m.Result.CallID, m.Result.Content
			if m.Result.ErrorKind != "" {
				msg.Content = fmt.Sprintf("Tool error (%s): %s", m.Result.ErrorKind, msg.Content)
			}
		default:
			return nil, errors.New("openai: unsupported message role")
		}
		req.Messages = append(req.Messages, msg)
	}
	for _, t := range input.Tools {
		req.Tools = append(req.Tools, tool{Type: "function", Function: definition{
			Name: t.Name, Description: t.Description, Parameters: t.Parameters,
		}})
	}
	return json.Marshal(req)
}

type completion struct {
	Model   string   `json:"model"`
	Choices []choice `json:"choices"`
	Usage   usage    `json:"usage"`
}

type choice struct {
	FinishReason string `json:"finish_reason"`
	Message      struct {
		Role      string     `json:"role"`
		Content   *string    `json:"content"`
		Refusal   string     `json:"refusal"`
		ToolCalls []toolCall `json:"tool_calls"`
	} `json:"message"`
}

type usage struct {
	Prompt     *int64 `json:"prompt_tokens"`
	Completion *int64 `json:"completion_tokens"`
}

// Keep diagnostic reasons that cannot turn a malformed reply into a final answer.
func invalidReply(reason string) model.Reply {
	switch reason {
	case model.FinishLength, model.FinishToolCalls:
		return model.Reply{FinishReason: reason}
	default:
		return model.Reply{}
	}
}

// Argument strings are passed through for the loop's per-tool validation.
func (c completion) reply() model.Reply {
	if len(c.Choices) != 1 {
		return model.Reply{}
	}
	choice := c.Choices[0]
	m := choice.Message
	if m.Role != "assistant" {
		return invalidReply(choice.FinishReason)
	}
	reply := model.Reply{FinishReason: choice.FinishReason}
	if m.Content != nil {
		reply.Text = *m.Content
	}
	if m.Refusal != "" {
		if len(m.ToolCalls) != 0 {
			return invalidReply(choice.FinishReason)
		}
		reply.Text = m.Refusal
	} else if m.Content == nil && choice.FinishReason == model.FinishStop {
		return model.Reply{}
	}
	for _, call := range m.ToolCalls {
		if call.Type != "function" || call.Function.Name == "" {
			return invalidReply(choice.FinishReason)
		}
		reply.Calls = append(reply.Calls, model.ToolCall{
			ID: call.ID, Name: call.Function.Name, Arguments: json.RawMessage(call.Function.Arguments),
		})
	}
	return reply
}
