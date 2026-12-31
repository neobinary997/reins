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
	// Pause is non-nil only after durable suspension. Messages are returned
	// once, on terminal completion or interruption of the run.
	Pause *Pause `json:"-"`
}

// ErrInvalidResponse indicates that the model did not provide a usable reply.
var ErrInvalidResponse = loop.ErrInvalidResponse

// ErrInvalidHistory indicates malformed conversation entries or unpaired tool calls.
var ErrInvalidHistory = loop.ErrInvalidHistory

const defaultMaxSteps = 20

// RunOptions configures one invocation without changing the agent.
type RunOptions struct {
	// PrepareMessages optionally transforms a private request snapshot before
	// each decision. Return paired messages. Pending steering is appended
	// after preparation. The complete conversation remains in history.
	PrepareMessages func(context.Context, Request) ([]Message, error)
	// DecisionHint optionally adds a trusted system instruction for one
	// decision after successful message preparation. New steering takes
	// precedence and suppresses the hint. Restore the callback on resume.
	DecisionHint func(context.Context, DecisionInput) string
	// Steering supplies additional user messages between tool batches and
	// model decisions. Pending messages stay with the caller across pauses.
	Steering *Steering
	// MaxSteps limits model decisions. Zero selects the default of 20.
	MaxSteps int
	// MaxTokens limits cumulative input plus output tokens across attempts.
	// Zero disables the limit. Exhausted or incomplete usage prevents the
	// next decision, after processing the current reply and its tools.
	// A single decision can exceed the threshold. Resume inherits it.
	MaxTokens int64
	// ToolParallelism bounds overlapping calls within a batch. Zero or one
	// keeps serial dispatch. Only consecutive names listed in ParallelTools
	// can overlap. They must be independent and safe for concurrent use.
	ToolParallelism int
	ParallelTools   []string
	// CheckTool receives an isolated request before execution. False denies
	// the call. Return ErrApprovalRequired to request human approval.
	// Other errors stop the run without executing the call.
	CheckTool func(context.Context, ToolCall) (bool, error)
	// RejectionReason optionally supplies model-visible text for a denied
	// call. Manual is true only for a human Reject decision. The returned
	// text becomes part of the conversation, including future model inputs.
	RejectionReason func(ctx context.Context, call ToolCall, manual bool) string
	// Checkpoints enables durable pauses. The store receives raw content.
	Checkpoints CheckpointStore
	// PauseAfterStep saves after a tool batch if another decision remains.
	PauseAfterStep bool
	// Revision binds checkpoints to an application-defined implementation
	// or policy version, in addition to model name and tool definitions.
	Revision string
	// Observe receives events synchronously in run order, even during shutdown.
	Observe func(context.Context, Event)
	// OnToolProgress receives explicit partial output synchronously, serialized
	// with Observe and other progress callbacks for this run.
	OnToolProgress func(context.Context, ToolProgress)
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

// RunWith executes a task with per-run options. Exhausting a step or token budget is
// a controlled stop, reported by Trace.StopReason rather than a Go error.
// When Result.Pause is present, continue this run with Resume.
func (a *Agent) RunWith(ctx context.Context, input string, opts RunOptions) (Result, error) {
	opts.History = loop.CloneMessages(opts.History)
	if err := loop.ValidateHistory(opts.History); err != nil {
		return Result{}, err
	}
	return a.run(ctx, input, opts, nil)
}

func (a *Agent) run(ctx context.Context, input string, opts RunOptions, session *Session) (Result, error) {
	opts.ParallelTools = slices.Clone(opts.ParallelTools)
	if opts.PauseAfterStep && opts.Checkpoints == nil {
		return Result{}, errors.New("reins: PauseAfterStep requires a checkpoint store")
	}
	if opts.ToolParallelism < 0 {
		return Result{}, errors.New("reins: ToolParallelism must not be negative")
	}
	if opts.MaxTokens < 0 {
		return Result{}, errors.New("reins: MaxTokens must not be negative")
	}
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
		MaxSteps: opts.MaxSteps, History: opts.History, System: opts.System,
		Trace: trace.Run{
			Record:  trace.Record{ID: id, StartedAt: time.Now(), Status: trace.Running},
			Version: 1, AgentID: a.id, MaxTokens: opts.MaxTokens, Metadata: maps.Clone(opts.Metadata),
		},
	}
	return a.drive(ctx, &x, opts, session, input, "")
}

func (a *Agent) drive(ctx context.Context, x *loop.Execution, opts RunOptions, session *Session, input string, decision Decision) (Result, error) {
	// A nested run must not report through its caller's active tool.
	if ctx.Value(progressKey{}) != nil {
		ctx = context.WithValue(ctx, progressKey{}, struct{}{})
	}
	x.Model, x.Definitions, x.Tools = a.model, a.definitions, a.tools
	x.CheckTool, x.Observe, x.Capture = opts.CheckTool, opts.Observe, opts.Capture
	x.PauseAfterStep = opts.PauseAfterStep
	x.PrepareMessages = opts.PrepareMessages
	x.DecisionHint = opts.DecisionHint
	if opts.Steering != nil {
		x.TakeSteering = opts.Steering.take
	}
	if opts.OnToolProgress != nil {
		installProgress(x, opts)
	}
	x.RejectionReason = opts.RejectionReason
	x.ToolParallelism, x.ParallelTools = opts.ToolParallelism, opts.ParallelTools
	var pause *Pause
	if opts.Checkpoints != nil {
		x.Save = func(ctx context.Context) error {
			var err error
			pause, err = a.save(ctx, x, opts, session)
			return err
		}
	}
	if onText := opts.OnTextDelta; onText != nil {
		id := x.Trace.ID
		x.OnTextDelta = func(stepID, text string) {
			onText(ctx, TextDelta{RunID: id, StepID: stepID, Text: text})
		}
	}
	var err error
	if decision == Cancel {
		err = x.CancelPaused(ctx)
	} else if x.Trace.Status == trace.Paused {
		err = x.Resume(ctx, decision == Approve)
	} else {
		err = x.Run(ctx, input)
	}
	result := Result{Output: x.Output, Trace: x.Trace, Usage: x.Trace.Summary().Usage, Pause: pause}
	if pause == nil {
		result.Messages = x.Messages
	}
	return result, err
}
