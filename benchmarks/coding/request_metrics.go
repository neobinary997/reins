package coding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/neobinary997/reins"
)

// Count only requests reaching the adapter. A preparation followed by
// cancellation or invalid history must not contribute a partial pair.
type requestMetrics struct {
	Calls   int   `json:"calls"`
	Before  int64 `json:"beforeBytes"`
	After   int64 `json:"afterBytes"`
	Changed int   `json:"changedRequests"`
}

func (m *requestMetrics) UnmarshalJSON(data []byte) error {
	fields := map[string]any{"calls": &m.Calls, "beforeBytes": &m.Before, "afterBytes": &m.After, "changedRequests": &m.Changed}
	if arguments(data, fields) != nil || len(fields) != 0 || m.Calls < 0 || m.Changed < 0 || m.Changed > m.Calls ||
		m.Before < int64(m.Calls) || m.After < int64(m.Calls) || (m.Calls == 0 && (m.Before != 0 || m.After != 0)) ||
		(m.Changed == 0 && m.Before != m.After) {
		return errors.New("invalid request metrics")
	}
	return nil
}

// Attach to a sample-local runner before adding prompt and budget wrappers.
// Request JSON stays in memory only until Generate. If measurement fails,
// leave the metric unknown without changing model or tool behavior.
func (r *codingRunner) measureRequests(model reins.Model, d *sampleDiagnostics) reins.Model {
	prepare, generate := r.prepareMessages, model.Generate
	if generate == nil || r.diagnostics == nil {
		return model
	}
	d.Requests = &requestMetrics{}
	var before []byte
	r.prepareMessages = func(ctx context.Context, req reins.Request) ([]reins.Message, error) {
		before, _ = json.Marshal(req)
		if prepare != nil {
			return prepare(ctx, req)
		}
		return req.Messages, nil
	}
	model.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) {
		if m := d.Requests; m != nil {
			after, err := json.Marshal(req)
			if err != nil || before == nil {
				d.Requests = nil
			} else {
				m.Calls++
				m.Before += int64(len(before))
				m.After += int64(len(after))
				if !bytes.Equal(before, after) {
					m.Changed++
				}
			}
		}
		before = nil
		return generate(ctx, req)
	}
	return model
}
