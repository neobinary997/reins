package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/integrations/otel"
	"github.com/neobinary997/reins/trace"
)

func TestIndex(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "experiments"), 0700); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(dir, "experiments", "demo.json")
	id := "f9787e850f29d406007e6479e014bca2"
	data := []byte(`{"ID":"demo","Variant":"base","SuiteRevision":"csv-v1","Cases":[{"ID":"csv","Required":["TestCSV","TestCompatibility"]}],"Runs":[{"CaseID":"csv","RunID":"` + id + `"}]}`)
	if err := os.WriteFile(index, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := read(index); err != otel.ErrInput {
		t.Fatal("missing record")
	}
	r := trace.Run{Version: 1, Record: trace.Record{ID: id, Status: trace.Succeeded}, StopReason: trace.Completed}
	report := eval.Report{CaseID: "csv", RunID: id, Summary: r.Summary()}
	write := func() {
		data, err := json.Marshal(map[string]any{"Input": eval.Input{Case: eval.Case{ID: "csv", Input: "SECRET_task"}, Trace: r}, "Report": report, "Source": "SECRET_source"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, id+".json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	b, err := read(index)
	if err != nil || b.Samples[0].Input.Case.Input != "" {
		t.Fatal("unsafe read", err)
	}
	if err := export(t.Context(), "offline", []string{index, index}); err != otel.ErrInput {
		t.Fatal("duplicate index")
	}
	report.RunID = "foreign"
	write()
	if _, err := read(index); err != otel.ErrInput {
		t.Fatal("foreign report")
	}
}
