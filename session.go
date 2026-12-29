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
	agent *Agent
	gate  chan struct{}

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
// appends the new messages once. Cancellation while waiting starts no run.
// Callbacks must not synchronously run the same session again.
func (s *Session) RunWith(ctx context.Context, input string, opts RunOptions) (Result, error) {
	if s.agent == nil {
		return Result{}, errors.New("reins: create a session with Agent.NewSession")
	}
	if len(opts.History) > 0 {
		return Result{}, fmt.Errorf("%w: session manages its own history", ErrInvalidHistory)
	}
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case s.gate <- struct{}{}:
		defer func() { <-s.gate }()
	}
	// Cancellation and admission may become ready together.
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	opts.History = nil
	for _, turn := range s.turns {
		opts.History = append(opts.History, turn.Messages...)
	}
	result, err := s.agent.run(ctx, input, opts)
	if result.Trace.ID != "" {
		turn := Turn{RunID: result.Trace.ID, Messages: loop.CloneMessages(result.Messages)}
		s.mu.Lock()
		s.turns = append(s.turns, turn)
		s.mu.Unlock()
	}
	return result, err
}
