package batch_test

import (
	"context"
	"fmt"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func ExampleRun() {
	// The read-only lookup can share an agent across samples.
	stock := map[string]string{"tea": "7", "coffee": "3"}
	agent, err := reins.New(reins.Model{
		Name: "inventory",
		Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			return reins.Reply{Text: stock[req.Messages[0].Text], FinishReason: reins.FinishStop}, nil
		},
	})
	if err != nil {
		panic(err)
	}
	item := func(id, want string) batch.Case {
		return batch.Case{
			Task:     eval.Case{ID: id, Input: id},
			Checks:   []eval.Check{eval.OutputEquals(want)},
			Required: []string{"output_equals"},
		}
	}
	suite := batch.Suite{Revision: "stock-v1", Cases: []batch.Case{item("tea", "7"), item("coffee", "4")}}
	prepare := func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		return batch.Environment{Run: func(ctx context.Context) (trace.Run, error) {
			r, err := agent.RunWith(ctx, s.Task.Input, reins.RunOptions{
				Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
					if item.Kind == reins.FinalOutput {
						return trace.Content{State: trace.Complete, Text: item.Text}
					}
					return trace.Content{}
				},
			})
			return r.Trace, err
		}}, nil
	}
	result, err := batch.Run(context.Background(), suite, batch.Options{ID: "base", Variant: "catalog-v1"}, prepare)
	if err != nil {
		panic(err)
	}
	experiment, err := result.Experiment(1)
	if err != nil {
		panic(err)
	}
	fmt.Println(experiment.ID, len(experiment.Reports))
	for _, s := range result.Samples {
		fmt.Println(s.CaseID, s.Status, s.Outcome)
	}
	// Output:
	// base/1 2
	// tea completed pass
	// coffee completed fail
}
