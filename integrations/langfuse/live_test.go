package langfuse_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/integrations/langfuse"
	"github.com/neobinary997/reins/integrations/otel"
	"github.com/neobinary997/reins/trace"
)

func live(t *testing.T) (*langfuse.Client, context.Context) {
	t.Helper()
	if os.Getenv("REINS_LANGFUSE_LIVE") != "1" {
		t.Skip("explicit opt-in required")
	}
	c, err := langfuse.NewFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(cancel)
	return c, ctx
}

func csvRecord(t *testing.T) (trace.Run, eval.Report) {
	data, err := os.ReadFile(os.Getenv("REINS_CSV_RUN"))
	if err != nil {
		t.Fatal(err)
	}
	var record struct {
		Input  struct{ Trace trace.Run }
		Report eval.Report
	}
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	return record.Input.Trace, record.Report
}

func query(t *testing.T, ctx context.Context, path string, out any) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(os.Getenv("LANGFUSE_BASE_URL"), "/")+"/api/public/"+path, nil)
	if err != nil {
		t.Fatal("invalid query")
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("LANGFUSE_SECRET_KEY"))
	req.Header.Set("langfuse-project-id", os.Getenv("LANGFUSE_PROJECT_ID"))
	client := http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal("query failed")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil || resp.StatusCode != 200 || strings.Contains(string(data), "SECRET_") || json.Unmarshal(data, out) != nil {
		t.Fatalf("invalid or unsafe query response (%d)", resp.StatusCode)
	}
}

type observation struct {
	ID, TraceID, Name, Type, Level, ParentObservationID string
	UsageDetails                                        map[string]int64
	Input, Output                                       any
}

func observations(t *testing.T, ctx context.Context, id string, n int) []observation {
	t.Helper()
	for {
		var page struct{ Data []observation }
		query(t, ctx, "v2/observations?fields=core,basic,io,metadata,usage,model&limit=100&traceId="+id, &page)
		if len(page.Data) >= n {
			return page.Data
		}
		select {
		case <-ctx.Done():
			t.Fatalf("last visible count %d of %d", len(page.Data), n)
		case <-time.After(time.Second):
		}
	}
}

func TestLiveTrace(t *testing.T) {
	c, ctx := live(t)
	for _, known := range []bool{false, true} {
		r, _ := csvRecord(t)
		r.ID = fmt.Sprintf("%d-%s", time.Now().UnixNano(), r.ID)
		for i := range r.Steps {
			r.Steps[i].RunID = r.ID
		}
		if known {
			for i := range r.Steps {

				for j := range r.Steps[i].ModelCall.Attempts {
					a := &r.Steps[i].ModelCall.Attempts[j]
					in, out := int64(2), int64(3)
					a.InputTokens = &in
					a.OutputTokens = &out
				}
			}
		}
		r.Input = trace.Content{State: trace.Complete, Text: "SECRET_prompt"}
		r.Output = trace.Content{State: trace.Complete, Text: "SECRET_answer"}
		r.Steps[0].ToolCalls[0].Arguments.Text = "SECRET_args"
		out, err := c.ExportTrace(ctx, r)
		if err != nil || out.State != otel.Accepted {
			t.Fatal(out, err)
		}
		rows := observations(t, ctx, out.TraceID, 18)
		counts := map[string]int{}
		ids := map[string]observation{}
		for _, o := range rows {
			ids[o.ID] = o
		}
		var in, output, failed int64
		for _, o := range rows {
			counts[o.Type]++
			parent := map[string]string{"reins.step": "reins.run", "reins.model": "reins.step", "reins.tool": "reins.step", "reins.attempt": "reins.model"}[o.Name]
			if o.Type == "TOOL" {
				parent = "reins.step"
			}
			if o.TraceID != out.TraceID || o.Input != nil || o.Output != nil || ids[o.ParentObservationID].Name != parent || o.Name == "reins.run" && o.ID != out.RootID {
				t.Errorf("invalid observation %s %s", o.Name, o.ID)
			}
			in += o.UsageDetails["input"]
			output += o.UsageDetails["output"]
			if o.Level == "ERROR" && o.Name == "reins.attempt" {
				failed++
			}
			if !known && len(o.UsageDetails) > 0 {
				t.Errorf("unknown usage %v", o.UsageDetails)
			}
		}
		t.Log(out.TraceID, counts, failed, in, output)
		if fmt.Sprint(counts) != "map[AGENT:1 GENERATION:4 SPAN:9 TOOL:4]" || failed != 1 || known && (in != 10 || output != 15) {
			t.Error("incorrect tree or usage")
		}
	}
}

