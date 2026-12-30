package reins_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
	"reflect"
	"testing"
)

func ExampleSteering() {
	var queue reins.Steering
	withdraw := queue.Submit("Also edit the source")
	queue.Submit("Only change tests")
	fmt.Println(withdraw(), queue.Pending())
	// Output: true [Only change tests]
}

func TestSteering(t *testing.T) {
	ctx := context.Background()
	var q reins.Steering
	var order []string
	var withdraw func() bool
	calls := 0
	a, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		calls++
		m := req.Messages
		switch calls {
		case 1:
			if len(m) != 1 {
				t.Fatalf("first: %+v", m)
			}
		case 2:
			if len(m) != 5 || m[2].Result.Content != "read" || m[3].Text != "tests only" || m[4].Text != "no writes" || withdraw() {
				t.Fatalf("second: %+v", m)
			}
		case 3:
			if len(m) != 8 || m[6].Result.Content != "read" || m[7].Text != "report" {
				t.Fatalf("third: %+v", m)
			}
			return reins.Reply{FinishReason: reins.FinishStop, Text: "ok"}, nil
		default:
			t.Fatal("extra model call")
		}
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "one", Name: "read", Arguments: json.RawMessage("{}")}}}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(context.Context, json.RawMessage) (string, error) {
		order = append(order, "read")
		if len(order) == 1 {
			withdraw = q.Submit("tests only")
			q.Submit("no writes")
		}
		return "read", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	opts := reins.RunOptions{Steering: &q, MaxSteps: 3, Checkpoints: reins.FileCheckpoints{Dir: t.TempDir()}, CheckTool: func(context.Context, reins.ToolCall) (bool, error) {
		if calls == 2 {
			return false, reins.ErrApprovalRequired
		}
		return true, nil
	}}
	s := a.NewSession()
	paused, err := s.RunWith(ctx, "start", opts)
	if err != nil || paused.Pause == nil || len(s.History()) != 0 || len(q.Pending()) != 0 {
		t.Fatalf("pause: %+v %v", paused, err)
	}
	remove := q.Submit("discard")
	q.Submit("report")
	if !remove() || remove() {
		t.Fatal("withdrawal")
	}
	opts.Observe = func(_ context.Context, e reins.Event) {
		if e.Kind == reins.RunFinished {
			q.Submit("too late")
		}
	}
	s = a.NewSession()
	done, err := s.Resume(ctx, paused.Pause.ID, reins.Approve, opts)
	if err != nil || done.Output != "ok" || len(order) != 2 || len(done.Trace.Steps) != 3 || !reflect.DeepEqual(q.Pending(), []string{"too late"}) {
		t.Fatalf("done: %+v %v queue %v", done, err, q.Pending())
	}
	if len(s.History()) != 1 || !reflect.DeepEqual(s.History()[0].Messages, done.Messages) {
		t.Fatal("lost steering history")
	}
	if _, err := a.RestoreSession(s.History()); err != nil {
		t.Fatal(err)
	}
}

func TestSteeringBudget(t *testing.T) {
	var q reins.Steering
	writes := 0
	a := approvalAgent(t, &writes, "test")
	ctx := context.Background()
	opts := reins.RunOptions{MaxSteps: 1, Steering: &q, Observe: func(_ context.Context, e reins.Event) {
		if e.Kind == reins.ToolStarting {
			q.Submit(e.CallID)
		}
	}}
	r, err := a.NewSession().RunWith(ctx, "start", opts)
	if err != nil || r.Trace.StopReason != trace.StepLimit || len(r.Messages) != 4 || !reflect.DeepEqual(q.Pending(), []string{"1", "2"}) {
		t.Fatalf("result=%+v err=%v pending=%v", r, err, q.Pending())
	}
}

func TestSteeringWithdrawRace(t *testing.T) {
	for range 25 {
		var q reins.Steering
		var delivered bool
		start := make(chan struct{})
		withdrawn := make(chan bool, 1)
		a, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			if len(req.Messages) == 1 {
				return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "a", Name: "read", Arguments: json.RawMessage("{}")}}}, nil
			}
			delivered = len(req.Messages) == 4 && req.Messages[3].Text == "late"
			return reins.Reply{FinishReason: reins.FinishStop}, nil
		}}, reins.Tool{Definition: reins.ToolDefinition{Name: "read"}, Execute: func(context.Context, json.RawMessage) (string, error) {
			undo := q.Submit("late")
			go func() { <-start; withdrawn <- undo() }()
			close(start)
			return "ok", nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		r, err := a.NewSession().RunWith(context.Background(), "read", reins.RunOptions{Steering: &q})
		if err != nil || delivered == <-withdrawn || len(q.Pending()) != 0 || delivered != (len(r.Messages) == 5) {
			t.Fatalf("delivery %v messages %+v error %v", delivered, r.Messages, err)
		}
	}
}

func TestSteeringInterruptedAfterDelivery(t *testing.T) {
	var q reins.Steering
	a, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if len(req.Messages) == 1 {
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "a", Name: "lookup", Arguments: json.RawMessage("{}")}}}, nil
		}
		if len(req.Messages) != 4 || req.Messages[3].Text != "stop" {
			t.Fatalf("messages %+v", req.Messages)
		}
		return reins.Reply{}, context.DeadlineExceeded
	}})
	if err != nil {
		t.Fatal(err)
	}
	q.Submit("stop")
	s := a.NewSession()
	r, err := s.RunWith(context.Background(), "lookup", reins.RunOptions{Steering: &q})
	if err == nil || len(q.Pending()) != 0 || len(r.Messages) != 4 || r.Messages[3].Text != "stop" {
		t.Fatalf("result %+v err %v", r, err)
	}
	if _, err := a.RestoreSession(s.History()); err != nil {
		t.Fatal(err)
	}
}

// Simulate cancellation just after the first dispatch check, before the
// steering queue can be claimed.
type cancelAtClaim struct {
	context.Context
	cancel context.CancelFunc
	armed  bool
}

func (c *cancelAtClaim) Err() error {
	err := c.Context.Err()
	if c.armed {
		c.armed = false
		c.cancel()
	}
	return err
}

func TestSteeringCanceledClaim(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &cancelAtClaim{Context: parent, cancel: cancel}
	var q reins.Steering
	q.Submit("pending")
	calls := 0
	a, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		calls++
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "a", Name: "lookup", Arguments: json.RawMessage("{}")}}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	done, err := a.RunWith(ctx, "lookup", reins.RunOptions{Steering: &q, Observe: func(_ context.Context, e reins.Event) {
		if e.Kind == reins.ModelStarting && calls == 1 {
			ctx.armed = true
		}
	}})
	if err != context.Canceled || calls != 1 || done.Trace.Summary().ModelCalls != 1 || !reflect.DeepEqual(q.Pending(), []string{"pending"}) {
		t.Fatalf("calls=%d pending=%v err=%v", calls, q.Pending(), err)
	}
}
