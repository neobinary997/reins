package repeat_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/repeat"
)

func TestRepeatParallelRuns(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Exercise opposite completion orders in two batches. Requests are AB,
	// AB, even though the tools publish their work as BA, AB.
	turn := 0
	var finished []string
	var released chan struct{}
	var first string
	a, err := reins.New(reins.Model{Name: "local", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if turn == 2 {
			if req.System == "" {
				t.Fatal("missed alternating pair")
			}
			return reins.Reply{FinishReason: reins.FinishStop, Text: "done"}, nil
		}
		if req.System != "" {
			t.Fatal("prior run affected the current decision")
		}
		released = make(chan struct{})
		first = []string{"B", "A"}[turn]
		turn++
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: batch("AB")[0].Calls}, nil
	}}, reins.Tool{Definition: reins.ToolDefinition{Name: "lookup"}, Execute: func(ctx context.Context, args json.RawMessage) (string, error) {
		var key string
		if err := json.Unmarshal(args, &key); err != nil {
			return "", err
		}
		if key == first {
			finished = append(finished, key)
			close(released)
		} else {
			select {
			case <-released:
				finished = append(finished, key)
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "answer " + key, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	p := repeat.Policy{Classify: classify}
	opts := reins.RunOptions{ToolParallelism: 2, ParallelTools: []string{"lookup"}, DecisionHint: p.Hint}
	s := a.NewSession()
	for range 2 {
		turn, finished = 0, nil
		r, err := s.RunWith(ctx, "query", opts)
		if err != nil || r.Output != "done" || r.Trace.Summary().ToolsStarted != 4 || !reflect.DeepEqual(finished, []string{"B", "A", "A", "B"}) {
			t.Fatalf("order=%v err=%v", finished, err)
		}
	}
}
