// Package window provides optional request preparation for Reins runs.
package window

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neobinary997/reins/internal/loop"
	"github.com/neobinary997/reins/model"
)

// ErrTooLarge means the protected request still exceeds the strict target.
var ErrTooLarge = errors.New("window: request exceeds target")

// Result identifies a successful tool result in the original request.
// Index is zero-based across all messages, not local to a turn.
type Result struct {
	Index   int
	Call    model.ToolCall
	Content string
}

// Reducer supplies a marked excerpt, summary or reference. An empty string
// keeps the original. A reducer can run again on every step and must arrange
// any required archival before returning a replacement.
type Reducer func(context.Context, Result) (string, error)

// Report separates SDK snapshot bytes from estimates in the policy's units.
// Neither includes later steering, provider encoding or generated output.
type Report struct {
	BeforeBytes, AfterBytes int
	Before, After, Target   int
	Changed                 int
}

// Policy prepares one request at a time. Keep Tools immutable during use.
// Concurrent runs require concurrency-safe callbacks.
type Policy struct {
	// Limit must be positive. Reserve leaves space for later input and output.
	Limit, Reserve int
	// Estimate receives a private copy including system and tools. Nil uses
	// SDK snapshot JSON bytes. Limit and Reserve use the same units as Estimate.
	Estimate func(context.Context, model.Request) (int, error)
	// Tools maps exact names to reducers. Other results are protected.
	Tools map[string]Reducer
	// Strict fails preparation if the estimate still exceeds Limit - Reserve.
	Strict bool
	// Observe receives the final comparison, including strict overflows.
	Observe func(Report)
}

func (p Policy) estimate(ctx context.Context, req model.Request, size int) (int, error) {
	if p.Estimate == nil {
		return size, nil
	}
	n, err := p.Estimate(ctx, loop.CloneRequest(req))
	if err != nil {
		return 0, err
	}
	if n < 0 {
		return 0, errors.New("window: negative estimate")
	}
	return n, ctx.Err()
}

// Prepare implements RunOptions.PrepareMessages. It considers older tool
// results in order, protecting any batch at the end of the request. Only
// shorter replacements that do not increase the estimate are accepted.
func (p Policy) Prepare(ctx context.Context, req model.Request) ([]model.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.Limit <= 0 || p.Reserve < 0 || p.Reserve >= p.Limit {
		return nil, errors.New("window: require 0 <= reserve < limit")
	}
	if err := loop.ValidateHistory(req.Messages); err != nil {
		return nil, err
	}
	data, err := loop.MarshalSnapshot(req)
	if err != nil {
		return nil, err
	}
	// A wrapper may retain req in a callback closure. Isolate the measured
	// messages before any callback can change them, even when no edit is due.
	target := p.Limit - p.Reserve
	if p.Estimate != nil || p.Observe != nil || (len(data) > target && len(p.Tools) > 0) {
		req = loop.CloneRequest(req)
	}
	n, err := p.estimate(ctx, req, len(data))
	if err != nil {
		return nil, err
	}
	report := Report{BeforeBytes: len(data), AfterBytes: len(data), Before: n, After: n, Target: target}
	if n > report.Target && len(p.Tools) > 0 {
		if err := p.reduce(ctx, req, &report); err != nil {
			return nil, err
		}
	}
	if p.Observe != nil {
		p.Observe(report)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.Strict && report.After > report.Target {
		return nil, fmt.Errorf("%w: estimate %d, target %d", ErrTooLarge, report.After, report.Target)
	}
	return req.Messages, nil
}

func (p Policy) reduce(ctx context.Context, req model.Request, report *Report) error {
	end := len(req.Messages)
	for end > 0 && req.Messages[end-1].Role == model.RoleTool {
		end--
	}
	var calls map[string]model.ToolCall
	for i, m := range req.Messages[:end] {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(m.Calls) > 0 {
			calls = make(map[string]model.ToolCall, len(m.Calls))
			for _, call := range m.Calls {
				calls[call.ID] = call
			}
		}
		r := m.Result
		if r == nil || r.Source != "tool" || r.ErrorKind != "" || r.InterruptedBy != "" {
			continue
		}
		call := calls[r.CallID]
		reduce := p.Tools[call.Name]
		if reduce == nil {
			continue
		}
		call.Arguments = slices.Clone(call.Arguments)
		body, err := reduce(ctx, Result{Index: i, Call: call, Content: r.Content})
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if body == "" || body == r.Content {
			continue
		}
		// Only one JSON string changes. Avoid serializing the full conversation
		// for each candidate when estimating in bytes.
		oldJSON, _ := json.Marshal(r.Content)
		newJSON, _ := json.Marshal(body)
		size := report.AfterBytes - len(oldJSON) + len(newJSON)
		if size >= report.AfterBytes {
			continue
		}
		original := r.Content
		r.Content = body
		estimate, err := p.estimate(ctx, req, size)
		if err != nil {
			return err
		}
		if estimate > report.After {
			r.Content = original
			continue
		}
		report.Changed++
		report.AfterBytes, report.After = size, estimate
		if estimate <= report.Target {
			break
		}
	}
	return nil
}

// Excerpt keeps the first and last edgeLines whole lines and any interior
// lines selected by keep (including their line endings). Each omitted span
// gets a marker. At least one edge line is retained on each side.
func Excerpt(edgeLines int, keep func(string) bool) Reducer {
	edgeLines = max(1, edgeLines)
	return func(ctx context.Context, r Result) (string, error) {
		lines := strings.Count(r.Content, "\n")
		if !strings.HasSuffix(r.Content, "\n") {
			lines++
		}
		var out strings.Builder
		omitted := false
		for i, rest := 0, r.Content; rest != ""; i++ {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			n := strings.IndexByte(rest, '\n') + 1
			if n == 0 {
				n = len(rest)
			}
			line := rest[:n]
			rest = rest[n:]
			if i < edgeLines || i >= lines-edgeLines || (keep != nil && keep(line)) {
				out.WriteString(line)
				omitted = false
			} else if !omitted {
				out.WriteString("[... omitted ...]\n")
				omitted = true
			}
		}
		return out.String(), nil
	}
}
