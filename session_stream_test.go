package reins_test

import (
	"context"
	"errors"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func TestSessionCancelDuringTextDelta(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(ctx context.Context, req reins.Request) (reins.Reply, error) {
		if req.OnTextDelta != nil {
			req.OnTextDelta("preview")
			req.OnTextDelta("after cancel")
			return reins.Reply{}, ctx.Err()
		}
		if len(req.Messages) != 2 || req.Messages[0].Text != "first" || req.Messages[1].Text != "again" {
			t.Fatalf("unexpected follow-up history: %+v", req.Messages)
		}
		return reins.Reply{Text: "done", FinishReason: reins.FinishStop}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	session := agent.NewSession()
	var got string
	first, err := session.RunWith(ctx, "first", reins.RunOptions{
		OnTextDelta: func(c context.Context, d reins.TextDelta) {
			if c != ctx || len(session.History()) != 0 {
				t.Fatal("wrong run context or premature history update")
			}
			got += d.Text
			cancel()
		},
	})
	if !errors.Is(err, context.Canceled) || first.Trace.StopReason != trace.ContextCanceled ||
		got != "preview" || len(first.Messages) != 1 || first.Output != "" {
		t.Fatalf("got %q, result %+v, err %v", got, first, err)
	}
	next, err := session.Run(context.Background(), "again")
	if err != nil || next.Output != "done" || len(session.History()) != 2 {
		t.Fatalf("unexpected follow-up: %+v, %v", next, err)
	}
}
