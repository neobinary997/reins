package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/neobinary997/reins"
)

func snapshotTurn(id, body string) reins.Turn {
	messages := []reins.Message{{Role: reins.RoleUser, Text: "read"}}
	return reins.Turn{RunID: id, Messages: append(messages, snapshotBatch("read_file", `{"path":"parser.go"}`, body)...)}
}

func TestScopedSnapshotIsolation(t *testing.T) {
	const original = "private\r\né\nprivate"
	first := snapshotTurn("first", original)
	second := snapshotTurn("second", original)
	second.Messages = append(second.Messages, snapshotBatch("read_file", `{"path":"parser.go"}`, "new")...)
	store, other := newSnapshotStore(len(original)), newSnapshotStore(len(original))
	save := func(s *snapshotStore, turn reins.Turn, index int) string {
		t.Helper()
		ref, err := s.save(turn, index)
		if err != nil || ref == "" {
			t.Fatalf("save: %v", err)
		}
		return ref
	}
	ref := save(store, first, 2)
	if save(store, first, 2) != ref {
		t.Fatal("reference changed")
	}
	otherRef := save(other, first, 2)
	secondRef := save(store, second, 2)
	latest := save(store, second, 4)
	if ref == otherRef || ref == secondRef || secondRef == latest {
		t.Fatal("reused reference across sources")
	}
	first.Messages[2].Result.Content = "changed"
	if _, err := store.save(first, 2); err == nil {
		t.Fatal("accepted changed body")
	}
	first.Messages[2].Result.Content = original
	first.Messages[1].Calls[0].ID = "changed"
	first.Messages[2].Result.CallID = "changed"
	if _, err := store.save(first, 2); err == nil {
		t.Fatal("accepted changed call")
	}
	read := func(s *snapshotStore, ref string) (string, error) {
		return s.tool().Execute(context.Background(), json.RawMessage(fmt.Sprintf(`{"ref":%q}`, ref)))
	}
	for _, tc := range []struct{ ref, want string }{{ref, original}, {latest, "new"}, {secondRef, original}} {
		if got, err := read(store, tc.ref); err != nil || got != tc.want {
			t.Fatalf("retrieval: %q %v", got, err)
		}
	}
	store.revoke(ref)
	for _, invalid := range []string{otherRef, ref, "r", "missing"} {
		if got, err := read(store, invalid); got != "" || !errors.Is(err, errSnapshotUnavailable) {
			t.Fatalf("invalid reference: %q %v", got, err)
		}
	}
	if got, err := read(other, secondRef); got != "" || !errors.Is(err, errSnapshotUnavailable) {
		t.Fatal("cross-session access")
	}
	if _, err := store.save(snapshotTurn("first", original), 2); err == nil {
		t.Fatal("revived revoked snapshot")
	}
}

