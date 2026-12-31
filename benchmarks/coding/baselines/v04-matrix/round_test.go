package matrix_test

import (
	"encoding/json"
	"io"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/benchmarks/coding/matrix"
	"github.com/neobinary997/reins/trace"
)

// Check the archived plans and reports independently of the two SDK builds.
// Reading the records must not start Docker, a model, or a tool.
func readRound(t *testing.T) (map[string]batch.Result, map[string]map[string]*int64) {
	t.Helper()
	path := os.Getenv("REINS_MATRIX_ROUND")
	if path == "" {
		path = "round-1.jsonl"
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	results := map[string]batch.Result{}
	counts := map[string]map[string]*int64{}
	for {
		var entry struct {
			Batch   batch.Archive
			WallNS  int64
			Metrics map[string]map[string]*int64
		}
		if err := dec.Decode(&entry); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		r, err := entry.Batch.Restore()
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := results[r.ID]; exists || entry.WallNS <= 0 || len(entry.Metrics) != len(r.Samples) || r.Repeats != 1 {
			t.Fatalf("invalid batch %q", r.ID)
		}
		results[r.ID] = r
		for _, s := range r.Samples {
			if counts[s.RunID] != nil || s.RunID == "" || s.Status != batch.Completed || s.StopReason != trace.Completed || s.Report == nil || len(s.Report.Errors) != 0 || len(s.Errors) != 0 {
				t.Fatalf("%s: invalid sample %s", r.ID, s.CaseID)
			}
			counts[s.RunID] = entry.Metrics[s.RunID]
			fields := entry.Metrics[s.RunID]
			for _, k := range []string{"BeforeBytes", "AfterBytes", "Requests", "Hints", "Restores", "ExactRereads", "RepeatedTests"} {
				if fields[k] == nil || *fields[k] < 0 {
					t.Fatalf("%s: invalid %s", s.RunID, k)
				}
			}
			summary := s.Report.Summary
			if *fields["Requests"] != int64(summary.ModelCalls) || *fields["BeforeBytes"] == 0 || *fields["AfterBytes"] == 0 ||
				summary.Duration <= 0 || int64(summary.Duration) > entry.WallNS || summary.ToolsStarted != summary.ToolCalls {
				t.Fatalf("%s: inconsistent counts or duration", s.RunID)
			}
			t.Logf("%s %s run=%s requests=%d tools=%d bytes=%d hints=%d restores=%d exactRereads=%d repeatedTests=%d",
				r.Variant, s.CaseID, s.RunID, summary.ModelCalls, summary.ToolsStarted, *fields["AfterBytes"], *fields["Hints"], *fields["Restores"], *fields["ExactRereads"], *fields["RepeatedTests"])
		}
	}
	if len(results) != 30 || len(counts) != 50 {
		t.Fatalf("got %d batches and %d runs", len(results), len(counts))
	}
	return results, counts
}

func TestOfflineRound(t *testing.T) {
	results, counts := readRound(t)
	for _, local := range []bool{false, true} {
		for _, suite := range []struct {
			name, revision string
			ids, checks    []string
		}{
			{"revision", "csv-revision-v1/steps=3/timeout=3m", []string{"revision"}, []string{"completed", "output_equals"}},
			{"reference", "reins-history-v1/steps=20/timeout=5m0s", []string{"batch-paused-run", "csv-acceptance-order", "eval-snapshot-isolation"}, []string{"completed", "public_tests", "acceptance_tests"}},
			{"long-log-reference", "reins-long-log-v1/steps=20/timeout=5m0s", []string{"eval-snapshot-long-log"}, []string{"completed", "public_tests", "acceptance_tests"}},
		} {
			revision := suite.revision
			if local {
				revision += "/run-tokens=100"
			}
			groups := map[string]batch.Result{}
			for _, group := range []string{"A", "B", "C", "D", "E"} {
				v := matrix.Variant{Group: group, Local: local}
				id := v.ID() + "-" + suite.name
				r := results[id]
				if r.Variant != v.ID() || r.SuiteRevision != revision || len(r.Cases) != len(suite.ids) {
					t.Fatalf("%s: missing or incompatible batch", id)
				}
				for i, c := range r.Cases {
					if c.ID != suite.ids[i] || !slices.Equal(c.Required, suite.checks) {
						t.Fatalf("%s: changed plan", id)
					}
					sample := r.Samples[i]
					s := sample.Report.Summary
					checkMetrics(t, v, sample, counts[sample.RunID])
					if group == "B" {
						a := groups["A"].Samples[i]
						if !reflect.DeepEqual(counts[a.RunID], counts[sample.RunID]) || a.Report.Summary.ToolsStarted != s.ToolsStarted {
							t.Fatalf("%s %s: upgrade changed unmodified requests or tools", id, c.ID)
						}
					}
					u := s.Usage
					if local {
						if !u.InputComplete || !u.OutputComplete || s.Attempts != s.ModelCalls || u.InputTokens != int64(s.ModelCalls)*8 || u.OutputTokens != int64(s.ModelCalls)*2 || u.InputTokens+u.OutputTokens > 100 {
							t.Fatalf("%s: invalid synthetic usage", id)
						}
					} else if u != (trace.Usage{}) || s.Attempts != 0 {
						t.Fatalf("%s: expected unmetered preset", id)
					}
				}
				groups[group] = r
			}
			for _, pair := range []string{"AE", "AB", "BC", "BD", "CE", "DE"} {
				diff, err := batch.Compare(groups[pair[:1]], groups[pair[1:]])
				if err != nil || diff.Totals.BothPassed != len(suite.ids) || diff.Rates.Pairs != len(suite.ids) {
					t.Fatalf("%s %s: %+v err=%v", revision, pair, diff.Totals, err)
				}
			}
		}
	}
}

// The fixtures allow one tool per non-final decision. Distinguish the
// deliberate HTTP retests from the one necessary CSV retrieval.
func checkMetrics(t *testing.T, v matrix.Variant, s batch.SampleResult, m map[string]*int64) {
	t.Helper()
	var hints, retests, restores int64
	if v.Local && s.CaseID == "batch-paused-run" {
		retests = 3
		if v.Hints() {
			hints, retests = 1, 2
		}
	}
	if v.Window() && s.CaseID == "revision" {
		restores = 1
	}
	trimmed := v.Window() && (s.CaseID == "revision" || s.CaseID == "eval-snapshot-long-log")
	before, after := *m["BeforeBytes"], *m["AfterBytes"]
	if *m["Hints"] != hints || *m["RepeatedTests"] != retests || *m["ExactRereads"] != 0 || *m["Restores"] != restores ||
		(after < before) != trimmed || (after > before) != (hints > 0) || s.Report.Summary.ToolsStarted+1 != s.Report.Summary.ModelCalls {
		t.Fatalf("%s %s: unexpected request or tool counts", v.ID(), s.CaseID)
	}
}
