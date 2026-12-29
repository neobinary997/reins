package reins

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// ToolDefinition describes a tool to the model. Parameters is an optional JSON schema.
type ToolDefinition struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// Tool pairs a model-visible definition with an application callback.
// Execute validates the arguments against its own requirements.
type Tool struct {
	Definition ToolDefinition
	Execute    func(context.Context, json.RawMessage) (string, error)
}

func (a *Agent) register(tool Tool) error {
	def := tool.Definition
	if def.Name == "" || tool.Execute == nil {
		return fmt.Errorf("reins: tool name and Execute are required")
	}
	if _, exists := a.tools[def.Name]; exists {
		return fmt.Errorf("reins: duplicate tool %q", def.Name)
	}
	if def.Parameters != nil && !json.Valid(def.Parameters) {
		return fmt.Errorf("reins: invalid parameters JSON for tool %q", def.Name)
	}
	def.Parameters = slices.Clone(def.Parameters)
	tool.Definition = def
	a.definitions = append(a.definitions, def)
	a.tools[def.Name] = tool
	return nil
}

func cloneDefinitions(defs []ToolDefinition) []ToolDefinition {
	out := slices.Clone(defs)
	for i := range out {
		out[i].Parameters = slices.Clone(out[i].Parameters)
	}
	return out
}
