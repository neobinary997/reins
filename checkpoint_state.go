package reins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"unicode/utf8"

	"github.com/neobinary997/reins/internal/loop"
	"github.com/neobinary997/reins/trace"
)

// Checkpoints are private execution state, independent of the trace schema.
// Arguments use []byte so even malformed JSON and whitespace round-trip.
type checkpoint struct {
	Version    int
	Definition string
	Checked    bool
	Prepared   bool `json:",omitempty"`
	MaxSteps   int
	System     string
	Trace      trace.Run
	History    []storedMessage
	Messages   []storedMessage
	// Nil for direct runs. An empty array denotes a session's first turn.
	Turns []turnIndex
}

type turnIndex struct {
	RunID string
	Count int
}

type storedMessage struct {
	Role   Role
	Text   string
	Calls  []storedCall
	Result *ToolResult
}

type storedCall struct {
	ID, Name  string
	Arguments []byte
}

func storeMessages(src []Message) []storedMessage {
	out := make([]storedMessage, len(src))
	for i, m := range src {
		out[i] = storedMessage{Role: m.Role, Text: m.Text, Result: m.Result}
		for _, call := range m.Calls {
			out[i].Calls = append(out[i].Calls, storedCall{call.ID, call.Name, call.Arguments})
		}
	}
	return out
}

func restoreMessages(src []storedMessage) []Message {
	out := make([]Message, len(src))
	for i, m := range src {
		out[i] = Message{Role: m.Role, Text: m.Text, Result: m.Result}
		for _, call := range m.Calls {
			out[i].Calls = append(out[i].Calls, ToolCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments})
		}
	}
	return out
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (a *Agent) definitionID(revision string, hints bool) string {
	// A byte-level comparison distinguishes an omitted schema from JSON null.
	type definition struct{ Name, Description, Schema []byte }
	var tools []definition
	for _, d := range a.definitions {
		tools = append(tools, definition{[]byte(d.Name), []byte(d.Description), d.Parameters})
	}
	data, _ := json.Marshal(struct {
		Model, Revision []byte
		Tools           []definition
		// Keep the old identity for applications that do not request hints.
		DecisionHint bool `json:",omitempty"`
	}{[]byte(a.model.Name), []byte(revision), tools, hints})
	return digest(data)
}

// JSON replaces malformed UTF-8 in strings. Never publish a checkpoint
// that changes a tool's identity, the model context or policy inputs.
func validText(messages []Message) bool {
	for _, m := range messages {
		if !utf8.ValidString(m.Text) {
			return false
		}
		for _, call := range m.Calls {
			if !utf8.ValidString(call.Name) || !utf8.ValidString(call.ID) {
				return false
			}
		}
		if r := m.Result; r != nil && (!utf8.ValidString(r.CallID) || !utf8.ValidString(r.Content) ||
			!utf8.ValidString(r.ErrorKind) || !utf8.ValidString(r.Source) || !utf8.ValidString(string(r.InterruptedBy))) {
			return false
		}
	}
	return true
}

func (a *Agent) save(ctx context.Context, x *loop.Execution, opts RunOptions, session *Session) (*Pause, error) {
	if !utf8.ValidString(x.System) || !validText(x.History) || !validText(x.Messages) {
		return nil, ErrInvalidCheckpoint
	}
	for key, value := range x.Trace.Metadata {
		if !utf8.ValidString(key) || !utf8.ValidString(value) {
			return nil, ErrInvalidCheckpoint
		}
	}
	state := checkpoint{
		Version: 1, Definition: a.definitionID(opts.Revision, opts.DecisionHint != nil), Checked: x.CheckTool != nil, Prepared: x.PrepareMessages != nil,
		MaxSteps: x.MaxSteps, System: x.System, Trace: x.Trace,
		History: storeMessages(x.History), Messages: storeMessages(x.Messages),
	}
	// A v1 reader would ignore the limit and resume unbounded.
	if x.Trace.MaxTokens > 0 {
		state.Version = 2
	}
	if session != nil {
		state.Turns = make([]turnIndex, len(session.turns))
		for i, turn := range session.turns {
			state.Turns[i] = turnIndex{turn.RunID, len(turn.Messages)}
		}
	}
	data, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	id := digest(data)
	pause, err := state.validate(id, x.Messages)
	if err != nil {
		return nil, err
	}
	if err := opts.Checkpoints.Save(ctx, id, data); err != nil {
		return nil, err
	}
	return &pause, nil
}

