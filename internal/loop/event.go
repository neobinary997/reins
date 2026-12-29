package loop

import (
	"context"
	"time"

	"github.com/neobinary997/reins/trace"
)

func (x *Execution) emit(ctx context.Context, kind trace.EventKind, stepID string, record trace.Record, name, callID string) {
	if x.Observe == nil {
		return
	}
	x.Observe(ctx, trace.Event{
		Kind: kind, At: time.Now(), RunID: x.Trace.ID, StepID: stepID,
		RecordID: record.ID, Name: name, CallID: callID, Status: record.Status,
		ErrorKind: record.ErrorKind, StopReason: x.Trace.StopReason,
	})
}
