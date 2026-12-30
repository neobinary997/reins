package reins

import (
	"context"
	"slices"
	"sync"
)

// Steering queues user messages for the next model decision after a tool
// batch. Use one queue per run, including its resumes. The zero value is
// ready for concurrent use. Do not copy a Steering after first use.
type Steering struct {
	mu    sync.Mutex
	items []*string
}

// Submit queues text and returns a function that withdraws just this entry.
// Withdrawal succeeds only while the message is still pending.
func (q *Steering) Submit(text string) func() bool {
	q.mu.Lock()
	q.items = append(q.items, &text)
	q.mu.Unlock()
	return func() bool {
		q.mu.Lock()
		defer q.mu.Unlock()
		i := slices.Index(q.items, &text)
		if i < 0 {
			return false
		}
		q.items = slices.Delete(q.items, i, i+1)
		return true
	}
}

// Pending returns a snapshot of messages not yet handed to a model decision.
func (q *Steering) Pending() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]string, len(q.items))
	for i, item := range q.items {
		out[i] = *item
	}
	return out
}

func (q *Steering) take(ctx context.Context) ([]Message, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]Message, len(q.items))
	for i, item := range q.items {
		out[i] = Message{Role: RoleUser, Text: *item}
	}
	q.items = nil
	return out, nil
}