func TestScopedSnapshotSelection(t *testing.T) {
	const body = "é\r\nabc\nlast"
	store := newSnapshotStore(8)
	ref, err := store.save(snapshotTurn("read", body), 2)
	if err != nil {
		t.Fatal(err)
	}
	tool := store.tool()
	if tool.Definition.Name != "read_snapshot" {
		t.Fatal(tool.Definition.Name)
	}
	read := func(fields string) (string, error) {
		return tool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(`{"ref":%q%s}`, ref, fields)))
	}
	for fields, want := range map[string]string{
		`,"keyword":"é"`: "é\r\n", `,"start_line":1,"end_line":2`: "é\r\nabc\n", `,"start_line":3`: "last", `,"keyword":"absent"`: "",
	} {
		if got, err := read(fields); err != nil || got != want {
			t.Errorf("selection %s: %q %v", fields, got, err)
		}
	}
	for _, fields := range []string{"", `,"start_line":1,"end_line":3`, `,"ref":"bad"`, `,"\u0072ef":"bad"`, `,"keyword":"a","keyword":"b"`, `,"keyword":"a","start_line":1`, `,"keyword":null`, `,"start_line":0`, `,"end_line":2`, `,"runID":"read"`, `,"session":"other"`, `,"start_line":2,"end_line":1`} {
		if got, err := read(fields); err == nil || got != "" || strings.Contains(err.Error(), body) {
			t.Errorf("accepted %s: %q %v", fields, got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := tool.Execute(ctx, json.RawMessage(fmt.Sprintf(`{"ref":%q}`, ref))); got != "" || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled retrieval")
	}
}

func TestScopedSnapshotSources(t *testing.T) {
	for _, change := range []func(*reins.Turn){
		func(turn *reins.Turn) { turn.RunID = "" },
		func(turn *reins.Turn) { turn.Messages[2].Result.ErrorKind = "tool_error" },
		func(turn *reins.Turn) { turn.Messages[2].Result.Source = "loop" },
		func(turn *reins.Turn) { turn.Messages[2].Result.InterruptedBy = "context_canceled" },
		func(turn *reins.Turn) { turn.Messages[2].Result.CallID = "orphan" },
		func(turn *reins.Turn) { turn.Messages[1].Calls[0].Name = "write_file" },
		func(turn *reins.Turn) {
			turn.Messages[1].Calls[0].Arguments = json.RawMessage(`{"path":"other","path":"parser.go"}`)
		},
		func(turn *reins.Turn) {
			turn.Messages[1].Calls[0].Arguments = json.RawMessage(`{"path":"parser_test.go"}`)
		},
		func(turn *reins.Turn) {
			turn.Messages[1].Calls = append(turn.Messages[1].Calls, turn.Messages[1].Calls[0])
		},
	} {
		turn := snapshotTurn("read", "private")
		change(&turn)
		if ref, err := newSnapshotStore(32).save(turn, 2); err == nil || ref != "" {
			t.Errorf("accepted invalid source: %+v", turn)
		}
	}
}

func TestScopedSnapshotConcurrent(t *testing.T) {
	store := newSnapshotStore(32)
	turn := snapshotTurn("read", "old")
	tool := store.tool()
	var wg sync.WaitGroup
	refs := make(chan string, 16)
	for range cap(refs) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ref, err := store.save(turn, 2)
			if err != nil {
				t.Error(err)
				return
			}
			refs <- ref
			got, err := tool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(`{"ref":%q}`, ref)))
			if err != nil || got != "old" {
				t.Errorf("read: %q %v", got, err)
			}
		}()
	}
	wg.Wait()
	close(refs)
	var first string
	for ref := range refs {
		if first != "" && first != ref {
			t.Fatal("inconsistent reference")
		}
		first = ref
	}
}

func TestScopedSnapshotBatch(t *testing.T) {
	turn := snapshotTurn("first", "original")
	turn.Messages[1].Calls = append(turn.Messages[1].Calls, reins.ToolCall{ID: "write", Name: "write_file", Arguments: json.RawMessage("{}")})
	s := newSnapshotStore(32)
	if _, err := s.save(turn, 2); !errors.Is(err, errSnapshotUnavailable) {
		t.Fatal("accepted incomplete pair")
	}
	turn.Messages = append(turn.Messages, reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "write", Source: "tool", Content: "saved"}})
	turn.Messages[2], turn.Messages[3] = turn.Messages[3], turn.Messages[2]
	if _, err := s.save(turn, 2); !errors.Is(err, errSnapshotUnavailable) {
		t.Fatal("accepted write result")
	}
	if _, err := s.save(turn, 3); err != nil {
		t.Fatal("out-of-order results", err)
	}
	turn.Messages[2].Result.CallID = "r"
	if _, err := s.save(turn, 3); !errors.Is(err, errSnapshotUnavailable) {
		t.Fatal("accepted duplicate result")
	}
}

func TestScopedSnapshotSessionTool(t *testing.T) {
	private := strings.Repeat("only visible in the original session", 8)
	source := newSnapshotStore(128)
	ref, err := source.save(snapshotTurn("first", private), 2)
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"ref": ref})
	for _, tc := range []struct {
		store  *snapshotStore
		revoke bool
		want   string
	}{
		{newSnapshotStore(128), false, "Snapshot unavailable."},
		{source, false, "Snapshot too large. Request fewer lines or a more specific keyword."},
		{source, true, "Snapshot unavailable."},
	} {
		if tc.revoke {
			source.revoke(ref)
		}
		a, err := reins.New(reins.Model{Name: "reader", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			if len(req.Messages) == 1 {
				return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "r", Name: "read_snapshot", Arguments: args}}}, nil
			}
			if got := req.Messages[2].Result; got == nil || got.ErrorKind != "tool_error" || got.Content != tc.want {
				t.Fatal("expected a safe error hint for a failed read")
			}
			return reins.Reply{FinishReason: reins.FinishStop, Text: "unavailable"}, nil
		}}, tc.store.tool())
		if err != nil {
			t.Fatal(err)
		}
		result, err := a.NewSession().Run(context.Background(), "read")
		if err != nil || result.Output != "unavailable" || result.Trace.Summary().ToolsStarted != 1 {
			t.Fatalf("read: %v", err)
		}
	}
}
