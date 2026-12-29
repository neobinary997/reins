package eval

import (
	"context"
	"errors"
	"fmt"
)

// OutputEquals checks a complete, inline final output without including either
// the expected or actual text in the report.
func OutputEquals(want string) Check {
	return Check{Name: "output_equals", Evaluate: func(_ context.Context, in Input) (Verdict, error) {
		got, ok := CompleteText(in.Trace.Output)
		if !ok {
			return Verdict{Status: InsufficientEvidence, Reason: "complete inline output unavailable"}, nil
		}
		if got != want {
			return Verdict{Status: Fail, Reason: "output differs from expected text"}, nil
		}
		return Verdict{Status: Pass, Reason: "output matches expected text"}, nil
	}}
}

// InputTokenLimit checks an inclusive budget across all recorded attempts.
// A known subtotal over budget proves failure even when some counts are missing.
func InputTokenLimit(limit int64) Check {
	return Check{Name: "input_token_limit", Evaluate: func(_ context.Context, in Input) (Verdict, error) {
		if limit < 0 {
			return Verdict{}, errors.New("eval: negative token budget")
		}
		usage := in.Trace.Summary().Usage
		if usage.InputTokens > limit {
			return Verdict{Status: Fail, Reason: fmt.Sprintf("at least %d input tokens exceed limit %d", usage.InputTokens, limit)}, nil
		}
		if !usage.InputComplete {
			return Verdict{Status: InsufficientEvidence, Reason: "input token usage is incomplete"}, nil
		}
		return Verdict{Status: Pass, Reason: fmt.Sprintf("%d input tokens within limit %d", usage.InputTokens, limit)}, nil
	}}
}
