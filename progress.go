package reins

import (
	"context"
	"sync"

	"github.com/neobinary997/reins/internal/loop"
)

// ToolProgress is a transient update from an executing tool. Text can contain
// sensitive partial output. It is never appended to the trace or conversation.
type ToolProgress struct {
	RunID, StepID, CallID, Name string
	Text                        string
}

type progressKey struct{}

// ReportToolProgress synchronously publishes text during Execute. It does
// nothing outside an active tool, after cancellation or without a listener.
func ReportToolProgress(ctx context.Context, text string) {
	if send, ok := ctx.Value(progressKey{}).(func(string)); ok && text != "" && ctx.Err() == nil {
		send(text)
	}
}

func installProgress(x *loop.Execution, opts RunOptions) {
	var mu sync.Mutex
	if opts.Observe != nil {
		x.Observe = func(ctx context.Context, e Event) {
			mu.Lock()
			defer mu.Unlock()
			opts.Observe(ctx, e)
		}
	}
	x.ToolContext = func(ctx context.Context, stepID string, call ToolCall) (context.Context, func()) {
		active := true
		p := ToolProgress{RunID: x.Trace.ID, StepID: stepID, CallID: call.ID, Name: call.Name}
		send := func(text string) {
			mu.Lock()
			defer mu.Unlock()
			if active && ctx.Err() == nil {
				p.Text = text
				opts.OnToolProgress(ctx, p)
			}
		}
		return context.WithValue(ctx, progressKey{}, send), func() { mu.Lock(); active = false; mu.Unlock() }
	}
}
