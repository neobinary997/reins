package otel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neobinary997/reins/integrations/otel"
	"github.com/neobinary997/reins/trace"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	ot "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

func TestHistory(t *testing.T) {
	if os.Getenv("REINS_ID_CHILD") == "" {
		for range 2 {
			cmd := exec.Command(os.Args[0], "-test.run=^TestHistory$")
			cmd.Env = append(os.Environ(), "REINS_ID_CHILD=1")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
		}
		return
	}
	data, _ := json.Marshal(sample())
	var r trace.Run
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	e := receive(t, func(req *collector.ExportTraceServiceRequest) {
		spans := req.ResourceSpans[0].ScopeSpans[0].Spans
		for i, s := range spans {
			if i > 0 && !bytes.Equal(s.ParentSpanId, spans[i-1].SpanId) || len(s.SpanId) != 8 || s.StartTimeUnixNano != uint64(r.StartedAt.UnixNano()) || s.EndTimeUnixNano != uint64(r.EndedAt.UnixNano()) {
				t.Error("broken tree")
			}
		}
	})
	res, err := e.Export(t.Context(), r)
	if err != nil || res.TraceID != "8141ea911ed2492029ff1ffa1dec2d2a" || res.RootID != "767d383a500a1d8d" {
		t.Fatal(res, err)
	}
}

func intAttr(s *ot.Span, key string) int64 {
	for _, a := range s.Attributes {
		if a.Key == key {
			return a.Value.GetIntValue()
		}
	}
	return -1
}
func TestUsage(t *testing.T) {
	var zero, one, max int64 = 0, 1, math.MaxInt64
	for _, tc := range []struct {
		name           string
		first, second  *int64
		want, subtotal int64
		number         int
	}{
		{"zero", &zero, &zero, 0, 0, 2}, {"retry", &one, &one, 2, 2, 2}, {"missing", nil, &one, -1, 1, 2}, {"unknown", nil, nil, -1, 0, 2}, {"overflow", &max, &one, -1, max, 2}, {"legacy", &one, &one, 2, 2, 0}, {"gap", &one, &one, -1, 2, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := sample()
			st := &r.Steps[0]
			st.Number = 2 // A missing step affects only the run.
			a := st.ModelCall.Attempts[0]
			a.InputTokens = tc.first
			a.OutputTokens = &one
			b := a
			b.ID = "second"
			b.Number = tc.number
			b.InputTokens = tc.second
			a.Status = trace.Failed
			a.ErrorKind = "timeout"
			st.ModelCall.Attempts = []trace.Attempt{a, b}
			before := r.Clone()
			e := receive(t, func(req *collector.ExportTraceServiceRequest) {
				s := req.ResourceSpans[0].ScopeSpans[0].Spans
				if len(s) != 5 || s[2].GetStatus().GetCode() == ot.Status_STATUS_CODE_ERROR || s[3].GetStatus().GetCode() != ot.Status_STATUS_CODE_ERROR {
					t.Error("retry")
				}
				for i, span := range s {
					want := -int64(1)
					if i == 2 {
						want = tc.want
					}
					if intAttr(span, "gen_ai.usage.input_tokens") != want {
						t.Errorf("usage span %d: %v", i, span)
					}
				}
				if intAttr(s[0], "reins.usage.input_subtotal") != tc.subtotal || tc.number != 3 && intAttr(s[2], "gen_ai.usage.output_tokens") != 2 {
					t.Error("wrong subtotal or output")
				}
			})
			result, err := e.Export(t.Context(), r)
			if err != nil || !reflect.DeepEqual(before, r) || tc.number == 0 && len(result.Diagnostics) == 0 {
				t.Fatal(result, err)
			}
		})
	}
}

