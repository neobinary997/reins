package loop

import (
	"context"
	"errors"
	"fmt"

	"github.com/neobinary997/reins/model"
	"github.com/neobinary997/reins/trace"
)

// Copy all fields before calling provider-defined error methods or capture hooks.
// Raw errors stay out of the trace, even when capture is enabled.
func recordAttempts(parent string, reports []model.Attempt) ([]trace.Attempt, []error) {
	var attempts []trace.Attempt
	var failures []error
	for i, report := range reports {
		record := trace.Record{
			ID:        fmt.Sprintf("%s/attempt/%d", parent, i+1),
			StartedAt: report.StartedAt, EndedAt: report.EndedAt,
			Status: trace.Succeeded, ErrorText: trace.Content{State: trace.NotProduced},
		}
		if report.Err != nil {
			if failures == nil {
				failures = make([]error, len(reports))
			}
			failures[i] = report.Err
			record.ErrorText.State = trace.NotCaptured
		}
		attempts = append(attempts, trace.Attempt{
			Record: record, ModelCallID: parent, Number: i + 1,
			Provider: report.Provider, Model: report.Model,
			InputTokens: copyTokens(report.InputTokens), OutputTokens: copyTokens(report.OutputTokens),
		})
	}
	for i, err := range failures {
		record := &attempts[i].Record
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			record.Status, record.ErrorKind = trace.Failed, "timeout"
		case errors.Is(err, context.Canceled):
			record.Status, record.ErrorKind = trace.Canceled, "context_canceled"
		case err != nil:
			record.Status, record.ErrorKind = trace.Failed, "provider_error"
		}
	}
	return attempts, failures
}

func copyTokens(n *int64) *int64 {
	if n == nil || *n < 0 {
		return nil
	}
	value := *n
	return &value
}
