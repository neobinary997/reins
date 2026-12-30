package langfuse_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neobinary997/reins/integrations/langfuse"
	"github.com/neobinary997/reins/integrations/otel"
	"github.com/neobinary997/reins/trace"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

func run(id string) trace.Run {
	at := time.Now().Add(-time.Second)
	return trace.Run{Version: 1, Record: trace.Record{ID: id, Status: trace.Succeeded, StartedAt: at, EndedAt: at.Add(time.Millisecond)}, StopReason: trace.Completed, Input: trace.Content{Text: "SECRET_prompt"}}
}

func config(url string) langfuse.Config {
	return langfuse.Config{BaseURL: url, ProjectID: "project", SecretKey: "SECRET_key"}
}
func ExampleNew() {
	// No credentials or network access are needed for validation.
	_, err := langfuse.New(langfuse.Config{BaseURL: "https://example.org"})
	fmt.Println(errors.Is(err, otel.ErrConfig))
	// Output: true
}

func TestConfig(t *testing.T) {
	for _, endpoint := range []string{"", "http://example.org", "https://example.org?secret", "https://user@host", "https://example.org/a/../b", "https://example.org/#x"} {
		if _, err := langfuse.New(config(endpoint)); err != otel.ErrConfig {
			t.Error(endpoint)
		}
	}
	for _, name := range []string{"LANGFUSE_BASE_URL", "LANGFUSE_PROJECT_ID", "LANGFUSE_SECRET_KEY"} {
		t.Setenv("LANGFUSE_BASE_URL", "https://example.org")
		t.Setenv("LANGFUSE_PROJECT_ID", "project")
		t.Setenv("LANGFUSE_SECRET_KEY", "key")
		if _, err := langfuse.NewFromEnv(); err != nil {
			t.Fatal(err)
		}
		t.Setenv(name, "")
		if _, err := langfuse.NewFromEnv(); err != otel.ErrConfig {
			t.Error(name)
		}
	}
}

func checkAuth(t *testing.T, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer SECRET_key" || r.Header.Get("langfuse-project-id") != "project" || r.Header.Get("x-langfuse-ingestion-version") != "4" {
		t.Error("invalid authentication")
	}
	h := r.Header.Clone()
	h.Del("Authorization")
	if strings.Contains(fmt.Sprint(h, r.URL), "SECRET_") {
		t.Error("leaked secret")
	}
}
func job(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"name":"otel-ingestion-job","id":"123"}`)
}

func TestTrace(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		checkAuth(t, r)
		data, _ := io.ReadAll(r.Body)
		var req collector.ExportTraceServiceRequest
		if r.URL.Path != "/proxy/api/public/otel/v1/traces" || proto.Unmarshal(data, &req) != nil || strings.Contains(req.String(), "SECRET_") || !strings.Contains(req.String(), "langfuse.observation.type") {
			t.Error("bad wire data")
		}
		job(w)
	}))
	defer srv.Close()
	c, err := langfuse.New(config(srv.URL + "/proxy/"))
	if err != nil || calls.Load() != 0 {
		t.Fatal(err)
	}
	r := run("0123456789ABCDEF0123456789ABCDEF")
	result, err := c.ExportTrace(t.Context(), r)
	if err != nil || result.TraceID != strings.ToLower(r.ID) || calls.Load() != 1 {
		t.Error(result, err)
	}
}
func TestIsolation(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("redirected") }))
	defer target.Close()
	for _, code := range []int{401, 303, 307, 0} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			if code == 0 {
				<-r.Context().Done()
				return
			}
			w.Header().Set("Location", target.URL)
			w.WriteHeader(code)
			io.WriteString(w, "SECRET_response")
		}))
		c, _ := langfuse.New(config(srv.URL))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		out, err := c.ExportTrace(ctx, run("id"))
		if code >= 300 && code < 400 && out.State != otel.Unknown {
			t.Error("ambiguous redirect", out.State)
		}
		cancel()
		srv.Close()
		if code == 0 && !errors.Is(err, context.DeadlineExceeded) || code != 0 && !errors.Is(err, otel.HTTPError(code)) || strings.Contains(fmt.Sprint(out, err), "SECRET_") {
			t.Error(out, err)
		}
		if _, err = c.ExportTrace(t.Context(), run("id")); !errors.Is(err, otel.ErrTransport) {
			t.Error(err)
		}
	}
}

func TestSameTree(t *testing.T) {
	got := make(chan *collector.ExportTraceServiceRequest, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		req := new(collector.ExportTraceServiceRequest)
		if proto.Unmarshal(b, req) != nil {
			t.Error("bad request")
		}
		got <- req
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer server.Close()
	c, _ := langfuse.New(config(server.URL))
	generic, _ := otel.New(otel.Config{Endpoint: server.URL + "/v1/traces", ServiceName: "reins"})
	r := run("historical")
	step := r.Record
	step.ID = "step"
	model := step
	model.ID = "model"
	r.Steps = []trace.Step{{Record: step, RunID: r.ID, Number: 1, ModelCall: trace.ModelCall{Record: model, StepID: step.ID}}}
	if _, err := generic.Export(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ExportTrace(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	a, b := <-got, <-got
	for _, s := range b.ResourceSpans[0].ScopeSpans[0].Spans {
		keep := s.Attributes[:0]
		for _, kv := range s.Attributes {
			if !strings.HasPrefix(kv.Key, "langfuse.") {
				keep = append(keep, kv)
			}
		}
		s.Attributes = keep
	}
	if !proto.Equal(a, b) {
		t.Error("platform changed OTLP facts")
	}
}

func TestEndpointPorts(t *testing.T) {
	for _, tc := range []struct {
		base string
		want error
	}{
		{"https://example.org", nil},
		{"http://[::1]:65535", nil},
		{"http://127.0.0.1:65536", otel.ErrConfig},
		{"https://example.org:99999999999999999999999", otel.ErrConfig},
		{"http://localhost:0", otel.ErrConfig},
	} {
		_, le := langfuse.New(config(tc.base))
		_, oe := otel.New(otel.Config{Endpoint: tc.base + "/v1/traces", ServiceName: "demo"})
		if !errors.Is(le, tc.want) || !errors.Is(oe, tc.want) {
			t.Errorf("%s: langfuse=%v otel=%v want=%v", tc.base, le, oe, tc.want)
		}
	}
}
