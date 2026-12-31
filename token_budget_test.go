package reins_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func ExampleAgent_RunWith_tokenBudget() {
	agent, err := reins.New(reins.Model{Name: "example", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		input, output := int64(70), int64(30)
		return reins.Reply{FinishReason: reins.FinishStop, Text: "done",
			Attempts: []reins.Attempt{{InputTokens: &input, OutputTokens: &output}}}, nil
	}})
	if err != nil {
		panic(err)
	}
	r, err := agent.RunWith(context.Background(), "finish", reins.RunOptions{MaxTokens: 100})
	if err != nil {
		panic(err)
	}
	fmt.Println(r.Output, r.Trace.StopReason, r.Usage.InputTokens, r.Usage.OutputTokens)
	// Output:
	// done completed 70 30
}

func TestTokenBudgetSession(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limit   int64
		missing bool
		stop    trace.StopReason
	}{
		{"exact", 100, false, trace.TokenLimit},
		{"one left", 101, false, trace.Completed},
		{"incomplete", 100, true, trace.UsageUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			calls, writes := 0, 0
			session := func() *reins.Session {
				a, err := reins.New(reins.Model{Name: "local", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
					calls++
					last := req.Messages[len(req.Messages)-1]
					in, out := int64(1), int64(0)
					r := reins.Reply{FinishReason: reins.FinishToolCalls, Attempts: []reins.Attempt{{InputTokens: &in, OutputTokens: &out}}}
					switch {
					case last.Text == "start":
						in, out = 50, 10
						r.Calls = []reins.ToolCall{{ID: "r", Name: "read", Arguments: json.RawMessage("{}")}}
					case last.Result != nil && last.Result.Content == "old":
						in, out = 30, 10
						if tc.missing {
							r.Attempts[0].OutputTokens = nil
						}
						r.Calls = []reins.ToolCall{{ID: "w", Name: "write", Arguments: json.RawMessage("{}")}}
					case last.Result != nil && last.Result.Content == "saved":
						r.FinishReason, r.Text = reins.FinishStop, last.Result.Content
					case last.Text == "before" && len(req.Messages) >= 6:
						r.FinishReason, r.Text = reins.FinishStop, req.Messages[2].Result.Content
					default:
						return reins.Reply{}, errors.New("unexpected history")
					}
					return r, nil
				}}, reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(context.Context, json.RawMessage) (string, error) { return "old", nil }},
					reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(context.Context, json.RawMessage) (string, error) { writes++; return "saved", nil }})
				if err != nil {
					t.Fatal(err)
				}
				return a.NewSession()
			}
			opts := reins.RunOptions{MaxTokens: tc.limit, Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}, PauseAfterStep: true,
				CheckTool: func(_ context.Context, c reins.ToolCall) (bool, error) {
					if c.Name == "write" {
						return false, reins.ErrApprovalRequired
					}
					return true, nil
				}}
			first, err := session().RunWith(ctx, "start", opts)
			if err != nil || first.Pause == nil || first.Trace.StopReason != trace.StepPaused || calls != 1 || writes != 0 {
				t.Fatalf("handoff: %v %+v", err, first)
			}
			opts.MaxTokens = 0
			pending, err := session().Resume(ctx, first.Pause.ID, reins.Continue, opts)
			if err != nil || pending.Pause == nil || pending.Trace.StopReason != trace.AwaitingApproval || calls != 2 || writes != 0 {
				t.Fatalf("approval: %v %+v", err, pending)
			}
			s := session()
			opts.MaxTokens = tc.limit + 1
			if _, err := s.Resume(ctx, pending.Pause.ID, reins.Approve, opts); !errors.Is(err, reins.ErrInvalidCheckpoint) || writes != 0 {
				t.Fatalf("conflict: %v", err)
			}
			opts.MaxTokens = 0
			opts.PauseAfterStep = tc.stop != trace.Completed
			done, err := s.Resume(ctx, pending.Pause.ID, reins.Approve, opts)
			want := 2
			wantInput := int64(80)
			if tc.stop == trace.Completed {
				want++
				wantInput++
			}
			if err != nil || done.Pause != nil || done.Trace.ID != first.Trace.ID || done.Trace.StopReason != tc.stop || done.Trace.MaxTokens != tc.limit ||
				calls != want || writes != 1 || len(s.History()) != 1 || done.Trace.Summary().Attempts != want ||
				done.Usage.InputTokens != wantInput || done.Usage.OutputComplete == tc.missing || done.Messages[4].Result.Content != "saved" {
				t.Fatalf("calls=%d writes=%d result=%+v err=%v", calls, writes, done, err)
			}
			next, err := s.RunWith(ctx, "before", reins.RunOptions{MaxTokens: 1})
			if err != nil || next.Output != "old" || next.Usage.InputTokens != 1 || next.Trace.StopReason != trace.Completed || writes != 1 || len(s.History()) != 2 {
				t.Fatalf("follow-up: %+v %v", next, err)
			}
		})
	}
}

