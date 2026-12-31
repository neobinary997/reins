package main

import (
	"context"
	"encoding/json"
	"errors"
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

// Unlike the exploratory context suite, every variant exposes the same
// two read tools. Only the follow-up run contributes to its measurements.
func TestRevisionBaseline(t *testing.T) {
	suite := batch.Suite{Revision: "csv-revision-v1/steps=3/timeout=3m", Cases: []batch.Case{revisionCase()}}
	before, after, _ := strings.Cut(revisionAnswer, "\n")
	var base batch.Result
	for _, tc := range []struct {
		variant, answer string
		restores        int
	}{
		{"full", revisionAnswer, 0},
		{"partial", revisionAnswer, 1},
		{"discarded", "UNKNOWN\n" + after, 0},
		{"latest-only", after, 0},
		{"reversed", after + "\n" + before, 0},
	} {
		opts := batch.Options{ID: "revision-" + tc.variant, Variant: tc.variant, Timeout: 3 * time.Minute, Repeats: 1, Parallelism: 1}
		snapshots := readSnapshots{partial: true}
		var beforeBytes, afterBytes, changes int
		prepareMessages := func(_ context.Context, req reins.Request) ([]reins.Message, error) {
			if len(req.Messages) < 7 || !successfulResult(req.Messages[2].Result) || !strings.Contains(req.Messages[2].Result.Content, oldExample) ||
				!successfulResult(req.Messages[4].Result) || req.Messages[4].Result.Content != "Updated parser.go" {
				return nil, errors.New("original read or write confirmation missing from history")
			}
			raw, err := json.Marshal(req)
			if err != nil {
				return nil, err
			}
			beforeBytes += len(raw)
			switch tc.variant {
			case "partial":
				if snapshots.compress(req.Messages) != 1 {
					return nil, errors.New("expected one archived read")
				}
			case "discarded":
				if omitReplacedReads(req.Messages) != 1 {
					return nil, errors.New("expected one discarded read")
				}
			}
			if tc.variant == "partial" || tc.variant == "discarded" {
				changes++
			}
			return req.Messages, nil
		}
		model := reins.Model{Name: "scripted-revision", Generate: func(ctx context.Context, req reins.Request) (reins.Reply, error) {
			if len(req.Tools) != 2 || req.Tools[0].Name != "read_file" || req.Tools[1].Name != "read_snapshot" {
				return reins.Reply{}, errors.New("unexpected follow-up tools")
			}
			raw, err := json.Marshal(req)
			if err != nil {
				return reins.Reply{}, err
			}
			afterBytes += len(raw)
			reply, err := scriptedRevision(ctx, req)
			if err != nil || reply.FinishReason != reins.FinishStop {
				return reply, err
			}
			old, current, ok := strings.Cut(reply.Text, "\n")
			if !ok {
				return reins.Reply{}, errors.New("missing version pair")
			}
			switch tc.variant {
			case "latest-only":
				reply.Text = current
			case "reversed":
				reply.Text = current + "\n" + old
			}
			return reply, nil
		}}
		p, err := prepare(t.TempDir(), false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := seedContextFile(p, "revision"); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		result, err := batch.Run(context.Background(), suite, opts, func(ctx context.Context, s batch.Sample) (batch.Environment, error) {
			return batch.Environment{Run: func(ctx context.Context) (trace.Run, error) {
				return lookupRun(ctx, p, model, s.Task, prepareMessages, snapshots.tool())
			}}, nil
		})
		wall := time.Since(start)
		if err != nil || len(result.Samples) != 1 {
			t.Fatalf("%s: samples=%d err=%v", tc.variant, len(result.Samples), err)
		}
		s := result.Samples[0]
		if s.Status != batch.Completed || s.StopReason != trace.Completed || s.Input == nil || s.Report == nil || len(s.Report.Errors) != 0 ||
			len(s.Report.Results) != 2 || s.Report.Results[1].Status != eval.Pass {
			t.Fatalf("%s: errors=%v report=%+v", tc.variant, s.Errors, s.Report)
		}
		got, ok := eval.CompleteText(s.Input.Trace.Output)
		usage := s.Report.Summary
		if !ok || got != tc.answer || usage.ModelCalls != 1+tc.restores || usage.ToolsStarted != tc.restores ||
			snapshots.restored != tc.restores || snapshots.bytes != tc.restores*len(oldExample) {
			t.Fatalf("%s: output=%q calls=%d tools=%d restored=%d bytes=%d", tc.variant, got, usage.ModelCalls, usage.ToolsStarted, snapshots.restored, snapshots.bytes)
		}
		disk, err := os.ReadFile(filepath.Join(p.dir, "parser.go"))
		if err != nil || !strings.Contains(string(disk), "// Example: "+after+"\n") || strings.Contains(string(disk), before) {
			t.Fatalf("%s: expected only the new version on disk: %v", tc.variant, err)
		}
		if afterBytes <= 0 || changes == 0 && beforeBytes != afterBytes || changes > 0 && (changes != usage.ModelCalls || beforeBytes <= afterBytes) {
			t.Fatalf("%s: request bytes %d -> %d, changes=%d", tc.variant, beforeBytes, afterBytes, changes)
		}
		t.Logf("batch=%s round=%d case=%s run=%s outcome=%s calls=%d before=%d after=%d changed=%d restored=%d wall=%v",
			result.ID, s.Round, s.CaseID, s.RunID, s.Outcome, usage.ModelCalls, beforeBytes, afterBytes, changes, snapshots.restored, wall)
		if tc.variant == "full" {
			if s.Outcome != eval.CasePassed {
				t.Fatal("full history did not pass")
			}
			base = result
			continue
		}
		diff, err := batch.Compare(base, result)
		if err != nil || diff.Rates.Pairs != 1 || (tc.answer == revisionAnswer && diff.Totals.BothPassed != 1) ||
			(tc.answer != revisionAnswer && diff.Totals.Regressed != 1) {
			t.Fatalf("%s: comparison=%+v err=%v", tc.variant, diff.Totals, err)
		}
	}
}
