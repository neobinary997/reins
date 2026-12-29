package loop_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/internal/testutil"
	"github.com/neobinary997/reins/trace"
)

func TestExternalEvidence(t *testing.T) {
	labels := map[string]string{"case": "csv"}
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
		labels["case"] = "changed"
		return reins.Reply{FinishReason: reins.FinishStop, Text: "private"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.RunWith(context.Background(), "input", reins.RunOptions{Metadata: labels})
	if err != nil {
		t.Fatal(err)
	}
	run := result.Trace
	report := trace.Artifact{Name: "compatibility", Ref: "reports/1", RecordID: run.Steps[0].ID}
	run.Artifacts = append(run.Artifacts, report)
	data, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	var saved trace.Run
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.ID != run.ID || saved.Metadata["case"] != "csv" || len(saved.Artifacts) != 1 || saved.Artifacts[0] != report || saved.Artifacts[0].RecordID != saved.Steps[0].ID {
		t.Fatalf("lost evidence: %+v", saved)
	}
	testutil.AssertPrivate(t, saved)
}
