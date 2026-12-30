package otel_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/neobinary997/reins/integrations/otel"
	"github.com/neobinary997/reins/trace"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

func ExampleNew() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer server.Close()
	client, err := otel.New(otel.Config{Endpoint: server.URL + "/v1/traces", ServiceName: "demo", Client: server.Client()})
	if err != nil {
		panic(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result, err := client.Export(ctx, sample())
	fmt.Println(result.State, result.Spans, err)
	// Output: accepted 4 <nil>
}

func sample() trace.Run {
	at := time.Unix(1700000000, 0)
	rec := func(id string) trace.Record {
		return trace.Record{ID: id, Status: trace.Succeeded, StartedAt: at, EndedAt: at.Add(time.Second)}
	}
	return trace.Run{Version: 1, Record: rec("old-id"), StopReason: trace.Completed, Steps: []trace.Step{
		{Record: rec("step"), RunID: "old-id", Number: 1, ModelCall: trace.ModelCall{Record: rec("call"), StepID: "step", FinishReason: "stop", Attempts: []trace.Attempt{
			{Record: rec("try"), ModelCallID: "call", Number: 1},
		}}},
	}}
}

func receive(t *testing.T, check func(*collector.ExportTraceServiceRequest)) *otel.Exporter {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		var req collector.ExportTraceServiceRequest
		if err != nil || proto.Unmarshal(data, &req) != nil || r.Method != "POST" || r.URL.Path != "/v1/traces" || r.Header.Get("Content-Type") != "application/x-protobuf" {
			t.Error("invalid request")
			return
		}
		check(&req)
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	t.Cleanup(server.Close)
	client, err := otel.New(otel.Config{Endpoint: server.URL + "/v1/traces", ServiceName: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	return client
}
