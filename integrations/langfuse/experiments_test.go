package langfuse_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/integrations/langfuse"
	"github.com/neobinary997/reins/trace"
)

func inventory(t *testing.T, variant string) batch.Result {
	suite := batch.Suite{Revision: "inventory-v1"}
	for _, item := range []string{"tea", "coffee"} {
		suite.Cases = append(suite.Cases, batch.Case{Task: eval.Case{ID: item, Input: item}, Checks: []eval.Check{eval.OutputEquals("7")}, Required: []string{"output_equals"}})
	}
	agent, err := reins.New(reins.Model{Name: "stock", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		value := "7"
		if variant == "candidate" && req.Messages[0].Text == "coffee" {
			value = "6"
		}
		return reins.Reply{Text: value, FinishReason: reins.FinishStop}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := batch.Run(t.Context(), suite, batch.Options{ID: fmt.Sprintf("%s-%d", variant, time.Now().UnixNano()), Variant: variant, Repeats: 2}, func(_ context.Context, s batch.Sample) (batch.Environment, error) {
		return batch.Environment{Run: func(ctx context.Context) (trace.Run, error) {
			r, err := agent.RunWith(ctx, s.Task.Input, reins.RunOptions{Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
				return trace.Content{State: trace.Complete, Text: item.Text}
			}})
			return r.Trace, err
		}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestInventory(t *testing.T) {
	a, b := inventory(t, "baseline"), inventory(t, "candidate")
	diff, err := batch.Compare(a, b)
	if err != nil || diff.Totals.Regressed != 2 || diff.Totals.BothPassed != 2 {
		t.Fatal("unexpected comparison", err)
	}
}

type experimentItem struct {
	ID, TraceID, ExperimentID, ExperimentName, ExperimentItemID, ExperimentDatasetID string
	Input, Output                                                                    string
	Scores                                                                           []struct {
		ID, Name string
		Value    any
	}
}

func TestLiveExperiments(t *testing.T) {
	_, ctx := live(t)
	c, err := langfuse.New(langfuse.Config{BaseURL: os.Getenv("LANGFUSE_BASE_URL"), ProjectID: os.Getenv("LANGFUSE_PROJECT_ID"), SecretKey: os.Getenv("LANGFUSE_SECRET_KEY"), Aliases: map[string]string{"baseline": "baseline", "candidate": "candidate", "output_equals": "output_equals"}})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	expected := map[string]langfuse.SampleResult{}
	passed := map[string]bool{}
	var list []string
	for _, variant := range []string{"baseline", "candidate"} {
		result := inventory(t, variant)
		out, err := c.ExportBatch(ctx, result)
		if err != nil || out.Sent != 4 {
			t.Fatal(out, err)
		}
		for _, s := range out.Samples {
			if !ids[s.ExperimentID] {
				list = append(list, s.ExperimentID)
				ids[s.ExperimentID] = true
			}
			expected[s.Trace.TraceID] = s
			passed[s.Trace.TraceID] = variant == "baseline" || s.CaseID == "tea"
			t.Log(s.ExperimentName, s.CaseID, s.Trace.TraceID)
		}
	}
	if len(list) != 4 || len(expected) != 8 {
		t.Fatal("identity collision")
	}
	path := "experiment-items?fields=core,dataset,io,scores&experimentId=" + strings.Join(list, ",") + "&fromStartTime=" + time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	for {
		var page struct{ Data []experimentItem }
		query(t, ctx, path, &page)
		seen := map[string]bool{}
		items := map[string]string{}
		for _, item := range page.Data {
			s, ok := expected[item.TraceID]
			if !ok || item.ID != s.Trace.RootID || item.ExperimentID != s.ExperimentID || item.ExperimentDatasetID != s.DatasetID || item.ExperimentItemID != s.ItemID || item.Input != "case-"+s.ItemID || !strings.HasPrefix(item.Output, "redacted:") {
				t.Fatalf("unexpected experiment item %+v", item)
			}
			if prev := items[s.CaseID]; prev != "" && prev != item.Input {
				t.Fatal("unpaired case")
			}
			items[s.CaseID] = item.Input
			for _, score := range item.Scores {
				if score.Name == "reins.task" {
					if score.Value != passed[item.TraceID] {
						t.Fatalf("task %v", score.Value)
					}
					seen[item.TraceID] = true
				}
			}
		}
		if len(seen) == 8 && len(page.Data) == 8 && len(items) == 2 {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("visible items %d, scored %d", len(page.Data), len(seen))
		case <-time.After(2 * time.Second):
		}
	}
}

func TestCanonicalIdentityConflict(t *testing.T) {
	result := inventory(t, "baseline")
	archive, err := result.Archive()
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"ABCDEF0123456789ABCDEF0123456789", "abcdef0123456789abcdef0123456789"} {
		archive.Samples[i].RunID = id
		archive.Samples[i].Report.RunID = id
	}
	restored, err := archive.Restore()
	if err != nil {
		t.Fatal(err)
	}
	c, err := langfuse.New(config("http://127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ExportBatch(t.Context(), restored); err == nil {
		t.Fatal("hex aliases claimed separate runs")
	}
}
