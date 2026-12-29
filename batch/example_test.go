package batch_test

import (
	"context"
	"fmt"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func inventory() (batch.Suite, batch.Prepare) {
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
			r, err := agent.RunWith(ctx, s.Task.Input, reins.RunOptions{Capture: captureOutput})
			return r.Trace, err
		}}, nil
	}
	return suite, prepare
}

func ExampleRun() {
	suite, prepare := inventory()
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

func ExampleRun_parallel() {
	suite, prepare := inventory()
	opts := batch.Options{ID: "base", Variant: "catalog-v1", Parallelism: 2, Repeats: 2}
	result, err := batch.Run(context.Background(), suite, opts, prepare)
	if err != nil {
		panic(err)
	}
	// Completion order can vary. Samples always follow round and suite order.
	for _, s := range result.Samples {
		fmt.Println(s.Round, s.CaseID, s.Outcome)
	}
	// Output:
	// 1 tea pass
	// 1 coffee fail
	// 2 tea pass
	// 2 coffee fail
}

func captureOutput(_ context.Context, item reins.CaptureItem) trace.Content {
	if item.Kind == reins.FinalOutput {
		return trace.Content{State: trace.Complete, Text: item.Text}
	}
	return trace.Content{}
}

func ExampleRun_repeats() {
	suite := batch.Suite{Revision: "stock-v1", Cases: []batch.Case{{
		Task:     eval.Case{ID: "sell", Input: "Sell one tea and report remaining stock."},
		Checks:   []eval.Check{eval.OutputEquals("6")},
		Required: []string{"output_equals"},
	}}}
	prepare := func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		// Keep mutable stock and the model that uses it local to each sample.
		stock := 7
		agent, err := reins.New(reins.Model{Name: "inventory", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
			stock--
			return reins.Reply{Text: fmt.Sprint(stock), FinishReason: reins.FinishStop}, nil
		}})
		if err != nil {
			return batch.Environment{}, err
		}
		return batch.Environment{Run: func(ctx context.Context) (trace.Run, error) {
			r, err := agent.RunWith(ctx, s.Task.Input, reins.RunOptions{Capture: captureOutput})
			return r.Trace, err
		}}, nil
	}
	opts := batch.Options{ID: "base", Variant: "catalog-v1", Repeats: 3}
	result, err := batch.Run(context.Background(), suite, opts, prepare)
	if err != nil {
		panic(err)
	}
	for round := 1; round <= result.Repeats; round++ {
		experiment, err := result.Experiment(round)
		if err != nil {
			panic(err)
		}
		outcomes, err := experiment.Outcomes()
		if err != nil {
			panic(err)
		}
		fmt.Println(experiment.ID, outcomes["sell"])
	}
	// Output:
	// base/1 pass
	// base/2 pass
	// base/3 pass
}