func TestLiveScores(t *testing.T) {
	c, ctx := live(t)
	r, _ := csvRecord(t)
	if _, err := c.ExportTrace(ctx, r); err != nil {
		t.Fatal(err)
	}
	_, report := csvRecord(t)
	spec := eval.CaseSpec{ID: "csv", Required: []string{"TestCSV", "TestCompatibility"}}
	expected := map[string]string{}
	for _, version := range []string{"v1", "v1", "v2"} {
		scores, err := c.ExportReport(ctx, report, langfuse.ReportOptions{Version: version, Run: &r, Case: &spec})
		if err != nil {
			t.Fatal(scores, err)
		}
		for i, s := range scores {
			if i < len(report.Results) {
				expected[s.ID] = string(report.Results[i].Status)
			} else {
				expected[s.ID] = "true"
			}
		}
		for {
			var page struct {
				Data []struct {
					ID      string
					Value   any
					Subject struct{ ID, Kind string }
				}
			}
			query(t, ctx, "v3/scores?fields=subject&traceId="+r.ID, &page)
			values := map[string]string{}
			for _, s := range page.Data {
				if s.Subject.ID != r.ID || s.Subject.Kind != "trace" || expected[s.ID] != fmt.Sprint(s.Value) {
					t.Fatalf("wrong score %s %v %v", s.ID, s.Value, s.Subject)
				}
				values[s.ID] = fmt.Sprint(s.Value)
			}
			if len(values) == len(expected) {
				t.Log(version, "unique IDs", len(values), "rows", len(page.Data))
				if len(values) != len(page.Data) {
					t.Fatal("duplicate scores")
				}
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("visible %d of %d", len(values), len(expected))
			case <-time.After(2 * time.Second):
			}
		}
	}
	if len(expected) != 10 {
		t.Fatal("version collision")
	}
}

// TestLiveCSVReadback only reads the experiments already created by examples/csv.
func TestLiveCSVReadback(t *testing.T) {
	dir := os.Getenv("REINS_CSV_DIR")
	if dir == "" {
		t.Skip("set REINS_CSV_DIR after running the CSV example")
	}
	_, ctx := live(t)
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) != 2 {
		t.Fatal("expected two run archives")
	}
	for _, file := range files {
		t.Setenv("REINS_CSV_RUN", file)
		r, report := csvRecord(t)
		if !regexp.MustCompile("^[0-9a-f]{32}$").MatchString(r.ID) {
			t.Fatal("invalid id")
		}
		rows := observations(t, ctx, r.ID, 18)
		counts := map[string]int{}
		var failed int
		for _, o := range rows {
			counts[o.Type]++
			if o.TraceID != r.ID || o.Type != "AGENT" && (o.Input != nil || o.Output != nil) {
				t.Fatal("unsafe observation")
			}
			if o.Level == "ERROR" && o.Name == "reins.attempt" {
				failed++
			}
			if o.Type == "AGENT" && (!strings.HasPrefix(fmt.Sprint(o.Input), "case-") || !strings.HasPrefix(fmt.Sprint(o.Output), "redacted: stop=completed task=")) {
				t.Fatal("unsafe summary")
			}
		}
		if fmt.Sprint(counts) != "map[AGENT:1 GENERATION:4 SPAN:9 TOOL:4]" || failed != 1 {
			t.Fatal(counts, failed)
		}
		expected := map[string]any{}
		for _, v := range report.Results {
			expected["reins.check."+v.Name] = string(v.Status)
		}
		expected["reins.task"] = expected["reins.check.TestCompatibility"] == "pass" && expected["reins.check.TestCSV"] == "pass"
		for {
			var page struct {
				Data []struct {
					ID, Name string
					Value    any
					Subject  struct{ ID, Kind string }
				}
			}
			query(t, ctx, "v3/scores?fields=subject&traceId="+r.ID, &page)
			ids := map[string]bool{}
			got := map[string]any{}
			for _, s := range page.Data {
				if s.Subject.ID != r.ID || s.Subject.Kind != "trace" || ids[s.ID] {
					t.Fatal("wrong subject or duplicate score")
				}
				ids[s.ID] = true
				got[s.Name] = s.Value
			}
			if len(ids) == 5 && reflect.DeepEqual(got, expected) {
				t.Log(r.ID, counts, "timeouts", failed, got)
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("last score count %d", len(ids))
			case <-time.After(2 * time.Second):
			}
		}
	}
}
