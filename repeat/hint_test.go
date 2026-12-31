package repeat_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/repeat"
)

func ExamplePolicy_Hint() {
	p := repeat.Policy{Classify: classify}
	opts := reins.RunOptions{DecisionHint: p.Hint}
	input := reins.DecisionInput{Messages: queries("AAA"), RemainingSteps: 2}
	fmt.Println(opts.DecisionHint(context.Background(), input))
	// Output: The same operation returned the same result 3 times without recorded progress. You have 2 decisions left, including this one. Consider a different approach or summarize what you verified and what remains open.
}

func TestHintEvidence(t *testing.T) {
	p := repeat.Policy{Classify: classify}
	input := reins.DecisionInput{Messages: queries("ABAB"), RemainingSteps: 1}
	ctx := context.Background()
	s := p.Hint(ctx, input)
	if !strings.Contains(s, "2 cycles") || !strings.Contains(s, "last decision") || strings.Contains(s, "answer A") || strings.Contains(s, "lookup") {
		t.Fatal(s)
	}
	input.RemainingSteps = 0
	if p.Hint(ctx, input) != "" {
		t.Fatal("no decision left")
	}
	input.RemainingSteps = 1
	p.Classify = func(r repeat.Result) repeat.Fact { f := classify(r); f.Progress = ""; return f }
	if p.Hint(ctx, input) != "" {
		t.Fatal("unconfirmed pattern was promoted to a hint")
	}
}
