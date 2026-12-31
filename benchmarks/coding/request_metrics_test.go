package coding

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
)

func TestRequestMetrics(t *testing.T) {
	r := batchFixture(t, "probe")
	r.diagnostics = make(map[string]sampleDiagnostics)
	r.system = "test"
	r.finishHints = true
	var before, after int
	r.prepareMessages = func(_ context.Context, req reins.Request) ([]reins.Message, error) {
		if len(req.Messages) > 1 {
			return nil, errors.New("stop before generating")
		}
		b, _ := json.Marshal(req)
		before = len(b)
		req.Messages[0].Text = "other"
		return req.Messages, nil
	}
	r.newModel = func(string) reins.Model {
		return reins.Model{Name: "probe", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			if req.Messages[0].Text != "other" || !strings.Contains(req.System, "decisions left") {
				return reins.Reply{}, errors.New("missing policy effects")
			}
			b, _ := json.Marshal(req)
			after = len(b)
			return toolCall("read", "read_file", `{"path":"eval/check.go"}`), nil
		}}
	}
	result, err := r.run(context.Background(), batch.Options{ID: "measured", Variant: "probe"})
	if err != nil || len(result.Samples) != 1 {
		t.Fatalf("result=%v err=%v", result, err)
	}
	s := result.Samples[0]
	got := r.diagnostics[s.RunID].Requests
	if s.StopReason != "preparation_error" || before <= 0 || after <= before || got == nil ||
		*got != (requestMetrics{Calls: 1, Before: int64(before), After: int64(after), Changed: 1}) {
		t.Fatalf("stop=%s before=%d after=%d metrics=%+v", s.StopReason, before, after, got)
	}
}

func TestRequestMetricsArchive(t *testing.T) {
	repo := cliFixture(t)
	path := filepath.Join(repo, "batch.json")
	if err := RunCLI(context.Background(), repo, []string{"run", "-config", "configs/reference.json", "-out", path}, io.Discard); err != nil {
		t.Fatal(err)
	}
	var a experimentArchive
	r, err := a.load(path)
	if err != nil || a.WallNS == nil || *a.WallNS <= 0 {
		t.Fatalf("wall=%v err=%v", a.WallNS, err)
	}
	s := r.Samples[0]
	d := a.Diagnostics[s.RunID]
	m := d.Requests
	if m == nil || m.Before <= 0 || m.Before != m.After || m.Changed != 0 || m.Calls != 4 || *a.WallNS < int64(s.Report.Summary.Duration) {
		t.Fatalf("metrics=%+v wall=%d", m, *a.WallNS)
	}
	for _, mutate := range []func(){
		func() { *a.WallNS = -1 },
		func() { m.Calls++ },
		func() { m.Before-- },
		func() { m.Changed = m.Calls + 1 },
	} {
		saved, wall := *m, *a.WallNS
		mutate()
		body, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadExperiment(path); err == nil {
			t.Fatalf("accepted inconsistent measurements: %+v wall=%d", m, *a.WallNS)
		}
		*m, *a.WallNS = saved, wall
	}
}
