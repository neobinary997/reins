package repeat

import (
	"context"
	"fmt"

	"github.com/neobinary997/reins/model"
)

// Hint implements RunOptions.DecisionHint. It suggests alternatives only for
// a confirmed repetition. No tool data or comparison keys enter the text.
func (p Policy) Hint(ctx context.Context, d model.DecisionInput) string {
	if d.RemainingSteps <= 0 || ctx.Err() != nil {
		return ""
	}
	s, ok := p.Detect(d.Messages)
	if !ok || !s.Confirmed {
		return ""
	}
	pattern := fmt.Sprintf("The same operation returned the same result %d times", s.Count)
	if s.Period == 2 {
		pattern = fmt.Sprintf("Two alternating operations returned the same respective results for %d cycles", s.Count)
	}
	remaining := fmt.Sprintf("You have %d decisions left, including this one.", d.RemainingSteps)
	if d.RemainingSteps == 1 {
		remaining = "This is the last decision. Another tool call leaves no turn to answer."
	}
	return pattern + " without recorded progress. " + remaining + " Consider a different approach or summarize what you verified and what remains open."
}
