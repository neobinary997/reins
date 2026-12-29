package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/internal/testutil"
	"github.com/neobinary997/reins/trace"
)

func TestCheckTool(t *testing.T) {
	failure := errors.New("private check failed")
	for _, mode := range []string{"reject", "error", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			models, checks, executed := 0, 0, 0
			model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
				models++
				if models == 1 {
					reply := reins.Reply{FinishReason: reins.FinishToolCalls}
					for _, id := range []string{"a", "b", "c"} {
						reply.Calls = append(reply.Calls, reins.ToolCall{ID: id, Name: "write", Arguments: json.RawMessage("{}")})
					}
					return reply, nil
				}
				if mode != "reject" || req.Messages[3].Result.ErrorKind != "rejected" || req.Messages[4].Result.Content != "ok" {
					t.Fatal("unexpected continuation")
				}
				return reins.Reply{FinishReason: reins.FinishStop, Text: "done"}, nil
			}}
			agent, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(_ context.Context, args json.RawMessage) (string, error) {
				executed++
				if string(args) != "{}" {
					t.Fatal("policy changed arguments")
				}
				return "ok", nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			opts := reins.RunOptions{CheckTool: func(checkCtx context.Context, call reins.ToolCall) (bool, error) {
				checks++
				call.Arguments[0] = 'X'
				if call.ID != "b" {
					return true, nil
				}
				switch mode {
				case "error":
					return true, failure
				case "cancel":
					cancel()
					if checkCtx.Err() == nil {
						t.Fatal("check did not receive cancellation")
					}
					return true, nil
				default:
					return false, nil
				}
			}}
			result, err := agent.RunWith(ctx, "input", opts)
			records := result.Trace.Steps[0].ToolCalls
			if len(records) != 3 || records[0].Status != trace.Succeeded || !records[1].StartedAt.IsZero() ||
				records[1].ResultSource != "loop" || string(result.Messages[1].Calls[1].Arguments) != "{}" {
				t.Fatalf("wrong tool traces: %+v", records)
			}
			for i, r := range records {
				value := result.Messages[i+2].Result
				if value.CallID != r.CallID || value.ErrorKind != r.ErrorKind {
					t.Fatalf("unpaired result %+v", value)
				}
			}
			testutil.AssertPrivate(t, result.Trace)
			if mode == "reject" {
				if err != nil || models != 2 || checks != 3 || executed != 2 || records[1].Status != trace.Rejected || result.Output != "done" {
					t.Fatalf("rejection: %+v, %v", records, err)
				}
				return
			}
			if models != 1 || checks != 2 || executed != 1 || records[2].ErrorKind != "not_executed" || !records[2].StartedAt.IsZero() {
				t.Fatal("continued after interruption")
			}
			if mode == "error" && (!errors.Is(err, failure) || result.Trace.StopReason != trace.CheckError || records[1].ErrorKind != "check_error") {
				t.Fatalf("lost policy error: %v", err)
			}
			if mode == "cancel" && (!errors.Is(err, context.Canceled) || result.Trace.StopReason != trace.ContextCanceled || records[1].Status != trace.Canceled) {
				t.Fatalf("lost cancellation: %v", err)
			}
		})
	}
}
