package coding

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

// v0.3.0 can stop scheduling after approval by canceling at StepFinished.
// The application must remember the paused usage and the real stop cause.
// Use a fresh session and agent to rule out dependence on the old loop.
func TestRunBudgetApprovalBaseline(t *testing.T) {
	input := int64(35)
	for _, tc := range []struct {
		name string
		last reins.Attempt
		want trace.Usage
		stop error
	}{
		{"exact", attemptWithUsage(35, 5), trace.Usage{InputTokens: 85, OutputTokens: 15, InputComplete: true, OutputComplete: true}, errBudgetExhausted},
		{"missing output", reins.Attempt{InputTokens: &input}, trace.Usage{InputTokens: 85, OutputTokens: 10, InputComplete: true}, errUsageUnknown},
		{"one remaining", attemptWithUsage(34, 5), trace.Usage{InputTokens: 84, OutputTokens: 15, InputComplete: true, OutputComplete: true}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			const path = "eval/check.go"
			w := &workspace{pkg: "eval", files: map[string]string{path: "old"}}
			var calls, prepared int
			model := reins.Model{Name: "approval-baseline", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
				calls++
				last := req.Messages[len(req.Messages)-1]
				switch {
				case last.Text == "update":
					reply := toolCall("before", "read_file", `{"path":"eval/check.go"}`)
					reply.Attempts = []reins.Attempt{attemptWithUsage(50, 10)}
					return reply, nil
				case last.Result != nil && last.Result.CallID == "before" && last.Result.ErrorKind == "":
					reply := editProbe("write", last.Result.Content, "new")
					reply.Attempts = []reins.Attempt{tc.last}
					return reply, nil
				case last.Result != nil && last.Result.CallID == "write" && last.Result.ErrorKind == "":
					return reins.Reply{FinishReason: reins.FinishStop, Text: last.Result.Content, Attempts: []reins.Attempt{attemptWithUsage(1, 0)}}, nil
				case last.Text == "previous value" && len(req.Messages) >= 6 && req.Messages[2].Result != nil:
					return reins.Reply{FinishReason: reins.FinishStop, Text: req.Messages[2].Result.Content, Attempts: []reins.Attempt{attemptWithUsage(2, 1)}}, nil
				default:
					return reins.Reply{}, fmt.Errorf("unexpected input at call %d", calls)
				}
			}}
			session := func() *reins.Session {
				a, err := reins.New(model, w.fileTools()...)
				if err != nil {
					t.Fatal(err)
				}
				return a.NewSession()
			}
			opts := reins.RunOptions{
				Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()},
				CheckTool: func(_ context.Context, c reins.ToolCall) (bool, error) {
					if c.Name == "edit_file" {
						return false, reins.ErrApprovalRequired
					}
					return true, nil
				},
				PrepareMessages: func(_ context.Context, r reins.Request) ([]reins.Message, error) { prepared++; return r.Messages, nil },
			}
			first := session()
			pending, err := first.RunWith(ctx, "update", opts)
			if err != nil || pending.Pause == nil || pending.Trace.StopReason != trace.AwaitingApproval ||
				len(pending.Trace.Steps) != 2 || pending.Usage != tc.want || calls != 2 || prepared != 2 || w.files[path] != "old" || len(first.History()) != 0 {
				t.Fatalf("before approval: calls=%d usage=%+v stop=%s err=%v", calls, pending.Usage, pending.Trace.StopReason, err)
			}

			// This comparison is specific to the fixture: exactly one pending
			// tool and at most one final answer, with no other cancellation.
			resumeCtx, cancel := context.WithCancelCause(ctx)
			defer cancel(nil)
			opts.Observe = func(_ context.Context, e reins.Event) {
				if e.Kind != reins.StepFinished || e.StepID != pending.Trace.Steps[1].ID || e.Status != trace.Succeeded {
					return
				}
				u := pending.Usage
				switch {
				case u.InputTokens >= 100-u.OutputTokens:
					cancel(errBudgetExhausted)
				case !u.InputComplete || !u.OutputComplete:
					cancel(errUsageUnknown)
				}
			}
			resumed := session()
			done, err := resumed.Resume(resumeCtx, pending.Pause.ID, reins.Approve, opts)
			wantCalls := 2
			if tc.stop != nil {
				if !errors.Is(err, context.Canceled) || !errors.Is(context.Cause(resumeCtx), tc.stop) ||
					done.Trace.StopReason != trace.ContextCanceled || done.Output != "" || done.Usage != tc.want {
					t.Fatalf("stop=%s usage=%+v err=%v cause=%v", done.Trace.StopReason, done.Usage, err, context.Cause(resumeCtx))
				}
			} else {
				wantCalls++
				if err != nil || done.Trace.StopReason != trace.Completed || done.Output != "Updated eval/check.go" ||
					done.Usage != (trace.Usage{InputTokens: 85, OutputTokens: 15, InputComplete: true, OutputComplete: true}) {
					t.Fatalf("final answer: %+v err=%v", done, err)
				}
			}
			history := resumed.History()
			summary := done.Trace.Summary()
			if done.Trace.ID != pending.Trace.ID || done.Pause != nil || summary.Usage != done.Usage || summary.ModelCalls != wantCalls ||
				summary.Attempts != wantCalls || calls != wantCalls || prepared != wantCalls || summary.ToolsStarted != 2 ||
				w.files[path] != "new" || w.progress.snapshot().WorkspaceVersion != 1 || len(history) != 1 ||
				history[0].RunID != done.Trace.ID || len(history[0].Messages) != wantCalls+3 {
				t.Fatalf("calls=%d prepared=%d history=%+v summary=%+v", calls, prepared, history, summary)
			}
			r := history[0].Messages[4].Result
			if r == nil || r.CallID != "write" || r.Content != "Updated eval/check.go" || r.ErrorKind != "" {
				t.Fatalf("missing approved result: %+v", r)
			}
			next, err := resumed.Run(ctx, "previous value")
			if err != nil || next.Output != "old" || next.Trace.StopReason != trace.Completed || next.Usage.InputTokens != 2 ||
				next.Usage.OutputTokens != 1 || next.Trace.Summary().ToolsStarted != 0 || calls != wantCalls+1 || len(resumed.History()) != 2 {
				t.Fatalf("follow-up: %+v err=%v", next, err)
			}
		})
	}
}
