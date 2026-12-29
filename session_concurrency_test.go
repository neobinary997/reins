package reins_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neobinary997/reins"
)

type sessionWaitContext struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (c *sessionWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

type sessionOutcome struct {
	result reins.Result
	err    error
}

func awaitSessionSignal[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-ctx.Done():
		t.Fatal("timed out waiting for session")
		var zero T
		return zero
	}
}

func TestSessionConcurrency(t *testing.T) {
	for _, scenario := range []string{"serial", "cancel queued", "parallel"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			started := make(chan struct{})
			release := make(chan struct{})
			requests := make(chan []reins.Message, 1)
			var calls, events atomic.Int32
			agent, err := reins.New(reins.Model{Name: "script", Generate: func(ctx context.Context, req reins.Request) (reins.Reply, error) {
				calls.Add(1)
				input := req.Messages[len(req.Messages)-1].Text
				if input == "first" {
					close(started)
					select {
					case <-release:
					case <-ctx.Done():
						return reins.Reply{}, ctx.Err()
					}
				} else {
					select {
					case requests <- req.Messages:
					case <-ctx.Done():
						return reins.Reply{}, ctx.Err()
					}
				}
				return reins.Reply{Text: "answer to " + input, FinishReason: reins.FinishStop}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			first, second := agent.NewSession(), agent.NewSession()
			if scenario != "parallel" {
				second = first
			}
			one, two := make(chan sessionOutcome, 1), make(chan sessionOutcome, 1)
			go func() {
				result, err := first.Run(ctx, "first")
				one <- sessionOutcome{result, err}
			}()
			awaitSessionSignal(t, ctx, started)
			queued, stop := context.WithCancel(ctx)
			defer stop()
			waiting := &sessionWaitContext{Context: queued, waiting: make(chan struct{})}
			go func() {
				result, err := second.RunWith(waiting, "second", reins.RunOptions{Observe: func(context.Context, reins.Event) { events.Add(1) }})
				two <- sessionOutcome{result, err}
			}()
			if scenario != "parallel" {
				awaitSessionSignal(t, ctx, waiting.waiting)
				if calls.Load() != 1 || events.Load() != 0 {
					t.Fatal("queued run started before first run finished")
				}
			}
			if scenario == "cancel queued" {
				stop()
			}
			var next sessionOutcome
			if scenario != "serial" {
				next = awaitSessionSignal(t, ctx, two)
			}
			close(release)
			previous := awaitSessionSignal(t, ctx, one)
			if previous.err != nil {
				t.Fatal(previous.err)
			}
			if scenario == "serial" {
				next = awaitSessionSignal(t, ctx, two)
			}
			history := first.History()
			if len(history) == 0 || history[0].RunID != previous.result.Trace.ID || !reflect.DeepEqual(history[0].Messages, previous.result.Messages) {
				t.Fatalf("unexpected first turn: %+v", history)
			}
			if scenario == "cancel queued" {
				if !errors.Is(next.err, context.Canceled) || next.result.Trace.ID != "" || calls.Load() != 1 || events.Load() != 0 || len(history) != 1 {
					t.Fatalf("queued cancellation: result %+v, error %v, calls %d, events %d, history %+v", next.result, next.err, calls.Load(), events.Load(), history)
				}
				return
			}
			want := []reins.Message{{Role: reins.RoleUser, Text: "second"}}
			if scenario == "serial" {
				want = []reins.Message{
					{Role: reins.RoleUser, Text: "first"},
					{Role: reins.RoleAssistant, Text: "answer to first"},
					{Role: reins.RoleUser, Text: "second"},
				}
				if len(history) != 2 {
					t.Fatalf("unexpected history: %+v", history)
				}
			} else if len(history) != 1 || len(second.History()) != 1 {
				t.Fatal("sessions shared history")
			}
			if next.err != nil {
				t.Fatal(next.err)
			}
			if got := awaitSessionSignal(t, ctx, requests); !reflect.DeepEqual(got, want) {
				t.Fatalf("second request: got %+v, want %+v", got, want)
			}
			turns := second.History()
			last := turns[len(turns)-1]
			if last.RunID != next.result.Trace.ID || !reflect.DeepEqual(last.Messages, next.result.Messages) {
				t.Fatalf("unexpected second turn: %+v", last)
			}
		})
	}
}