func TestPreparationErrorExport(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spans int
	}{
		{"before first step", 1},
		{"after tool step", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := sample()
			r.Status, r.StopReason, r.ErrorKind = trace.Failed, "preparation_error", "preparation_error"
			if tc.spans == 1 {
				r.Steps = nil
			} else {
				step := &r.Steps[0]
				step.ModelCall.FinishReason = "tool_calls"
				step.ToolCalls = []trace.ToolCall{{
					Record: trace.Record{ID: "tool", Status: trace.Succeeded, StartedAt: r.EndedAt, EndedAt: r.EndedAt},
					StepID: step.ID, CallID: "write", Name: "write", RequestedAt: r.EndedAt, ResultSource: "tool",
				}}
			}
			e := receive(t, func(req *collector.ExportTraceServiceRequest) {
				spans := req.ResourceSpans[0].ScopeSpans[0].Spans
				root := spans[0]
				if len(spans) != tc.spans || root.GetStatus().GetCode() != ot.Status_STATUS_CODE_ERROR ||
					lifecycleAttr(root.Attributes, "reins.stop_reason").GetStringValue() != "preparation_error" ||
					lifecycleAttr(root.Attributes, "error.type").GetStringValue() != "preparation_error" ||
					intAttr(root, "reins.steps") != int64(len(r.Steps)) || intAttr(root, "reins.tools_started") != int64(len(r.Steps)) {
					t.Errorf("unexpected spans: %v", spans)
				}
			})
			out, err := e.Export(t.Context(), r)
			if err != nil || out.State != otel.Accepted || len(out.Diagnostics) != 0 {
				t.Fatalf("export: %+v, %v", out, err)
			}
		})
	}
}

func TestRejectBeforeSending(t *testing.T) {
	e := receive(t, func(*collector.ExportTraceServiceRequest) { t.Error("sent invalid record") })
	for _, change := range []func(*trace.Run){
		func(r *trace.Run) { r.ID = "" }, func(r *trace.Run) { r.Version = 2 }, func(r *trace.Run) { r.Status = trace.Paused },
		func(r *trace.Run) { r.StartedAt = time.Time{} }, func(r *trace.Run) { r.EndedAt = r.StartedAt.Add(-time.Second) },
		func(r *trace.Run) { r.Steps[0].RunID = "another" }, func(r *trace.Run) { r.Steps[0].ModelCall.ID = "step" },
		func(r *trace.Run) { r.Steps[0].ModelCall.Attempts[0].ModelCallID = "other" },
		func(r *trace.Run) { r.Steps[0].EndedAt = r.EndedAt.Add(time.Second) },
	} {
		r := sample()
		change(&r)
		out, err := e.Export(t.Context(), r)
		if !errors.Is(err, otel.ErrInput) || out.State != otel.NotAttempted {
			t.Error(out, err)
		}
	}
}