func TestTokenBudgetInvalidHandoff(t *testing.T) {
	ctx := context.Background()
	calls := 0
	a, err := reins.New(reins.Model{Name: "local", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		calls++
		n := int64(5)
		return reins.Reply{FinishReason: reins.FinishToolCalls, Attempts: []reins.Attempt{{InputTokens: &n, OutputTokens: &n}}, Calls: []reins.ToolCall{{ID: "1", Name: "missing", Arguments: json.RawMessage("{}")}}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	store := reins.FileCheckpoints{Dir: t.TempDir()}
	opts := reins.RunOptions{MaxTokens: 11, Checkpoints: store, PauseAfterStep: true}
	first, err := a.RunWith(ctx, "x", opts)
	if err != nil || first.Pause == nil {
		t.Fatalf("handoff: %+v %v", first, err)
	}
	body, err := store.Load(ctx, first.Pause.ID)
	if err != nil {
		t.Fatal(err)
	}
	opts.MaxTokens = 0
	for _, change := range [][2]string{
		{`"MaxTokens":11`, `"MaxTokens":10`},
		{`"MaxTokens":11`, `"MaxTokens":0`},
		{`"OutputTokens":5`, `"OutputTokens":null`},
		{`"Version":2`, `"Version":1`},
	} {
		data := bytes.Replace(body, []byte(change[0]), []byte(change[1]), 1)
		if bytes.Equal(body, data) {
			t.Fatalf("missing %s", change[0])
		}
		id := fmt.Sprintf("%x", sha256.Sum256(data))
		if err := store.Save(ctx, id, data); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Resume(ctx, id, reins.Continue, opts); !errors.Is(err, reins.ErrInvalidCheckpoint) || calls != 1 {
			t.Fatalf("accepted %v: %v", change, err)
		}
		if _, err := store.Load(ctx, id); err != nil {
			t.Fatalf("claimed invalid snapshot: %v", err)
		}
	}
}

// An application that already hands off between steps can warn once
// using the returned usage, without issuing a request for the warning.
func ExampleAgent_Resume_tokenWarning() {
	dir, err := os.MkdirTemp("", "reins-warning-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	calls := 0
	a, err := reins.New(reins.Model{Name: "local", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		calls++
		in, out := int64(5), int64(0)
		reply := reins.Reply{Attempts: []reins.Attempt{{InputTokens: &in, OutputTokens: &out}}}
		if len(req.Messages) == 1 {
			in = 80
		}
		if len(req.Messages) < 5 {
			reply.FinishReason = reins.FinishToolCalls
			reply.Calls = []reins.ToolCall{{ID: fmt.Sprint(calls), Name: "read", Arguments: json.RawMessage("{}")}}
		} else {
			reply.FinishReason, reply.Text = reins.FinishStop, req.Messages[4].Result.Content
		}
		return reply, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(context.Context, json.RawMessage) (string, error) { return "ready", nil }})
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	opts := reins.RunOptions{MaxTokens: 100, Checkpoints: reins.FileCheckpoints{Dir: dir}, PauseAfterStep: true}
	r, err := a.RunWith(ctx, "check twice", opts)
	warned := false
	for err == nil && r.Trace.StopReason == trace.StepPaused {
		// StepPaused means that usage is complete and below the threshold.
		remaining := r.Trace.MaxTokens - r.Usage.InputTokens - r.Usage.OutputTokens
		if !warned && remaining <= r.Trace.MaxTokens/5 {
			fmt.Println("tokens remaining:", remaining)
			warned = true
		}
		r, err = a.Resume(ctx, r.Pause.ID, reins.Continue, opts)
	}
	if err != nil {
		panic(err)
	}
	fmt.Println(r.Output, calls)
	// Output:
	// tokens remaining: 20
	// ready 3
}
