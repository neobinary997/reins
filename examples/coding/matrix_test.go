//go:build reins_v03 || (!reins_pre_repeat && !reins_pre_window)

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/benchmarks/coding/matrix"
	"github.com/neobinary997/reins/trace"
)

func TestV04Matrix(t *testing.T) {
	matrix.Run(t, matrixGroups, func(t *testing.T, v matrix.Variant) {
		p, err := prepare(t.TempDir(), false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := seedContextFile(p, "revision"); err != nil {
			t.Fatal(err)
		}
		d := &matrix.Metrics{}
		store := newSnapshotStore(256)
		// Keep M0's model-visible definition, even for groups that never
		// retrieve. Only the session-scoped store handles the request.
		snapshot := store.tool()
		snapshot.Definition = (&readSnapshots{partial: true}).tool().Definition
		retrieve := snapshot.Execute
		snapshot.Execute = func(ctx context.Context, raw json.RawMessage) (string, error) {
			body, err := retrieve(ctx, raw)
			if err == nil && body == oldExample {
				d.Restores++
			}
			return body, err
		}
		script := reins.Model{Name: "scripted-revision", Generate: func(ctx context.Context, req reins.Request) (reins.Reply, error) {
			if len(req.Tools) != 2 || req.Tools[0].Name != "read_file" || req.Tools[1].Name != "read_snapshot" {
				return reins.Reply{}, errors.New("missing follow-up tools")
			}
			return scriptedRevision(ctx, req)
		}}
		model := v.Model(t, script, d)
		suite := batch.Suite{Revision: "csv-revision-v1/steps=3/timeout=3m", Cases: []batch.Case{revisionCase()}}
		if v.Local {
			suite.Revision += fmt.Sprintf("/run-tokens=%d", v.Limit())
		}
		opts := batch.Options{ID: v.ID() + "-revision", Variant: v.ID(), Repeats: 1, Parallelism: 1, Timeout: 3 * time.Minute}
		start := time.Now()
		r, err := batch.Run(context.Background(), suite, opts, func(ctx context.Context, s batch.Sample) (batch.Environment, error) {
			return batch.Environment{Run: func(ctx context.Context) (trace.Run, error) {
				ctx, cancel := context.WithCancel(ctx)
				defer cancel()
				m, setup := revisionPolicies(v, model, store, cancel)
				return lookupConfigured(ctx, p, m, s.Task, func(o *reins.RunOptions) {
					setup(o)
					prepare := o.PrepareMessages
					o.PrepareMessages = func(ctx context.Context, req reins.Request) ([]reins.Message, error) {
						if len(req.Messages) < 7 || !successfulResult(req.Messages[2].Result) || !strings.Contains(req.Messages[2].Result.Content, oldExample) ||
							!successfulResult(req.Messages[4].Result) || req.Messages[4].Result.Content != "Updated parser.go" {
							return nil, errors.New("changed follow-up history")
						}
						raw, err := json.Marshal(req)
						if err != nil {
							return nil, err
						}
						d.BeforeBytes += int64(len(raw))
						if prepare != nil {
							return prepare(ctx, req)
						}
						return req.Messages, nil
					}
				}, snapshot)
			}}, nil
		})
		wall := time.Since(start)
		if err != nil || len(r.Samples) != 1 {
			t.Fatalf("samples=%d err=%v", len(r.Samples), err)
		}
		s := r.Samples[0]
		v.Save(t, "revision", r, wall, map[string]*matrix.Metrics{s.RunID: d})
		want := 0
		if v.Window() {
			want = 1
		}
		if s.Report == nil || s.Report.Summary.ToolsStarted != want || d.Hints != 0 || d.Restores != want || d.Requests != 1+want || (want == 0 && d.BeforeBytes != d.AfterBytes) || (want == 1 && d.BeforeBytes <= d.AfterBytes) {
			t.Errorf("unexpected follow-up: %+v", d)
		}
		disk, err := os.ReadFile(filepath.Join(p.dir, "parser.go"))
		before, after, _ := strings.Cut(revisionAnswer, "\n")
		if err != nil || strings.Contains(string(disk), before) || !strings.Contains(string(disk), "// Example: "+after+"\n") {
			t.Errorf("invalid current file: %v", err)
		}
	})
}
