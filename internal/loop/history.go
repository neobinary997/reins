package loop

import (
	"errors"
	"fmt"
	"slices"

	"github.com/neobinary997/reins/model"
)

// ErrInvalidHistory indicates malformed conversation entries or unpaired tool calls.
var ErrInvalidHistory = errors.New("reins: invalid history")

func callIDs(calls []model.ToolCall) (map[string]bool, bool) {
	ids := make(map[string]bool, len(calls))
	for _, call := range calls {
		if call.ID == "" || ids[call.ID] {
			return nil, false
		}
		ids[call.ID] = true
	}
	return ids, true
}

// ValidateHistory requires one result per call ID in each assistant batch.
// IDs can be reused on later turns. A run may end on a user message.
func ValidateHistory(history []model.Message) error {
	var pending map[string]bool
	for i, message := range history {
		if len(pending) > 0 && message.Role != model.RoleTool {
			return fmt.Errorf("%w: missing tool result before message %d", ErrInvalidHistory, i)
		}
		switch message.Role {
		case model.RoleUser:
			if len(message.Calls) != 0 || message.Result != nil {
				return fmt.Errorf("%w: unexpected tool data on user message %d", ErrInvalidHistory, i)
			}
		case model.RoleAssistant:
			if message.Result != nil {
				return fmt.Errorf("%w: unexpected result on assistant message %d", ErrInvalidHistory, i)
			}
			if len(message.Calls) > 0 {
				var ok bool
				pending, ok = callIDs(message.Calls)
				if !ok {
					return fmt.Errorf("%w: missing or duplicate call ID at message %d", ErrInvalidHistory, i)
				}
			}
		case model.RoleTool:
			if len(message.Calls) != 0 || message.Result == nil || !pending[message.Result.CallID] {
				return fmt.Errorf("%w: unmatched tool result at message %d", ErrInvalidHistory, i)
			}
			delete(pending, message.Result.CallID)
		default:
			return fmt.Errorf("%w: unknown role at message %d", ErrInvalidHistory, i)
		}
	}
	if len(pending) != 0 {
		return fmt.Errorf("%w: missing tool result at end of history", ErrInvalidHistory)
	}
	return nil
}

func cloneDefinitions(defs []model.ToolDefinition) []model.ToolDefinition {
	out := slices.Clone(defs)
	for i := range out {
		out[i].Parameters = slices.Clone(out[i].Parameters)
	}
	return out
}

func cloneCalls(calls []model.ToolCall) []model.ToolCall {
	out := slices.Clone(calls)
	for i := range out {
		out[i].Arguments = slices.Clone(out[i].Arguments)
	}
	return out
}

// CloneMessages isolates nested calls, argument buffers and results.
func CloneMessages(messages []model.Message) []model.Message {
	out := slices.Clone(messages)
	for i := range out {
		out[i].Calls = cloneCalls(out[i].Calls)
		if out[i].Result != nil {
			result := *out[i].Result
			out[i].Result = &result
		}
	}
	return out
}

// CloneRequest isolates mutable fields and omits the streaming callback.
func CloneRequest(req model.Request) model.Request {
	return model.Request{Messages: CloneMessages(req.Messages), Tools: cloneDefinitions(req.Tools), System: req.System}
}
