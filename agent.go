package reins

import (
	"crypto/rand"
	"encoding/hex"
	"errors"

	"github.com/neobinary997/reins/trace"
)

// Agent holds a reusable definition. Each Run owns its conversation and trace.
type Agent struct {
	id          string
	model       Model
	definitions []ToolDefinition
	tools       map[string]Tool
}

// New validates the agent definition.
func New(model Model, tools ...Tool) (*Agent, error) {
	if model.Name == "" || model.Generate == nil {
		return nil, errors.New("reins: model name and Generate are required")
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	a := &Agent{id: id, model: model, tools: make(map[string]Tool, len(tools))}
	for _, tool := range tools {
		if err := a.register(tool); err != nil {
			return nil, err
		}
	}
	return a, nil
}

func newID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

// Result contains the available output, new conversation entries and execution facts.
type Result struct {
	Output   string
	Messages []Message
	Trace    trace.Run
	Usage    trace.Usage
}

// ErrInvalidResponse indicates that the model did not provide a usable reply.
var ErrInvalidResponse = errors.New("reins: invalid model response")
