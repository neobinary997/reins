// Package otel exports completed Reins records over OTLP/HTTP without installing a provider.
package otel

import (
	"context"

	"github.com/neobinary997/reins/integrations/internal/otlp"
	"github.com/neobinary997/reins/trace"
)

// Config sets the full traces URL, service name, optional HTTP client and safe aliases.
type Config = otlp.Config

// Result reports receipt and diagnostics without any server text.
type Result = otlp.Result

// State describes receipt, independently of visibility at the destination.
type State = otlp.State

// HTTPError retains the status code, omitting URLs and bodies.
type HTTPError = otlp.HTTPError

const (
	NotAttempted = otlp.NotAttempted
	Accepted     = otlp.Accepted
	Rejected     = otlp.Rejected
	Unknown      = otlp.Unknown
	Partial      = otlp.Partial
	Warning      = otlp.Warning
)

var (
	ErrConfig    = otlp.ErrConfig
	ErrInput     = otlp.ErrInput
	ErrSize      = otlp.ErrSize
	ErrResponse  = otlp.ErrResponse
	ErrTransport = otlp.ErrTransport
	ErrPartial   = otlp.ErrPartial
)

// Exporter supports concurrent calls with independent immutable records.
type Exporter struct{ sender *otlp.Exporter }

// New validates configuration without contacting the collector.
func New(cfg Config) (*Exporter, error) {
	sender, err := otlp.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Exporter{sender}, nil
}

// Export sends one terminal run. Use an independent deadline for a canceled run.
func (e *Exporter) Export(ctx context.Context, r trace.Run) (Result, error) {
	req, out, err := e.sender.Prepare(r)
	if err != nil {
		return out, err
	}
	return e.sender.Send(ctx, req, out, nil, nil)
}
