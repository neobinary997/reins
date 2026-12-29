package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/internal/testutil"
	"github.com/neobinary997/reins/trace"
)

func TestSessionInterruptedBatch(t *testing.T) {
	policyErr := errors.New("private policy error")
	for _, mode := range []string{"written", "unknown", "check failed"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			writes := 0
			model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
				m := req.Messages
				if len(m) == 1 && m[0].Text == "write" {
					reply := reins.Reply{FinishReason: reins.FinishToolCalls}
					for _, id := range []string{"first", "second", "third"} {
						reply.Calls = append(reply.Calls, reins.ToolCall{ID: id, Name: "write", Arguments: json.RawMessage("{}")})
					}
					return reply, nil
				}
				if len(m) != 6 || m[0].Text != "write" || m[5].Text != "status" {
					t.Fatalf("unexpected follow-up: %+v", m)
				}
				for i, call := range m[1].Calls {
					if got := m[2+i].Result; got == nil || got.CallID != call.ID {
						t.Fatalf("lost pairing for %s", call.ID)
					}
				}
				first, second, third := m[2].Result, m[3].Result, m[4].Result
				if third.ErrorKind != "not_executed" || third.Source != "loop" {
					t.Fatalf("third: %+v", third)
				}
				if mode == "check failed" {
					if second.ErrorKind != "check_error" || third.InterruptedBy != trace.CheckError {
						t.Fatalf("lost check failure: %+v %+v", second, third)
					}
				} else if second.ErrorKind != "not_executed" || second.InterruptedBy != trace.ContextCanceled || third.InterruptedBy != trace.ContextCanceled {
					t.Fatalf("lost cancellation: %+v %+v", second, third)
				}
				if mode == "unknown" {
					if first.Source != "loop" || first.InterruptedBy != trace.ContextCanceled || first.ErrorKind != "outcome_unknown" {
						t.Fatalf("first: %+v", first)
					}
					return reins.Reply{FinishReason: reins.FinishStop, Text: first.ErrorKind}, nil
				}
				if first.Source != "tool" || first.InterruptedBy != "" {
					t.Fatalf("first: %+v", first)
				}
				return reins.Reply{FinishReason: reins.FinishStop, Text: first.Content}, nil
			}}
			agent, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(ctx context.Context, _ json.RawMessage) (string, error) {
				writes++
				if mode == "unknown" {
					cancel()
					return "", ctx.Err()
				}
				return "written", nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			s := agent.NewSession()
			first, err := s.RunWith(ctx, "write", reins.RunOptions{
				CheckTool: func(_ context.Context, call reins.ToolCall) (bool, error) {
					if mode == "check failed" && call.ID == "second" {
						return false, policyErr
					}
					return true, nil
				},
				Observe: func(_ context.Context, e reins.Event) {
					if mode == "written" && e.Kind == reins.ToolFinished && e.CallID == "first" {
						cancel()
					}
				},
			})
			wantErr, wantOutput := context.Canceled, "written"
			if mode == "unknown" {
				wantOutput = "outcome_unknown"
			}
			if mode == "check failed" {
				wantErr = policyErr
			}
			if !errors.Is(err, wantErr) || len(first.Messages) != 5 || first.Trace.Summary().ToolsStarted != 1 {
				t.Fatalf("bad interruption: %+v %v", first, err)
			}
			testutil.AssertPrivate(t, first.Trace)
			next, err := s.Run(context.Background(), "status")
			if err != nil || next.Output != wantOutput || len(next.Messages) != 2 || writes != 1 || len(s.History()) != 2 || next.Trace.Summary().ToolsStarted != 0 {
				t.Fatalf("bad follow-up: %+v %v, writes %d", next, err, writes)
			}
		})
	}
}

func TestSessionDiscardsInvalidReply(t *testing.T) {
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if len(req.Messages) == 1 {
			return reins.Reply{Text: "private fragment", FinishReason: reins.FinishLength}, nil
		}
		if len(req.Messages) != 2 || req.Messages[0].Text != "first" || req.Messages[1].Text != "next" {
			t.Fatalf("unexpected messages: %+v", req.Messages)
		}
		return reins.Reply{Text: "ok", FinishReason: reins.FinishStop}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	s := agent.NewSession()
	first, err := s.Run(context.Background(), "first")
	if !errors.Is(err, reins.ErrInvalidResponse) || first.Trace.StopReason != trace.InvalidResponse || len(s.History()[0].Messages) != 1 {
		t.Fatal("invalid reply entered history")
	}
	next, err := s.Run(context.Background(), "next")
	if err != nil || next.Output != "ok" {
		t.Fatalf("continuation failed: %+v %v", next, err)
	}
}

func TestSessionCancellationAtModelReturn(t *testing.T) {
	for _, finish := range []string{reins.FinishToolCalls, reins.FinishStop} {
		t.Run(finish, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
				m := req.Messages
				if len(m) == 1 {
					reply := reins.Reply{FinishReason: finish, Text: "received"}
					if finish == reins.FinishToolCalls {
						for _, id := range []string{"a", "b"} {
							reply.Calls = append(reply.Calls, reins.ToolCall{ID: id, Name: "write", Arguments: json.RawMessage("{}")})
						}
					}
					cancel()
					return reply, nil
				}
				if m[1].Role != reins.RoleAssistant || m[1].Text != "received" {
					t.Fatal("lost complete reply")
				}
				if finish == reins.FinishToolCalls {
					if len(m) != 5 {
						t.Fatalf("missing tool results: %+v", m)
					}
					for i, id := range []string{"a", "b"} {
						v := m[i+2].Result
						if v == nil || v.CallID != id || v.ErrorKind != "not_executed" || v.InterruptedBy != trace.ContextCanceled {
							t.Fatalf("bad pairing: %+v", v)
						}
					}
				}
				return reins.Reply{FinishReason: reins.FinishStop, Text: "ok"}, nil
			}}
			agent, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(context.Context, json.RawMessage) (string, error) {
				t.Fatal("write after cancellation")
				return "", nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			s := agent.NewSession()
			result, err := s.Run(ctx, "start")
			if !errors.Is(err, context.Canceled) || result.Trace.StopReason != trace.ContextCanceled || len(result.Messages) < 2 || result.Trace.Summary().ToolsStarted != 0 {
				t.Fatalf("canceled run: %d messages, %v", len(result.Messages), err)
			}
			if finish == reins.FinishStop && result.Output != "received" {
				t.Fatal("lost final answer")
			}
			if _, err := s.Run(context.Background(), "next"); err != nil {
				t.Fatal(err)
			}
		})
	}
}
