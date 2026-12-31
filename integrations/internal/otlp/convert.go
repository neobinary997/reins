// Package otlp shares conversion and transport between exporters.
package otlp

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/neobinary997/reins/trace"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	resource "go.opentelemetry.io/proto/otlp/resource/v1"
	ot "go.opentelemetry.io/proto/otlp/trace/v1"
)

// Stable IDs use length-prefixed UTF-8 fields. Indices are one-based in record order.
func Digest(size int, fields ...string) []byte {
	h := sha256.New()
	h.Write([]byte("reins/otlp/v1"))
	for _, field := range fields {
		fmt.Fprintf(h, "%d:%s", len(field), field)
	}
	id := h.Sum(nil)[:size]
	if allZero(id) {
		id[size-1] = 1
	}
	return id
}
func allZero(id []byte) bool {
	for _, b := range id {
		if b != 0 {
			return false
		}
	}
	return true
}

func TraceID(id string) []byte {
	if len(id) == 32 {
		if b, err := hex.DecodeString(id); err == nil && !allZero(b) {
			return b
		}
	}
	return Digest(16, "run", id)
}

type attr = common.KeyValue

func String(k, v string) *attr {
	return &attr{Key: k, Value: &common.AnyValue{Value: &common.AnyValue_StringValue{StringValue: v}}}
}
func num(k string, n int64) *attr {
	return &attr{Key: k, Value: &common.AnyValue{Value: &common.AnyValue_IntValue{IntValue: n}}}
}
func flag(k string, v bool) *attr {
	return &attr{Key: k, Value: &common.AnyValue{Value: &common.AnyValue_BoolValue{BoolValue: v}}}
}

func appendUsage(attrs []*attr, u trace.Usage, modelSpan bool) []*attr {
	for _, d := range []struct {
		key      string
		n        int64
		complete bool
	}{{"input", u.InputTokens, u.InputComplete}, {"output", u.OutputTokens, u.OutputComplete}} {
		attrs = append(attrs, flag("reins.usage."+d.key+"_complete", d.complete))
		if modelSpan && d.complete {
			attrs = append(attrs, num("gen_ai.usage."+d.key+"_tokens", d.n))
		} else {
			attrs = append(attrs, num("reins.usage."+d.key+"_subtotal", d.n))
		}
	}
	return attrs
}

type tree struct {
	id           []byte
	records, ids map[string]bool
	spans        []*ot.Span
	diagnostics  []string
	aliases      map[string]string
	invalid      bool
}

func (t *tree) warn(code string) { t.diagnostics = append(t.diagnostics, code) }

func (t *tree) label(key, value string) []*attr {
	if value == "" {
		return nil
	}
	if alias := t.aliases[value]; alias != "" {
		value = alias
	} else {
		value = hex.EncodeToString(Digest(8, key, value))
	}
	return []*attr{String(key, value)}
}

func (t *tree) enum(key, value string, allowed ...string) []*attr {
	if value == "" {
		return nil
	}
	for _, a := range allowed {
		if value == a {
			return []*attr{String(key, a)}
		}
	}
	t.warn("unknown " + key)
	return []*attr{String(key, "other")}
}

func validTime(v time.Time) bool {
	return v.IsZero() || v.UnixNano() > 0 && time.Unix(0, v.UnixNano()).Equal(v)
}
func (t *tree) validate(r trace.Record, parent trace.Record, binding string) {
	if r.ID == "" || binding == "" && parent.ID != "" || r.Status == "" {
		t.warn("missing record field")
	}
	if binding != "" && binding != parent.ID || t.records[r.ID] || r.Status == trace.Paused || r.Status == trace.Running || r.Status == trace.Pending {
		t.invalid = true
	}
	if r.ID != "" {
		t.records[r.ID] = true
	}
	if !validTime(r.StartedAt) || !validTime(r.EndedAt) || !r.EndedAt.IsZero() && r.EndedAt.Before(r.StartedAt) {
		t.invalid = true
	}
	for _, v := range []time.Time{r.StartedAt, r.EndedAt} {
		if !v.IsZero() && (!parent.StartedAt.IsZero() && v.Before(parent.StartedAt) || !parent.EndedAt.IsZero() && v.After(parent.EndedAt)) {
			t.invalid = true
		}
	}
}