func TestResponseAndRedaction(t *testing.T) {
	partial := func(n int64) []byte {
		p, _ := proto.Marshal(&collector.ExportTraceServiceResponse{PartialSuccess: &collector.ExportTracePartialSuccess{RejectedSpans: n, ErrorMessage: "SECRET_response"}})
		return p
	}
	for _, tc := range []struct {
		code  int
		data  []byte
		state otel.State
		err   error
	}{
		{200, []byte{0x0a, 0}, otel.Accepted, nil},
		{200, nil, otel.Accepted, nil}, {200, partial(0), otel.Warning, nil}, {200, partial(1), otel.Partial, otel.ErrPartial}, {200, partial(9), otel.Unknown, otel.ErrResponse},
		{401, nil, otel.Rejected, otel.HTTPError(401)}, {413, nil, otel.Rejected, otel.ErrSize}, {429, nil, otel.Rejected, otel.HTTPError(429)}, {503, nil, otel.Unknown, otel.HTTPError(503)},
		{200, []byte{0xff}, otel.Unknown, otel.ErrResponse}, {200, make([]byte, 1<<20+1), otel.Unknown, otel.ErrSize}, {0, nil, otel.Unknown, context.DeadlineExceeded},
	} {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			data, _ := io.ReadAll(r.Body)
			var req collector.ExportTraceServiceRequest
			if proto.Unmarshal(data, &req) != nil || strings.Contains(fmt.Sprint(r.Header, &req), "SECRET_") || strings.Contains(req.String(), "langfuse.") {
				t.Error("leak or malformed payload")
			}
			if tc.code == 0 {
				<-r.Context().Done()
				return
			}
			w.Header().Set("Content-Type", "application/x-protobuf")
			w.WriteHeader(tc.code)
			w.Write(tc.data)
		}))
		e, err := otel.New(otel.Config{Endpoint: server.URL + "/v1/traces", ServiceName: "test"})
		if err != nil {
			t.Fatal(err)
		}
		r := sample()
		r.Input.Text = "SECRET_input"
		r.Output.Text = "SECRET_output"
		r.Metadata = map[string]string{"SECRET_key": "SECRET_metadata"}
		r.ErrorText.Text = "SECRET_error"
		r.Artifacts = []trace.Artifact{{Ref: "SECRET_path"}}
		m := &r.Steps[0].ModelCall
		m.Model = "SECRET_model"
		m.Reply.Text = "SECRET_reply"
		m.Input.Text = "SECRET_source"
		m.Attempts[0].Provider = "SECRET_provider"
		r.Steps[0].ToolCalls = []trace.ToolCall{{RequestedAt: r.EndedAt, Name: "SECRET_tool", Arguments: trace.Content{Text: "SECRET_args"}, Result: trace.Content{Text: "SECRET_result"}}}
		before := r.Clone()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		out, err := e.Export(ctx, r)
		cancel()
		server.Close()
		if calls.Load() != 1 || !errors.Is(err, tc.err) || out.State != tc.state || strings.Contains(fmt.Sprint(out, err), "SECRET_") || !reflect.DeepEqual(r, before) {
			t.Errorf("%d: %+v %v", tc.code, out, err)
		}
	}
}

