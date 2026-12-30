package langfuse_test

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/integrations/langfuse"
	"github.com/neobinary997/reins/integrations/otel"
	"github.com/neobinary997/reins/trace"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	ot "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

func batchFixture(t *testing.T) batch.Result {
	t.Helper()
	a := batch.Archive{ID: "batch", Variant: "base", SuiteRevision: "v1", Repeats: 1}
	for _, id := range []string{"a", "b", "c", "d"} {
		a.Cases = append(a.Cases, eval.CaseSpec{ID: id, Required: []string{"check"}})
		s := batch.ArchivedSample{Round: 1, CaseID: id, RunID: "run-" + id, Status: batch.Completed, StopReason: trace.Completed}
		s.Report = &eval.Report{Summary: trace.Summary{Steps: 1, ModelCalls: 1, Attempts: 1}, CaseID: id, RunID: s.RunID, Results: []eval.Result{{Name: "check", Verdict: eval.Verdict{Status: eval.Pass, Reason: "SECRET_reason"}}}}
		a.Samples = append(a.Samples, s)
	}
	a.Samples[2].Report = nil
	a.Samples[2].Status = batch.Errored
	a.Samples[2].Stages = []batch.Stage{batch.StageCollect}
	a.Samples[3] = batch.ArchivedSample{Round: 1, CaseID: "d", Status: batch.NotStarted}
	result, err := a.Restore()
	if err != nil {
		t.Fatal(err)
	}
	for i := range result.Samples[:3] {
		s := &result.Samples[i]
		r := run(s.RunID)
		record := r.Record
		record.ID = "step-" + s.CaseID
		call := record
		call.ID = "call-" + s.CaseID
		attempt := record
		attempt.ID = "attempt-" + s.CaseID
		r.Steps = []trace.Step{{Record: record, RunID: r.ID, Number: 1, ModelCall: trace.ModelCall{
			Record: call, StepID: record.ID, FinishReason: "stop", Attempts: []trace.Attempt{{Record: attempt, ModelCallID: call.ID, Number: 1}},
		}}}
		s.Input = &eval.Input{Case: eval.Case{ID: s.CaseID, Input: "SECRET_case"}, Trace: r}
	}
	return result
}

func batchClient(t *testing.T, handler http.HandlerFunc) *langfuse.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := langfuse.New(config(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestBatchReject(t *testing.T) {
	var calls atomic.Int32
	c := batchClient(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(400) })
	for name, change := range map[string]func(*batch.Result){
		"foreign trace": func(b *batch.Result) { b.Samples[2].Input.Trace = run("foreign") },
		"wrong case":    func(b *batch.Result) { b.Samples[2].Input.Case.ID = "a" },
		"changed usage": func(b *batch.Result) {
			n := int64(42)
			b.Samples[1].Input.Trace.Steps[0].ModelCall.Attempts[0].InputTokens = &n
		},
		"wrong report": func(b *batch.Result) { b.Samples[1].Report.RunID = "foreign" },
		"duplicate":    func(b *batch.Result) { b.Samples[2] = b.Samples[1] },
		"revision":     func(b *batch.Result) { b.SuiteRevision = "v2" },
		"paused":       func(b *batch.Result) { b.Samples[2].Input.Trace.Status = trace.Paused },
	} {
		t.Run(name, func(t *testing.T) {
			b := batchFixture(t)
			change(&b)
			if _, err := c.ExportBatch(t.Context(), b); err == nil || calls.Load() != 0 {
				t.Fatal(err, calls.Load())
			}
		})
	}
}

func TestBatchCheckAliases(t *testing.T) {
	for _, kind := range []string{"same check", "different check", "check error"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path == "/api/public/scores" {
					readScore(t, r)
					accepted(w)
					return
				}
				job(w)
			}))
			defer srv.Close()
			cfg := config(srv.URL)
			cfg.Aliases = map[string]string{"check": "quality", "other": "quality"}
			c, err := langfuse.New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			b := batchFixture(t)
			a, err := b.Archive()
			if err != nil {
				t.Fatal(err)
			}
			second := a.Samples[1].Report
			switch kind {
			case "different check":
				a.Cases[1].Required = []string{"other"}
				second.Results[0].Name = "other"
			case "check error":
				second.Results = nil
				second.Errors = []eval.CheckError{{Name: "other"}}
			}
			restored, err := a.Restore()
			if err != nil {
				t.Fatal(err)
			}
			for i := range restored.Samples {
				restored.Samples[i].Input = b.Samples[i].Input
			}
			out, err := c.ExportBatch(t.Context(), restored)
			if kind == "same check" {
				if err != nil || out.Sent != 3 || calls.Load() != 7 {
					t.Fatal(out, err, calls.Load())
				}
			} else if !errors.Is(err, otel.ErrInput) || calls.Load() != 0 {
				t.Fatal(err, calls.Load())
			}
		})
	}
}

