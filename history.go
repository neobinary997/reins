package reins

import (
	"errors"
	"fmt"
)

// ErrInvalidHistory indicates malformed conversation entries or unpaired tool calls.
var ErrInvalidHistory = errors.New("reins: invalid history")

func callIDs(calls []ToolCall) (map[string]bool, bool) {
	ids := make(map[string]bool, len(calls))
	for _, call := range calls {
		if call.ID == "" || ids[call.ID] {
			return nil, false
		}
		ids[call.ID] = true
	}
	return ids, true
}

// Each assistant batch must be followed by exactly one result per ID. IDs
// can be reused on later turns. An interrupted run may end on a user message.
func validateHistory(history []Message) error {
	var pending map[string]bool
	for i, message := range history {
		if len(pending) > 0 && message.Role != RoleTool {
			return fmt.Errorf("%w: missing tool result before message %d", ErrInvalidHistory, i)
		}
		switch message.Role {
		case RoleUser:
			if len(message.Calls) != 0 || message.Result != nil {
				return fmt.Errorf("%w: unexpected tool data on user message %d", ErrInvalidHistory, i)
			}
		case RoleAssistant:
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
		case RoleTool:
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