func (t *tree) facts(r trace.Record) []*attr {
	a := t.enum("reins.status", string(r.Status), "succeeded", "failed", "canceled", "rejected", "stopped")
	return append(a, t.enum("error.type", r.ErrorKind, "timeout", "provider_error", "context_canceled", "outcome_unknown", "not_executed", "rejected", "unknown_tool", "invalid_arguments", "check_error", "tool_error", "model_error", "invalid_response", "checkpoint_error", "preparation_error")...)
}

// Untimed operations are events on the nearest timed ancestor. No child duration is inferred.
func (t *tree) add(parent *ot.Span, kind, path string, r trace.Record, at time.Time, attrs ...*attr) *ot.Span {
	attrs = append(attrs, t.facts(r)...)
	if parent != nil && (r.StartedAt.IsZero() || r.EndedAt.IsZero()) {
		if at.IsZero() {
			at = r.StartedAt
		}
		if at.IsZero() {
			at = r.EndedAt
		}
		if at.IsZero() {
			prefix := "reins.untimed." + kind + "." + path
			parent.Attributes = append(parent.Attributes, num(prefix, 1))
			for _, kv := range attrs {
				parent.Attributes = append(parent.Attributes, &attr{Key: prefix + "." + kv.Key, Value: kv.Value})
			}
			t.warn("missing " + kind + " time")
			return nil
		}
		parent.Events = append(parent.Events, &ot.Span_Event{Name: "reins." + kind, TimeUnixNano: uint64(at.UnixNano()), Attributes: attrs})
		if kind != "tool" || !r.StartedAt.IsZero() {
			t.warn("incomplete " + kind + " time")
		}
		return nil
	}
	id := Digest(8, hex.EncodeToString(t.id), kind, path)
	if t.ids[string(id)] {
		t.invalid = true
	}
	t.ids[string(id)] = true
	s := &ot.Span{Name: "reins." + kind, TraceId: t.id, SpanId: id, StartTimeUnixNano: uint64(r.StartedAt.UnixNano()), EndTimeUnixNano: uint64(r.EndedAt.UnixNano()), Kind: ot.Span_SPAN_KIND_INTERNAL, Attributes: attrs}
	if parent != nil {
		s.ParentSpanId = parent.SpanId
	}
	if kind == "model" {
		s.Kind = ot.Span_SPAN_KIND_CLIENT
	}
	if r.Status == trace.Failed || r.Status == trace.Canceled || r.Status == trace.Rejected {
		s.Status = &ot.Status{Code: ot.Status_STATUS_CODE_ERROR}
	}
	t.spans = append(t.spans, s)
	return s
}

func (t *tree) ordinal(n int, pos int) *attr {
	if n < 0 {
		t.invalid = true
	}
	if n == 0 {
		t.warn("missing ordinal")
		return num("reins.position", int64(pos))
	}
	return num("reins.number", int64(n))
}

// A missing boundary cannot relax constraints inherited from an ancestor.
func bounds(child, parent trace.Record) trace.Record {
	if child.StartedAt.IsZero() {
		child.StartedAt = parent.StartedAt
	}
	if child.EndedAt.IsZero() {
		child.EndedAt = parent.EndedAt
	}
	return child
}