func TestBatchWire(t *testing.T) {
	traces := make(chan []*ot.Span, 4)
	scores := make(chan wireScore, 8)
	c := batchClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/public/scores" {
			scores <- readScore(t, r)
			accepted(w)
			return
		}
		checkAuth(t, r)
		data, _ := io.ReadAll(r.Body)
		var req collector.ExportTraceServiceRequest
		if r.URL.Path != "/api/public/otel/v1/traces" || proto.Unmarshal(data, &req) != nil || strings.Contains(req.String(), "SECRET_") {
			t.Error("invalid trace")
		}
		var spans []*ot.Span
		for _, resource := range req.ResourceSpans {
			for _, scope := range resource.ScopeSpans {
				spans = append(spans, scope.Spans...)
			}
		}
		traces <- spans
		job(w)
	})
	b := batchFixture(t)
	slices.Reverse(b.Samples)
	got, err := c.ExportBatch(t.Context(), b)
	if err != nil || got.Planned != 4 || got.Sent != 3 || got.Missing != 1 || got.Failed != 0 || len(got.Samples) != 4 || len(traces) != 3 || len(scores) != 4 {
		t.Fatal(got, err)
	}
	byTrace := map[string]langfuse.SampleResult{}
	for _, s := range got.Samples {
		if s.CaseID == "d" {
			continue
		}
		if s.RunID != "run-"+s.CaseID || s.Round != 1 || s.Err != nil || s.Trace.TraceID == "" {
			t.Fatal(s)
		}
		byTrace[s.Trace.TraceID] = s
	}
	items := map[string]bool{}
	var name string
	for range 3 {
		spans := <-traces
		if len(spans) < 2 {
			t.Fatal("missing child spans")
		}
		s := byTrace[hex.EncodeToString(spans[0].TraceId)]
		if s.ItemID == "" || items[s.ItemID] || s.DatasetID == "" || s.ExperimentID == "" ||
			s.DatasetID != got.Samples[0].DatasetID || s.ExperimentID != got.Samples[0].ExperimentID {
			t.Fatal(s)
		}
		items[s.ItemID] = true
		roots := 0
		for _, span := range spans {
			attrs := map[string]string{}
			for _, kv := range span.Attributes {
				attrs[kv.Key] = kv.Value.GetStringValue()
			}
			const prefix = "langfuse.experiment."
			if name == "" {
				name = attrs[prefix+"name"]
			}
			if name == "" || attrs[prefix+"name"] != name || attrs[prefix+"id"] != s.ExperimentID ||
				attrs[prefix+"dataset.id"] != s.DatasetID || attrs[prefix+"item.id"] != s.ItemID ||
				attrs[prefix+"item.root_observation_id"] != s.Trace.RootID || hex.EncodeToString(span.TraceId) != s.Trace.TraceID {
				t.Error(attrs)
			}
			if len(span.ParentSpanId) == 0 {
				roots++
				if hex.EncodeToString(span.SpanId) != s.Trace.RootID {
					t.Error("wrong root")
				}
			}
		}
		if roots != 1 {
			t.Error(roots)
		}
	}
	counts := map[string]int{}
	for range 4 {
		counts[byTrace[(<-scores).TraceID].CaseID]++
	}
	if counts["a"] != 2 || counts["b"] != 2 {
		t.Error(counts)
	}
}

func TestBatchMissingTrace(t *testing.T) {
	b := batchFixture(t)
	a, err := b.Archive()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := a.Restore()
	if err != nil {
		t.Fatal(err)
	}
	c := batchClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected request"); w.WriteHeader(400) })
	got, err := c.ExportBatch(t.Context(), restored)
	if err != nil || got.Missing != 4 || got.Sent != 0 || got.Failed != 0 {
		t.Fatal(got, err)
	}
}

func TestBatchPartial(t *testing.T) {
	var traces, scores atomic.Int32
	c := batchClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/public/scores" {
			scores.Add(1)
			readScore(t, r)
			accepted(w)
			return
		}
		if traces.Add(1) == 1 {
			w.WriteHeader(400)
			return
		}
		job(w)
	})
	got, err := c.ExportBatch(t.Context(), batchFixture(t))
	if err == nil || got.Failed != 1 || got.Sent != 2 || got.Missing != 1 || traces.Load() != 3 || scores.Load() != 2 {
		t.Fatal(got, err, traces.Load(), scores.Load())
	}
}

func TestBatchCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	c := batchClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		cancel()
		job(w)
	})
	_, err := c.ExportBatch(ctx, batchFixture(t))
	if !errors.Is(err, context.Canceled) || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

func TestBatchMalformedTraceReceipt(t *testing.T) {
	var scores atomic.Int32
	c := batchClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/public/scores" {
			scores.Add(1)
			accepted(w)
			return
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		// partial_success.rejected_spans encoded as a string instead of int64.
		w.Write([]byte{0x0a, 3, 0x0a, 1, '1'})
	})
	out, err := c.ExportBatch(t.Context(), batchFixture(t))
	if !errors.Is(err, otel.ErrResponse) || out.Sent != 0 || out.Failed != 3 || scores.Load() != 0 {
		t.Fatalf("err=%v sent=%d failed=%d scores=%d", err, out.Sent, out.Failed, scores.Load())
	}
	for _, s := range out.Samples {
		if !s.Missing && (s.Trace.State != otel.Unknown || !errors.Is(s.Err, otel.ErrResponse)) {
			t.Error(s.Trace.State, s.Err)
		}
	}
}
