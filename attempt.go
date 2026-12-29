package reins

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/neobinary997/reins/trace"
)

// Attempt describes one provider request in chronological order. Adapters
// supply the actual times and identifiers, leaving unobserved values unset.
// Nil token counts mean unknown. Err describes this attempt, not the whole call.
type Attempt struct {
	Provider     string
	Model        string
	StartedAt    time.Time
	EndedAt      time.Time
	InputTokens  *int64
	OutputTokens *int64
	Err          error
}

func recordAttempts(parent string, reports []Attempt) []trace.Attempt {
	var attempts []trace.Attempt
	for i, report := range reports {
		record := trace.Record{
			ID:        fmt.Sprintf("%s/attempt/%d", parent, i+1),
			StartedAt: report.StartedAt, EndedAt: report.EndedAt,
			Status: trace.Succeeded,
		}
		switch {
		case errors.Is(report.Err, context.DeadlineExceeded):
			record.Status, record.ErrorKind = trace.Failed, "timeout"
		case errors.Is(report.Err, context.Canceled):
			record.Status, record.ErrorKind = trace.Canceled, "context_canceled"
		case report.Err != nil:
			record.Status, record.ErrorKind = trace.Failed, "provider_error"
		}
		attempts = append(attempts, trace.Attempt{
			Record: record, ModelCallID: parent, Number: i + 1,
			Provider: report.Provider, Model: report.Model,
			InputTokens: copyTokens(report.InputTokens), OutputTokens: copyTokens(report.OutputTokens),
		})
	}
	return attempts
}

func copyTokens(n *int64) *int64 {
	if n == nil || *n < 0 {
		return nil
	}
	value := *n
	return &value
}