func TestCollectorCSV(t *testing.T) {
	file := os.Getenv("REINS_CSV_RUN")
	if file == "" {
		t.Skip("set REINS_CSV_RUN to an example run archive and REINS_OTLP_ENDPOINT to a local collector")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var record struct{ Input struct{ Trace trace.Run } }
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	r := record.Input.Trace
	e := receive(t, func(req *collector.ExportTraceServiceRequest) {
		spans := req.ResourceSpans[0].ScopeSpans[0].Spans
		index := 0
		next := func(kind string, parent []byte, rec trace.Record) []byte {
			s := spans[index]
			index++
			if s.Name != "reins."+kind || !bytes.Equal(s.ParentSpanId, parent) || s.StartTimeUnixNano != uint64(rec.StartedAt.UnixNano()) || s.EndTimeUnixNano != uint64(rec.EndedAt.UnixNano()) {
				t.Error("wrong span", index)
			}
			return s.SpanId
		}
		root := next("run", nil, r.Record)
		for _, step := range r.Steps {
			st := next("step", root, step.Record)
			model := next("model", st, step.ModelCall.Record)
			for _, a := range step.ModelCall.Attempts {
				next("attempt", model, a.Record)
			}
			for _, c := range step.ToolCalls {
				next("tool", st, c.Record)
			}
		}
		if index != 18 || !strings.Contains(spans[3].String(), "timeout") || !strings.Contains(spans[2].String(), "tool_calls") {
			t.Error("unexpected CSV trace")
		}
	})
	if _, err = e.Export(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	e, err = otel.New(otel.Config{Endpoint: os.Getenv("REINS_OTLP_ENDPOINT"), ServiceName: "csv"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := e.Export(ctx, r)
	if err != nil || out.State != otel.Accepted || out.Spans != 18 {
		t.Fatal(out, err)
	}
	t.Log(out)
}

func TestMissingSuccessfulAttempt(t *testing.T) {
	r := sample()
	r.Status = trace.Failed
	r.StopReason = trace.InvalidResponse
	r.Steps[0].Status = trace.Failed
	m := &r.Steps[0].ModelCall
	m.Status = trace.Failed
	m.FinishReason = "length"
	a := &m.Attempts[0]
	a.Status = trace.Failed
	a.ErrorKind = "timeout"
	n := int64(2)
	a.InputTokens = &n
	a.OutputTokens = &n
	e := receive(t, func(req *collector.ExportTraceServiceRequest) {
		s := req.ResourceSpans[0].ScopeSpans[0].Spans[2]
		if intAttr(s, "gen_ai.usage.input_tokens") != -1 || intAttr(s, "reins.usage.input_subtotal") != 2 {
			t.Error("failed attempt subtotal exported as complete")
		}
	})
	if _, err := e.Export(t.Context(), r); err != nil {
		t.Fatal(err)
	}
}

func TestUntimedFailure(t *testing.T) {
	r := sample()
	m := &r.Steps[0].ModelCall
	a := m.Attempts[0]
	a.ID = "retry"
	a.Number = 2
	m.Attempts = []trace.Attempt{{Record: trace.Record{ID: "first", Status: trace.Failed, ErrorKind: "timeout"}, ModelCallID: m.ID, Number: 1, Provider: "SECRET_provider"}, a}
	e := receive(t, func(req *collector.ExportTraceServiceRequest) {
		spans := req.ResourceSpans[0].ScopeSpans[0].Spans
		model := spans[2]
		if len(spans) != 4 || model.GetStatus().GetCode() == ot.Status_STATUS_CODE_ERROR || lifecycleAttr(model.Attributes, "reins.untimed.attempt.1/1.error.type").GetStringValue() != "timeout" {
			t.Error("lost attribution")
		}
	})
	if _, err := e.Export(t.Context(), r); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyReplyUsage(t *testing.T) {
	for _, tc := range []struct {
		name     string
		stop     trace.StopReason
		output   trace.ContentState
		complete bool
	}{
		{"completed", trace.Completed, "", false},
		{"canceled after reply", trace.ContextCanceled, trace.NotCaptured, false},
		{"canceled before reply", trace.ContextCanceled, trace.NotProduced, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := sample()
			r.StopReason, r.Output.State = tc.stop, tc.output
			if tc.stop == trace.ContextCanceled {
				r.Status = trace.Canceled
			}
			st := &r.Steps[0]
			st.Status, st.ModelCall.Status = "", ""
			a := &st.ModelCall.Attempts[0]
			n := int64(2)
			a.InputTokens, a.OutputTokens = &n, &n
			a.Status, a.ErrorKind = trace.Failed, "timeout"
			e := receive(t, func(req *collector.ExportTraceServiceRequest) {
				model := req.ResourceSpans[0].ScopeSpans[0].Spans[2]
				for _, d := range []string{"input", "output"} {
					key := "reins.usage." + d
					complete := lifecycleAttr(model.Attributes, key+"_complete")
					standard := intAttr(model, "gen_ai.usage."+d+"_tokens")
					subtotal := intAttr(model, key+"_subtotal")
					if complete == nil || complete.GetBoolValue() != tc.complete || tc.complete && standard != 2 || !tc.complete && (standard != -1 || subtotal != 2) {
						t.Errorf("%s complete=%v standard=%d subtotal=%d", d, complete, standard, subtotal)
					}
				}
			})
			if _, err := e.Export(t.Context(), r); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestUntimedModelUsage(t *testing.T) {
	for _, event := range []bool{true, false} {
		r := sample()
		m := &r.Steps[0].ModelCall
		m.EndedAt = time.Time{}
		n := int64(0)
		if !event {
			m.StartedAt = time.Time{}
			n = 7
		}
		m.Attempts[0].InputTokens = &n
		e := receive(t, func(req *collector.ExportTraceServiceRequest) {
			spans := req.ResourceSpans[0].ScopeSpans[0].Spans
			step := spans[1]
			attrs, prefix := step.Attributes, "reins.untimed.model.1."
			if event {
				if len(step.Events) != 1 || step.Events[0].Name != "reins.model" {
					t.Error("missing model event")
					return
				}
				attrs, prefix = step.Events[0].Attributes, ""
			}
			input := lifecycleAttr(attrs, prefix+"reins.usage.input_subtotal")
			outputComplete := lifecycleAttr(attrs, prefix+"reins.usage.output_complete")
			if input == nil || input.GetIntValue() != n || !lifecycleAttr(attrs, prefix+"reins.usage.input_complete").GetBoolValue() || outputComplete == nil || outputComplete.GetBoolValue() {
				t.Errorf("lost model usage: %v", attrs)
			}
			if len(spans) != 3 || strings.Contains(req.String(), "gen_ai.usage.") {
				t.Error("invented timed model or billable usage")
			}
		})
		if _, err := e.Export(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
}

func TestToolAfterModel(t *testing.T) {
	for _, tc := range []struct {
		name  string
		valid bool
	}{{"early request", false}, {"early start", false}, {"early end", false}, {"at reply", true}, {"unknown reply time", true}} {
		t.Run(tc.name, func(t *testing.T) {
			r := sample()
			r.Status, r.StopReason = trace.Stopped, trace.StepLimit
			st := &r.Steps[0]
			m := &st.ModelCall
			m.FinishReason = "tool_calls"
			at := m.EndedAt
			before := at.Add(-time.Nanosecond)
			tool := trace.ToolCall{Record: trace.Record{ID: "tool", Status: trace.Succeeded, StartedAt: at, EndedAt: at}, StepID: st.ID, RequestedAt: at}
			switch tc.name {
			case "early request":
				tool.RequestedAt = before
			case "early start":
				tool.RequestedAt, tool.StartedAt = time.Time{}, before
			case "early end":
				tool.RequestedAt, tool.StartedAt, tool.EndedAt = time.Time{}, time.Time{}, before
			case "unknown reply time":
				m.EndedAt = time.Time{}
			}
			st.ToolCalls = []trace.ToolCall{tool}
			e := receive(t, func(*collector.ExportTraceServiceRequest) {
				if !tc.valid {
					t.Error("sent invalid trace")
				}
			})
			out, err := e.Export(t.Context(), r)
			if tc.valid && (err != nil || out.State != otel.Accepted) || !tc.valid && (!errors.Is(err, otel.ErrInput) || out.State != otel.NotAttempted) {
				t.Fatal(out, err)
			}
		})
	}
}

func TestBudgetStopExport(t *testing.T) {
	for _, reason := range []trace.StopReason{"token_limit", "usage_unknown"} {
		t.Run(string(reason), func(t *testing.T) {
			r := sample()
			r.Status, r.StopReason = trace.Stopped, reason
			st := &r.Steps[0]
			st.ModelCall.FinishReason = "tool_calls"
			st.ToolCalls = []trace.ToolCall{{Record: trace.Record{ID: "tool", Status: trace.Succeeded, StartedAt: r.EndedAt, EndedAt: r.EndedAt}, StepID: st.ID, CallID: "write", Name: "write", RequestedAt: r.EndedAt, ResultSource: "tool"}}
			n := int64(5)
			st.ModelCall.Attempts[0].InputTokens = &n
			if reason == "token_limit" {
				st.ModelCall.Attempts[0].OutputTokens = &n
			}
			e := receive(t, func(req *collector.ExportTraceServiceRequest) {
				root := req.ResourceSpans[0].ScopeSpans[0].Spans[0]
				if root.GetStatus().GetCode() == ot.Status_STATUS_CODE_ERROR || lifecycleAttr(root.Attributes, "reins.stop_reason").GetStringValue() != string(reason) || intAttr(root, "reins.tools_started") != 1 {
					t.Errorf("unexpected root: %v", root)
				}
			})
			if result, err := e.Export(t.Context(), r); err != nil || result.State != otel.Accepted {
				t.Fatalf("%+v %v", result, err)
			}
		})
	}
}
