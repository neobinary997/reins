package batch_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func inventory(coffee string) (batch.Suite, batch.Prepare) {
	// The read-only lookup can share an agent across samples.
	stock := map[string]string{"tea": "7", "coffee": coffee}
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
	suite, prepare := inventory("3")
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
	suite, prepare := inventory("3")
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

func ExampleCompare() {
	run := func(id, coffee string) batch.Result {
		suite, lookup := inventory(coffee)
		opts := batch.Options{ID: id, Variant: id, Repeats: 3, Parallelism: 2}
		result, err := batch.Run(context.Background(), suite, opts, func(ctx context.Context, s batch.Sample) (batch.Environment, error) {
			if id == "candidate" && s.Round == 2 && s.Task.ID == "coffee" {
				return batch.Environment{}, errors.New("inventory unavailable")
			}
			return lookup(ctx, s)
		})
		if err != nil {
			panic(err)
		}
		return result
	}
	base, candidate := run("base", "3"), run("candidate", "4")
	summary, err := candidate.Summary()
	if err != nil {
		panic(err)
	}
	coffee := summary.Cases[0]
	fmt.Println(coffee.CaseID, coffee.Passed, coffee.Covered, coffee.Planned)
	diff, err := batch.Compare(base, candidate)
	if err != nil {
		panic(err)
	}
	fmt.Println(diff.Totals.Improved, diff.Totals.Inconclusive)
	if diff.Rates.Pairs > 0 {
		fmt.Println(diff.Rates.Pairs, *diff.Rates.Baseline, *diff.Rates.Candidate, *diff.Rates.Delta)
	}
	// Output:
	// coffee 2 2 3
	// 2 1
	// 5 0.6 1 0.4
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