func (t *tree) step(root *ot.Span, r trace.Run, st trace.Step, i int) {
	t.validate(st.Record, r.Record, st.RunID)
	path := fmt.Sprint(i)
	step := t.add(root, "step", path, st.Record, time.Time{}, t.ordinal(st.Number, i))
	if step == nil {
		step = root
	}
	m := st.ModelCall
	local := trace.Run{Steps: []trace.Step{st}}
	local.Steps[0].Number = 1
	// StepLimit tells Summary a reply was required without imposing a
	// particular final step shape. A missing step affects only the run total.
	output := r.Output.State
	hasOutput := output == trace.Complete || output == trace.Redacted || output == trace.NotCaptured
	if i < len(r.Steps) || hasOutput || r.StopReason == trace.Completed ||
		r.StopReason == trace.StepLimit || r.StopReason == "token_limit" || r.StopReason == "usage_unknown" || r.StopReason == trace.CheckError ||
		r.StopReason == trace.CheckpointError || r.StopReason == trace.InvalidResponse && m.FinishReason != "" {
		local.StopReason = trace.StepLimit
	}
	sum := local.Summary()
	st.Record = bounds(st.Record, r.Record)
	t.validate(m.Record, st.Record, m.StepID)
	if sum.ModelCalls > 0 {
		attrs := t.label("gen_ai.request.model", m.Model)
		attrs = append(attrs, t.enum("reins.finish_reason", m.FinishReason, "stop", "tool_calls", "length", "content_filter", "function_call", "error")...)
		attrs = appendUsage(attrs, sum.Usage, !m.StartedAt.IsZero() && !m.EndedAt.IsZero())
		model := t.add(step, "model", path, m.Record, time.Time{}, attrs...)
		if model == nil {
			model = step
		}
		seen := map[int]bool{}
		for j, a := range m.Attempts {
			if a.Number != 0 && seen[a.Number] {
				t.invalid = true
			}
			seen[a.Number] = true
			t.validate(a.Record, bounds(m.Record, st.Record), a.ModelCallID)
			attrs := append(t.label("reins.provider", a.Provider), t.ordinal(a.Number, j+1))
			t.add(model, "attempt", fmt.Sprintf("%s/%d", path, j+1), a.Record, time.Time{}, attrs...)
		}
	}
	// Both the tool request and its execution follow the model reply.
	toolBounds := st.Record
	if !m.EndedAt.IsZero() {
		toolBounds.StartedAt = m.EndedAt
	}
	for j, c := range st.ToolCalls {
		window := toolBounds
		if !c.RequestedAt.IsZero() {
			if !validTime(c.RequestedAt) || c.RequestedAt.Before(window.StartedAt) || c.RequestedAt.After(window.EndedAt) {
				t.invalid = true
			}
			window.StartedAt = c.RequestedAt
		}
		t.validate(c.Record, window, c.StepID)
		attrs := t.label("gen_ai.tool.name", c.Name)
		attrs = append(attrs, flag("reins.started", !c.StartedAt.IsZero()))
		attrs = append(attrs, t.enum("reins.approval", c.Approval, "approved", "rejected", "pending")...)
		attrs = append(attrs, t.enum("reins.result_source", c.ResultSource, "loop", "tool")...)
		t.add(step, "tool", fmt.Sprintf("%s/%d", path, j+1), c.Record, c.RequestedAt, attrs...)
	}
}

func convert(cfg Config, r trace.Run) (*collector.ExportTraceServiceRequest, Result, error) {
	// String literals also support the integration module's older SDK.
	terminal := map[trace.StopReason]trace.Status{
		trace.Completed: trace.Succeeded, trace.ContextCanceled: trace.Canceled,
		trace.StepLimit: trace.Stopped, "token_limit": trace.Stopped, "usage_unknown": trace.Stopped,
		trace.ModelError: trace.Failed, trace.InvalidResponse: trace.Failed, trace.CheckError: trace.Failed,
		trace.CheckpointError: trace.Failed, "preparation_error": trace.Failed,
	}
	if r.Version != 1 || strings.TrimSpace(r.ID) == "" || r.Status == "" || terminal[r.StopReason] != r.Status || r.StartedAt.IsZero() || r.EndedAt.IsZero() {
		return nil, Result{}, ErrInput
	}
	t := tree{id: TraceID(r.ID), records: map[string]bool{}, ids: map[string]bool{}, aliases: cfg.Aliases}
	t.validate(r.Record, trace.Record{}, "")
	sum := r.Summary()
	root := t.add(nil, "run", "", r.Record, time.Time{}, String("reins.stop_reason", string(r.StopReason)), num("reins.steps", int64(sum.Steps)), num("reins.model_calls", int64(sum.ModelCalls)), num("reins.attempts", int64(sum.Attempts)), num("reins.tools_started", int64(sum.ToolsStarted)), num("reins.tool_calls", int64(sum.ToolCalls)))
	root.Attributes = appendUsage(root.Attributes, sum.Usage, false)
	seen := map[int]bool{}
	for i, st := range r.Steps {
		if st.Number != 0 && seen[st.Number] {
			return nil, Result{}, ErrInput
		}
		seen[st.Number] = true
		t.step(root, r, st, i+1)
	}
	if t.invalid {
		return nil, Result{}, ErrInput
	}
	scope := &ot.ScopeSpans{Scope: &common.InstrumentationScope{Name: "github.com/neobinary997/reins/integrations/otel"}, Spans: t.spans}
	resourceSpans := &ot.ResourceSpans{Resource: &resource.Resource{Attributes: []*attr{String("service.name", cfg.ServiceName)}}, ScopeSpans: []*ot.ScopeSpans{scope}}
	return &collector.ExportTraceServiceRequest{ResourceSpans: []*ot.ResourceSpans{resourceSpans}}, Result{TraceID: hex.EncodeToString(t.id), RootID: hex.EncodeToString(root.SpanId), Spans: len(t.spans), Diagnostics: t.diagnostics}, nil
}
