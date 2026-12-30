package reins_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/neobinary997/reins"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func ExampleReportToolProgress() {
	tool, err := reins.NewTool("lookup", "Lookup", func(ctx context.Context, _ struct{}) (string, error) {
		reins.ReportToolProgress(ctx, "checking availability")
		return "available", nil
	})
	if err != nil {
		panic(err)
	}
	a, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "a", Name: "lookup", Arguments: json.RawMessage("{}")}}}, nil
	}}, tool)
	if err != nil {
		panic(err)
	}
	result, err := a.RunWith(context.Background(), "lookup", reins.RunOptions{MaxSteps: 1, OnToolProgress: func(_ context.Context, p reins.ToolProgress) { fmt.Println(p.CallID, p.Text) }})
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Messages[2].Result.Content)
	// Output:
	// a checking availability
	// available
}

func TestToolProgress(t *testing.T) {
	for _, stop := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		entered, release := make(chan struct{}), make(chan struct{})
		var count atomic.Int32
		var events []string
		var held context.Context
		var notices []reins.ToolProgress
		a, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "a", Name: "read", Arguments: json.RawMessage("1")}, {ID: "b", Name: "read", Arguments: json.RawMessage("2")}}}, nil
		}}, reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
			if raw[0] == '1' {
				held = ctx
			}
			reins.ReportToolProgress(ctx, "private "+string(raw))
			count.Add(1)
			return "done", nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan reins.Result, 1)
		go func() {
			r, _ := a.RunWith(ctx, "read", reins.RunOptions{ToolParallelism: 2, ParallelTools: []string{"read"}, MaxSteps: 1,
				Observe: func(_ context.Context, e reins.Event) { events = append(events, string(e.Kind)) },
				OnToolProgress: func(_ context.Context, p reins.ToolProgress) {
					events = append(events, p.CallID)
					notices = append(notices, p)
					if len(notices) == 1 {
						close(entered)
						select {
						case <-release:
						case <-ctx.Done():
						}
					}
				}})
			done <- r
		}()
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if count.Load() != 0 {
			t.Fatal("consumer bypassed")
		}
		if stop {
			cancel()
		}
		close(release)
		r := <-done
		if held != nil {
			reins.ReportToolProgress(held, "late")
		}
		cancel()
		want := 2
		if stop {
			want = 1
		}
		if len(notices) != want {
			t.Fatalf("events %v notices %+v", events, notices)
		}
		seen := map[string]bool{}
		for _, p := range notices {
			if p.RunID != r.Trace.ID || p.StepID != r.Trace.Steps[0].ID || p.Name != "read" || seen[p.CallID] || !map[string]bool{"a:private 1": true, "b:private 2": true}[p.CallID+":"+p.Text] {
				t.Fatalf("bad progress: %+v", p)
			}
			seen[p.CallID] = true
		}
		data, err := json.Marshal(r)
		if err != nil || strings.Contains(string(data), "private") || (!stop && r.Messages[2].Result.Content != "done") {
			t.Fatalf("progress leaked: %s %v", data, err)
		}
	}
}

func TestNestedToolProgress(t *testing.T) {
	for _, listen := range []bool{true, false} {
		var outer, inner []string
		newAgent := func(execute func(context.Context, json.RawMessage) (string, error)) *reins.Agent {
			a, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
				return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "one", Name: "run", Arguments: json.RawMessage("{}")}}}, nil
			}}, reins.Tool{Definition: reins.ToolDefinition{Name: "run"}, Execute: execute})
			if err != nil {
				t.Fatal(err)
			}
			return a
		}
		child := newAgent(func(ctx context.Context, _ json.RawMessage) (string, error) {
			reins.ReportToolProgress(ctx, "private child")
			return "", nil
		})
		parent := newAgent(func(ctx context.Context, _ json.RawMessage) (string, error) {
			opts := reins.RunOptions{MaxSteps: 1}
			if listen {
				opts.OnToolProgress = func(_ context.Context, p reins.ToolProgress) { inner = append(inner, p.Text) }
			}
			if _, err := child.RunWith(ctx, "child", opts); err != nil {
				t.Fatal(err)
			}
			reins.ReportToolProgress(ctx, "parent")
			return "", nil
		})
		_, err := parent.RunWith(context.Background(), "parent", reins.RunOptions{MaxSteps: 1, OnToolProgress: func(_ context.Context, p reins.ToolProgress) { outer = append(outer, p.Text) }})
		if err != nil || strings.Join(outer, ",") != "parent" || listen != (strings.Join(inner, ",") == "private child") {
			t.Fatalf("listen=%v outer=%v inner=%v err=%v", listen, outer, inner, err)
		}
	}
}
