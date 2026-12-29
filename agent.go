package reins

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/neobinary997/reins/internal/loop"
	"github.com/neobinary997/reins/trace"
)

// Agent holds a reusable definition. Each Run owns its conversation and trace.
type Agent struct {
	id          string
	model       Model
	definitions []ToolDefinition
	tools       map[string]loop.Execute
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
	a := &Agent{id: id, model: model, tools: make(map[string]loop.Execute, len(tools))}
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

// Tool pairs a model-visible definition with an application callback.
// Execute validates the arguments against its own requirements. Its returned
// content is visible to the model, including on failure. Raw errors are not.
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
	a.definitions = append(a.definitions, def)
	a.tools[def.Name] = tool.Execute
	return nil
}

// Result contains the available output, new conversation entries and execution facts.
type Result struct {
	Output   string
	Messages []Message
	Trace    trace.Run
	Usage    trace.Usage
}

// ErrInvalidResponse indicates that the model did not provide a usable reply.
var ErrInvalidResponse = loop.ErrInvalidResponse

// ErrInvalidHistory indicates malformed conversation entries or unpaired tool calls.
var ErrInvalidHistory = loop.ErrInvalidHistory

const defaultMaxSteps = 20

// RunOptions configures one invocation without changing the agent.
type RunOptions struct {
	// MaxSteps limits model decisions. Zero selects the default of 20.
	MaxSteps int
	// CheckTool receives an isolated request before execution. False denies
	// the call. A non-nil error stops the run without executing the call.
	CheckTool func(context.Context, ToolCall) (bool, error)
	// Observe receives events synchronously in run order, even during shutdown.
	Observe func(context.Context, Event)
	// OnTextDelta receives raw text synchronously, including text before tool
	// calls. If the adapter emits nothing, a successful step delivers its text
	// once. Only Result.Messages and Result.Output contain accepted replies.
	OnTextDelta func(context.Context, TextDelta)
	// Capture is trusted with raw content. Return a zero Content to omit an
	// item. By default no raw content is collected.
	Capture func(context.Context, CaptureItem) trace.Content
	// Metadata is copied verbatim into the run. Use only non-sensitive labels.
	Metadata map[string]string
	// System supplies the instructions for every model request in this run.
	System string
	// History supplies previous messages for a direct Agent.RunWith call.
	// Result.Messages contains only the new messages. Sessions manage their own history.
	History []Message
}

// Run executes up to 20 model decisions synchronously. Each decision includes all
// requested tools. An error after startup includes the partial result.
func (a *Agent) Run(ctx context.Context, input string) (Result, error) {
	return a.RunWith(ctx, input, RunOptions{})
}

// RunWith executes a task with per-run options. Exhausting the step budget is
// a controlled stop, reported by Trace.StopReason rather than a Go error.
func (a *Agent) RunWith(ctx context.Context, input string, opts RunOptions) (Result, error) {
	opts.History = loop.CloneMessages(opts.History)
	if err := loop.ValidateHistory(opts.History); err != nil {
		return Result{}, err
	}
	return a.run(ctx, input, opts)
}

func (a *Agent) run(ctx context.Context, input string, opts RunOptions) (Result, error) {
	if opts.MaxSteps < 0 {
		return Result{}, errors.New("reins: MaxSteps must not be negative")
	}
	if opts.MaxSteps == 0 {
		opts.MaxSteps = defaultMaxSteps
	}
	id, err := newID()
	if err != nil {
		return Result{}, err
	}
	x := loop.Execution{
		Model: a.model, Definitions: a.definitions, Tools: a.tools,
		MaxSteps: opts.MaxSteps, History: opts.History, System: opts.System,
		CheckTool: opts.CheckTool, Observe: opts.Observe, Capture: opts.Capture,
		Trace: trace.Run{
			Record:  trace.Record{ID: id, StartedAt: time.Now(), Status: trace.Running},
			Version: 1, AgentID: a.id, Metadata: maps.Clone(opts.Metadata),
		},
	}
	if onText := opts.OnTextDelta; onText != nil {
		x.OnTextDelta = func(stepID, text string) {
			onText(ctx, TextDelta{RunID: id, StepID: stepID, Text: text})
		}
	}
	err = x.Run(ctx, input)
	return Result{Output: x.Output, Messages: x.Messages, Trace: x.Trace, Usage: x.Trace.Summary().Usage}, err
}
