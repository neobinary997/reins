package reins

import "github.com/neobinary997/reins/model"

// The root API and provider adapters use the same model types.
type (
	Model          = model.Model
	Request        = model.Request
	DecisionInput  = model.DecisionInput
	Reply          = model.Reply
	Attempt        = model.Attempt
	Role           = model.Role
	Message        = model.Message
	ToolDefinition = model.ToolDefinition
	ToolCall       = model.ToolCall
	ToolResult     = model.ToolResult
)

const (
	RoleUser      = model.RoleUser
	RoleAssistant = model.RoleAssistant
	RoleTool      = model.RoleTool

	FinishStop      = model.FinishStop
	FinishToolCalls = model.FinishToolCalls
	FinishLength    = model.FinishLength
)