// Validate the cursor against the complete sequence of accepted batches.
// A pending batch has exactly one contiguous prefix of paired results.
func (c *checkpoint) validate(id string, messages []Message) (Pause, error) {
	r := c.Trace
	if (c.Version != 1 || r.MaxTokens != 0) && (c.Version != 2 || r.MaxTokens <= 0) {
		return Pause{}, ErrInvalidCheckpoint
	}
	if r.Version != 1 || r.Status != trace.Paused || r.ID == "" || r.AgentID == "" ||
		!r.EndedAt.IsZero() || len(r.Steps) == 0 || len(r.Steps) > c.MaxSteps ||
		len(messages) == 0 || messages[0].Role != RoleUser || messages[0].Result != nil || len(messages[0].Calls) != 0 {
		return Pause{}, ErrInvalidCheckpoint
	}
	last := len(r.Steps) - 1
	pause := Pause{ID: id, RunID: r.ID, StepID: r.Steps[last].ID}
	pos := 1
	for i, step := range r.Steps {
		// Steering may insert user messages between complete batches.
		for i > 0 && pos < len(messages) && messages[pos].Role == RoleUser {
			if len(messages[pos].Calls) != 0 || messages[pos].Result != nil {
				return Pause{}, ErrInvalidCheckpoint
			}
			pos++
		}
		waiting := i == last && r.StopReason == trace.AwaitingApproval
		if step.Number != i+1 || step.RunID != r.ID || step.ID != fmt.Sprintf("%s/%d", r.ID, i+1) ||
			step.ModelCall.StepID != step.ID || step.ModelCall.Status != trace.Succeeded ||
			step.ModelCall.FinishReason != FinishToolCalls || pos >= len(messages) ||
			(waiting && step.Status != trace.Paused) || (!waiting && step.Status != trace.Succeeded) {
			return Pause{}, ErrInvalidCheckpoint
		}
		m := messages[pos]
		pos++
		if m.Role != RoleAssistant || m.Result != nil || len(m.Calls) == 0 || len(m.Calls) != len(step.ToolCalls) {
			return Pause{}, ErrInvalidCheckpoint
		}
		ids := make(map[string]bool, len(m.Calls))
		for j, call := range m.Calls {
			record := step.ToolCalls[j]
			if call.ID == "" || ids[call.ID] || record.CallID != call.ID || record.Name != call.Name || record.StepID != step.ID {
				return Pause{}, ErrInvalidCheckpoint
			}
			ids[call.ID] = true
			if record.Status == trace.Pending {
				if !waiting || !record.StartedAt.IsZero() || !record.EndedAt.IsZero() {
					return Pause{}, ErrInvalidCheckpoint
				}
				if pause.Call == nil {
					if record.Approval != "pending" || !c.Checked || !json.Valid(call.Arguments) {
						return Pause{}, ErrInvalidCheckpoint
					}
					call.Arguments = slices.Clone(call.Arguments)
					pause.Call = &call
				} else if record.Approval != "" {
					return Pause{}, ErrInvalidCheckpoint
				}
				continue
			}
			if pause.Call != nil || pos >= len(messages) ||
				(record.Status != trace.Succeeded && record.Status != trace.Rejected && record.Status != trace.Failed) {
				return Pause{}, ErrInvalidCheckpoint
			}
			result := messages[pos]
			pos++
			if result.Role != RoleTool || len(result.Calls) != 0 || result.Result == nil ||
				result.Result.CallID != call.ID || result.Result.ErrorKind != record.ErrorKind || result.Result.Source != record.ResultSource {
				return Pause{}, ErrInvalidCheckpoint
			}
		}
	}
	if pos != len(messages) || (pause.Call == nil && (r.StopReason != trace.StepPaused || len(r.Steps) >= c.MaxSteps || loop.TokenStop(r) != "")) {
		return Pause{}, ErrInvalidCheckpoint
	}
	return pause, nil
}

type restoredRun struct {
	state     checkpoint
	execution loop.Execution
	pause     Pause
	turns     []Turn
}

func loadRun(ctx context.Context, store CheckpointStore, id string) (*restoredRun, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: missing checkpoint store", ErrInvalidCheckpoint)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := store.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	var c checkpoint
	if digest(data) != id || json.Unmarshal(data, &c) != nil {
		return nil, ErrInvalidCheckpoint
	}
	x := loop.Execution{MaxSteps: c.MaxSteps, System: c.System, Trace: c.Trace,
		History: restoreMessages(c.History), Messages: restoreMessages(c.Messages)}
	pause, err := c.validate(id, x.Messages)
	if err != nil || loop.ValidateHistory(x.History) != nil {
		return nil, ErrInvalidCheckpoint
	}
	run := &restoredRun{state: c, execution: x, pause: pause}
	if c.Turns != nil {
		history := x.History
		for _, index := range c.Turns {
			if index.Count <= 0 || index.Count > len(history) || index.RunID == "" ||
				loop.ValidateHistory(history[:index.Count]) != nil {
				return nil, ErrInvalidCheckpoint
			}
			run.turns = append(run.turns, Turn{RunID: index.RunID, Messages: history[:index.Count:index.Count]})
			history = history[index.Count:]
		}
		if len(history) != 0 {
			return nil, ErrInvalidCheckpoint
		}
	}
	return run, nil
}

func (a *Agent) resume(ctx context.Context, id string, decision Decision, opts RunOptions, session *Session) (Result, error) {
	opts.ParallelTools = slices.Clone(opts.ParallelTools)
	run, err := loadRun(ctx, opts.Checkpoints, id)
	if err != nil {
		return Result{}, err
	}
	c := run.state
	if opts.ToolParallelism < 0 || (session != nil) != (c.Turns != nil) || c.Definition != a.definitionID(opts.Revision, opts.DecisionHint != nil) ||
		(c.Checked && opts.CheckTool == nil) || (c.Prepared && opts.PrepareMessages == nil) || len(opts.History) > 0 ||
		(opts.MaxTokens != 0 && opts.MaxTokens != c.Trace.MaxTokens) ||
		(opts.System != "" && opts.System != c.System) || (opts.MaxSteps != 0 && opts.MaxSteps != c.MaxSteps) ||
		(opts.Metadata != nil && !maps.Equal(opts.Metadata, c.Trace.Metadata)) {
		return Result{}, fmt.Errorf("%w: incompatible agent or run options", ErrInvalidCheckpoint)
	}
	call := run.pause.Call
	if (call == nil && decision != Continue && decision != Cancel) || (call != nil && (a.tools[call.Name] == nil || (decision != Approve && decision != Reject && decision != Cancel))) {
		return Result{}, fmt.Errorf("%w: incompatible decision", ErrInvalidCheckpoint)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err := opts.Checkpoints.Claim(ctx, id); err != nil {
		return Result{}, err
	}
	if session != nil {
		session.mu.Lock()
		session.turns = run.turns
		session.mu.Unlock()
	}
	return a.drive(ctx, &run.execution, opts, session, "", decision)
}
