//go:build !reins_pre_window

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
	"github.com/neobinary997/reins/window"
)

// This application archives only reads from its first, trusted turn.
// Later turns can reuse the same call ID without gaining access to it.
func (s *snapshotStore) archiveFirstTurn(turn reins.Turn) window.Reducer {
	return func(_ context.Context, r window.Result) (string, error) {
		if r.Index >= len(turn.Messages) {
			return "", nil
		}
		source := turn.Messages[r.Index].Result
		if !successfulResult(source) || source.CallID != r.Call.ID || source.Content != r.Content {
			return "", errSnapshotUnavailable
		}
		ref, err := s.save(turn, r.Index)
		if err != nil {
			return "", err
		}
		return "[... omitted ...] " + (&readSnapshots{partial: true}).marker(ref), nil
	}
}

func TestRevisionWindow(t *testing.T) {
	for _, variant := range []string{"full", "discarded", "window"} {
		t.Run(variant, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			p, err := prepare(t.TempDir(), false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := seedContextFile(p, "revision"); err != nil {
				t.Fatal(err)
			}
			fixed, err := fixture.ReadFile("testdata/fixed.go")
			if err != nil {
				t.Fatal(err)
			}
			updated := string(fixed) + `// Example: client-409,"Lo, Ari"` + "\n"
			tools := make(map[string]reins.Tool)
			for _, tool := range p.tools(nil) {
				tools[tool.Definition.Name] = tool
			}

			var calls, total int
			model := reins.Model{Name: "scripted-revision", Generate: func(ctx context.Context, req reins.Request) (reins.Reply, error) {
				b, err := json.Marshal(req)
				if err != nil {
					return reins.Reply{}, err
				}
				calls++
				total += len(b)
				if len(req.Messages) > 5 {
					if len(req.Tools) != 2 || req.Tools[0].Name != "read_file" || req.Tools[1].Name != "read_snapshot" {
						return reins.Reply{}, errors.New("unexpected follow-up tools")
					}
					return scriptedRevision(ctx, req)
				}
				call := reins.ToolCall{ID: "read", Name: "read_file", Arguments: json.RawMessage(`{"path":"parser.go"}`)}
				switch len(req.Messages) {
				case 1:
				case 3:
					call.ID, call.Name = "write", "write_file"
					call.Arguments, _ = json.Marshal(map[string]string{"content": updated})
				case 5:
					return reins.Reply{FinishReason: reins.FinishStop, Text: "Updated parser.go."}, nil
				default:
					return reins.Reply{}, errors.New("unexpected setup")
				}
				return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{call}}, nil
			}}
			editor, err := reins.New(model, tools["read_file"], tools["write_file"])
			if err != nil {
				t.Fatal(err)
			}
			session := editor.NewSession()
			seed, err := session.RunWith(ctx, "Read parser.go, fix the CSV parser and update the example.", reins.RunOptions{MaxSteps: 3})
			if err != nil || seed.Trace.StopReason != trace.Completed || calls != 3 {
				t.Fatalf("seed: %v", err)
			}
			disk, err := os.ReadFile(filepath.Join(p.dir, "parser.go"))
			if err != nil || string(disk) != updated || strings.Contains(string(disk), oldExample) {
				t.Fatal("unexpected file after write")
			}
			turns := session.History()
			first := turns[0]
			if !strings.Contains(first.Messages[2].Result.Content, oldExample) || !successfulResult(first.Messages[4].Result) {
				t.Fatal("missing original read or write confirmation")
			}

			store := newSnapshotStore(256)
			reader, err := reins.New(model, tools["read_file"], store.tool())
			if err != nil {
				t.Fatal(err)
			}
			follow, err := reader.RestoreSession(turns)
			if err != nil {
				t.Fatal(err)
			}
			opts := reins.RunOptions{MaxSteps: 3}
			want, lookups := revisionAnswer, 0
			setupBytes := total
			switch variant {
			case "discarded":
				opts.PrepareMessages = func(_ context.Context, req reins.Request) ([]reins.Message, error) {
					if omitReplacedReads(req.Messages) != 1 {
						return nil, errors.New("expected one discarded read")
					}
					return req.Messages, nil
				}
				_, current, _ := strings.Cut(revisionAnswer, "\n")
				want = "UNKNOWN\n" + current
			case "window":
				lookups = 1
				policy := window.Policy{Limit: 4096, Reserve: 512, Strict: true, Tools: map[string]window.Reducer{"read_file": store.archiveFirstTurn(first)}}
				opts.PrepareMessages = policy.Prepare
			}
			done, err := follow.RunWith(ctx, revisionTask, opts)
			if err != nil || done.Trace.StopReason != trace.Completed || done.Output != want || done.Trace.Summary().ToolsStarted != lookups ||
				calls != 4+lookups || !reflect.DeepEqual(follow.History()[0], first) {
				t.Fatalf("follow-up: %v output=%q calls=%d", err, done.Output, calls)
			}
			if lookups == 1 {
				if got := done.Messages[2].Result; !successfulResult(got) || got.Content != oldExample {
					t.Fatal("did not retrieve the original line")
				}
				ref, err := store.save(first, 2)
				if err != nil {
					t.Fatal(err)
				}
				data, err := json.Marshal(done.Trace)
				if err != nil || strings.Contains(string(data), ref) {
					t.Fatal("reference leaked into trace")
				}
				store.revoke(ref)
				expired, err := follow.RunWith(ctx, revisionTask, opts)
				if !errors.Is(err, errSnapshotUnavailable) || expired.Trace.StopReason != trace.PreparationError || calls != 5 {
					t.Fatal("revoked archive was silently recreated")
				}
			}
			t.Logf("SDK request bytes across %d calls: %d (follow-up %d, retrievals %d)", calls, total, total-setupBytes, lookups)
		})
	}
}
