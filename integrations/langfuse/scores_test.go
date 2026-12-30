package langfuse_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/integrations/langfuse"
	"github.com/neobinary997/reins/integrations/otel"
	"github.com/neobinary997/reins/trace"
)

type wireScore struct {
	ID, TraceID, Name, DataType string
	Value                       any
	Timestamp                   time.Time
}

func readScore(t *testing.T, r *http.Request) wireScore {
	checkAuth(t, r)
	var scores []wireScore
	data, _ := io.ReadAll(r.Body)
	if r.URL.Path != "/api/public/scores" || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || strings.Contains(string(data), "SECRET_") || json.Unmarshal(data, &scores) != nil || len(scores) != 1 {
		t.Error("invalid or unsafe score")
		return wireScore{}
	}
	return scores[0]
}

func accepted(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(202)
	io.WriteString(w, `{"message":"Accepted"}`)
}
func report() eval.Report {
	return eval.Report{CaseID: "SECRET_csv", RunID: "SECRET_run", Results: []eval.Result{
		{Name: "TestCSV", Verdict: eval.Verdict{Status: eval.Pass, Reason: "SECRET_reason"}},
		{Name: "TestCompatibility", Verdict: eval.Verdict{Status: eval.Fail, Reason: "SECRET_source"}},
		{Name: "SECRET_diagnostic", Verdict: eval.Verdict{Status: eval.InsufficientEvidence, Reason: "SECRET_evidence"}},
	}, Errors: []eval.CheckError{{Name: "SECRET_checker"}}}
}
func TestScores(t *testing.T) {
	received := make(chan wireScore, 50)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { received <- readScore(t, r); accepted(w) }))
	defer server.Close()
	cfg := config(server.URL)
	cfg.Aliases = map[string]string{"TestCSV": "csv", "TestCompatibility": "compat"}
	c, _ := langfuse.New(cfg)
	r := report()
	opts := langfuse.ReportOptions{Version: "SECRET_v1", Timestamp: time.Unix(1700000000, 0)}
	send := func(want ...any) []langfuse.ScoreResult {
		t.Helper()
		before, _ := json.Marshal(r)
		res, err := c.ExportReport(t.Context(), r, opts)
		after, _ := json.Marshal(r)
		if err != nil || len(res) != len(want) || len(received) != len(want) || string(before) != string(after) {
			t.Fatal(res, err)
		}
		for i, val := range want {
			s := <-received
			if s.Value != val || s.ID != res[i].ID || s.Timestamp != opts.Timestamp.UTC() || res[i].State != otel.Accepted || s.DataType == "BOOLEAN" != (s.Name == "reins.task") {
				t.Fatal(i, s)
			}
		}
		return res
	}
	values := []any{"pass", "fail", "insufficient_evidence", "check_error"}
	first := send(values...)
	if !reflect.DeepEqual(first, send(values...)) {
		t.Fatal("unstable IDs")
	}
	opts.Version = "v2"
	if first[0].ID == send(values...)[0].ID {
		t.Fatal("version collision")
	}
	opts.Case = &eval.CaseSpec{ID: r.CaseID, Required: []string{"TestCSV", "TestCompatibility", "missing"}}
	send(append(values, float64(0))...)
	opts.Case.Required = []string{"TestCSV", "missing"}
	send(values...)
	opts.Case.Required = []string{"TestCSV"}
	send(append(values, float64(1))...)
	r.Results = r.Results[:1]
	r.Errors = nil
	send("pass", float64(1))
	for _, mutate := range []func(*eval.Report, *langfuse.ReportOptions){
		func(r *eval.Report, o *langfuse.ReportOptions) { tr := run("other"); o.Run = &tr },
		func(r *eval.Report, o *langfuse.ReportOptions) { r.CaseID = "other" },
		func(r *eval.Report, o *langfuse.ReportOptions) { r.RunID = " " },
		func(r *eval.Report, o *langfuse.ReportOptions) { r.Results[0].Name = "" },
		func(r *eval.Report, o *langfuse.ReportOptions) { r.Results[0].Status = "bad" },
		func(r *eval.Report, o *langfuse.ReportOptions) { r.Errors[0].Name = "TestCSV" },
		func(r *eval.Report, o *langfuse.ReportOptions) { r.Results = append(r.Results, r.Results[0]) },
	} {
		bad, o := report(), opts
		mutate(&bad, &o)
		if _, err := c.ExportReport(t.Context(), bad, o); err != otel.ErrInput {
			t.Fatal(err)
		}
	}
	cfg.Aliases["TestCSV"] = "compat"
	c, _ = langfuse.New(cfg)
	if _, err := c.ExportReport(t.Context(), report(), opts); err != otel.ErrInput || len(received) != 0 {
		t.Fatal("alias conflict")
	}
}

func TestReportTraceBinding(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*trace.Run)
		valid  bool
	}{
		{"original", func(*trace.Run) {}, true},
		{"legacy", func(r *trace.Run) {
			r.Steps[0].RunID = ""
			r.Steps[0].ModelCall.Attempts[0].ModelCallID = ""
		}, true},
		{"version", func(r *trace.Run) { r.Version = 2 }, false},
		{"step", func(r *trace.Run) { r.Steps[0].RunID = "foreign" }, false},
		{"attempt", func(r *trace.Run) { r.Steps[0].ModelCall.Attempts[0].ModelCallID = "foreign" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := batchClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				readScore(t, r)
				accepted(w)
			})
			b := batchFixture(t)
			s := b.Samples[0]
			r := &s.Input.Trace
			tc.change(r)
			_, err := c.ExportReport(t.Context(), *s.Report, langfuse.ReportOptions{Version: b.SuiteRevision, Run: r, Case: &b.Cases[0]})
			if tc.valid {
				if err != nil || calls.Load() != 2 {
					t.Fatal(err, calls.Load())
				}
			} else if !errors.Is(err, otel.ErrInput) || calls.Load() != 0 {
				t.Fatal(err, calls.Load())
			}
		})
	}
}

func TestPartialScores(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		readScore(t, r)
		switch calls.Add(1) {
		case 1:
			accepted(w)
		case 2:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(207)
			io.WriteString(w, `{"accepted":0,"rejected":1,"errors":[{"message":"SECRET_response"}]}`)
		case 3:
			<-r.Context().Done()
		default:
			t.Error("sent after cancellation")
		}
	}))
	defer server.Close()
	c, _ := langfuse.New(config(server.URL))
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	scores, err := c.ExportReport(ctx, report(), langfuse.ReportOptions{Version: "1", Timestamp: time.Now()})
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, otel.ErrPartial) || strings.Contains(fmt.Sprint(err), "SECRET_") {
		t.Fatal(err)
	}
	for i, state := range []otel.State{otel.Accepted, otel.Rejected, otel.Unknown, otel.NotAttempted} {
		if scores[i].State != state {
			t.Error(scores)
		}
	}
}
