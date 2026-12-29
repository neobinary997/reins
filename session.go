package reins

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/neobinary997/reins/internal/loop"
)

// Turn contains the new messages from one run, including an interrupted run.
// RunID links the messages to the trace retained by the caller.
type Turn struct {
	RunID    string
	Messages []Message
}

// Session serializes runs on one conversation. Create it with Agent.NewSession.
// It retains completed turns in memory, not traces. Do not copy a Session.
type Session struct {
	agent   *Agent
	gate    chan struct{}
	pending string

	// The gate protects the full run. This lock only publishes completed
	// turns so History can also be read from inside callbacks.
	mu    sync.Mutex
	turns []Turn
}

// NewSession starts an empty conversation with this agent.
func (a *Agent) NewSession() *Session {
	return &Session{agent: a, gate: make(chan struct{}, 1)}
}

// History returns an independent snapshot of all committed turns.
func (s *Session) History() []Turn {
	s.mu.Lock()
	turns := s.turns
	s.mu.Unlock()

	// Published entries are immutable. Copy the nested data outside the lock.
	out := make([]Turn, len(turns))
	for i, turn := range turns {
		out[i] = Turn{RunID: turn.RunID, Messages: loop.CloneMessages(turn.Messages)}
	}
	return out
}

// Run continues this conversation using the agent's default options.
func (s *Session) Run(ctx context.Context, input string) (Result, error) {
	return s.RunWith(ctx, input, RunOptions{})
}

// RunWith waits for exclusive access, runs with the committed history and
// appends the new messages once the run terminates. A paused run must be
// resumed first. Cancellation while waiting starts no run.
// Callbacks must not synchronously run the same session again.
func (s *Session) RunWith(ctx context.Context, input string, opts RunOptions) (Result, error) {
	if err := s.enter(ctx, opts); err != nil {
		return Result{}, err
	}
	defer func() { <-s.gate }()
	if s.pending != "" {
		return Result{}, ErrSessionPaused
	}
	opts.History = nil
	for _, turn := range s.turns {
		opts.History = append(opts.History, turn.Messages...)
	}
	result, err := s.agent.run(ctx, input, opts, s)
	s.commit(result)
	return result, err
}

// Resume continues the pending run, or restores it and its prior turns in an
// empty session. Until the run terminates, History contains only prior turns.
func (s *Session) Resume(ctx context.Context, id string, decision Decision, opts RunOptions) (Result, error) {
	if err := s.enter(ctx, opts); err != nil {
		return Result{}, err
	}
	defer func() { <-s.gate }()
	if s.pending != id && (s.pending != "" || len(s.turns) != 0) {
		return Result{}, ErrInvalidCheckpoint
	}
	result, err := s.agent.resume(ctx, id, decision, opts, s)
	s.commit(result)
	return result, err
}

func (s *Session) enter(ctx context.Context, opts RunOptions) error {
	if s.agent == nil {
		return errors.New("reins: create a session with Agent.NewSession")
	}
	if len(opts.History) > 0 {
		return fmt.Errorf("%w: session manages its own history", ErrInvalidHistory)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case s.gate <- struct{}{}:
	}
	// Cancellation and admission may become ready together.
	if err := ctx.Err(); err != nil {
		<-s.gate
		return err
	}

	return nil
}

func (s *Session) commit(result Result) {
	if result.Pause != nil {
		s.pending = result.Pause.ID
	} else if result.Trace.ID != "" {
		s.pending = ""
		turn := Turn{RunID: result.Trace.ID, Messages: loop.CloneMessages(result.Messages)}
		s.mu.Lock()
		s.turns = append(s.turns, turn)
		s.mu.Unlock()
	}
}
