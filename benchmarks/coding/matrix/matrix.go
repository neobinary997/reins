package matrix

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

// Variant varies the SDK and strategies within a single model track.
type Variant struct {
	Group string
	Local bool
}

func (v Variant) Window() bool { return v.Group == "C" || v.Group == "E" }
func (v Variant) Hints() bool  { return v.Group == "D" || v.Group == "E" }
func (v Variant) Limit() int64 {
	if v.Local {
		return 100
	}
	return 0
}
func (v Variant) ID() string {
	if v.Local {
		return "http-" + v.Group
	}
	return "preset-" + v.Group
}

// Run requires explicit selection in a temporary checkout of the right SDK.
func Run(t *testing.T, groups string, test func(*testing.T, Variant)) {
	g := os.Getenv("REINS_MATRIX_GROUP")
	if g == "" {
		t.Skip("use scripts/check-v04-baseline.sh --matrix")
	}
	if len(g) != 1 || !strings.Contains(groups, g) || os.Getenv("REINS_MATRIX_DIR") == "" {
		t.Fatal("invalid matrix group or output directory")
	}
	for _, local := range []bool{false, true} {
		v := Variant{g, local}
		t.Run(v.ID(), func(t *testing.T) { test(t, v) })
	}
}

// Metrics supplements the frozen batch reports, keyed by Run ID.
type Metrics struct {
	BeforeBytes, AfterBytes                                int64
	Requests, Hints, Restores, ExactRereads, RepeatedTests int
}

// Model counts actual SDK requests, including extra decisions after retrieval.
func (v Variant) Model(t *testing.T, m reins.Model, d *Metrics) reins.Model {
	if v.Local {
		client, calls, closeServer, err := HTTP(m)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			closeServer()
			if calls() != d.Requests {
				t.Errorf("HTTP received %d requests, expected %d", calls(), d.Requests)
			}
		})
		m = client
	}
	generate := m.Generate
	m.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) {
		if req.System != "" {
			if !strings.Contains(req.System, "without recorded progress") {
				return reins.Reply{}, fmt.Errorf("unexpected system prompt")
			}
			d.Hints++
		}
		data, err := json.Marshal(req)
		if err != nil {
			return reins.Reply{}, err
		}
		d.Requests++
		d.AfterBytes += int64(len(data))
		return generate(ctx, req)
	}
	return m
}

// Save writes the entire plan, even for failed samples, before asserting success.
func (v Variant) Save(t *testing.T, suite string, r batch.Result, wall time.Duration, metrics map[string]*Metrics) {
	t.Helper()
	a, err := r.Archive()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(os.Getenv("REINS_MATRIX_DIR"), v.ID()+"-"+suite+".json")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	err = json.NewEncoder(f).Encode(struct {
		Batch   batch.Archive
		WallNS  time.Duration
		Metrics map[string]*Metrics
	}{a, wall, metrics})
	if closeErr := f.Close(); err != nil || closeErr != nil {
		t.Fatalf("archive: %v %v", err, closeErr)
	}
	for _, s := range r.Samples {
		d := metrics[s.RunID]
		if s.Status != batch.Completed || s.Outcome != eval.CasePassed || s.StopReason != trace.Completed || s.Report == nil || len(s.Errors) != 0 || d == nil {
			t.Errorf("%s: status=%s outcome=%s stop=%s errors=%v", s.CaseID, s.Status, s.Outcome, s.StopReason, s.Errors)
			continue
		}
		summary := s.Report.Summary
		calls := int64(summary.ModelCalls)
		u := summary.Usage
		if d.Requests != summary.ModelCalls || calls < 1 || d.AfterBytes <= 0 || d.BeforeBytes <= 0 || u.InputComplete != v.Local || u.OutputComplete != v.Local ||
			(v.Local && (int64(summary.Attempts) != calls || u.InputTokens != 8*calls || u.OutputTokens != 2*calls || 10*calls > v.Limit())) {
			t.Errorf("%s: summary=%+v metrics=%+v", s.CaseID, summary, d)
		}
		t.Logf("%s %s calls=%d tools=%d %+v", s.CaseID, s.RunID, calls, summary.ToolsStarted, d)
	}
}
