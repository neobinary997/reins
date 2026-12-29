package main

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
)

func snapshotBatch(name, args, body string) []reins.Message {
	// Each assistant batch reuses the same call ID.
	call := reins.ToolCall{ID: "r", Name: name, Arguments: json.RawMessage(args)}
	result := &reins.ToolResult{CallID: call.ID, Source: "tool", Content: body}
	return []reins.Message{
		{Role: reins.RoleAssistant, Calls: []reins.ToolCall{call}},
		{Role: reins.RoleTool, Result: result},
	}
}

func TestReadSnapshotsVersions(t *testing.T) {
	const (
		first  = `{"ref":"parser.go@v1"}`
		second = `{"ref":"parser.go@v2"}`
	)
	old := strings.Repeat("é", 512) + "\n"
	newer := strings.Repeat("x", 1025)
	var snapshots readSnapshots
	tool := snapshots.tool()
	if tool.Definition.Name != "read_snapshot" {
		t.Fatalf("tool name = %q", tool.Definition.Name)
	}
	request := func(bodies ...string) []reins.Message {
		var messages []reins.Message
		for _, body := range bodies {
			messages = append(messages, snapshotBatch("read_file", `{"path":"parser.go"}`, body)...)
		}
		return append(messages, snapshotBatch("write_file", `{"content":"updated"}`, "Updated parser.go")...)
	}
	initial := request(old)
	if n := snapshots.compress(initial); n != 1 {
		t.Fatalf("initial count = %d, want 1", n)
	}
	recovered, err := tool.Execute(context.Background(), json.RawMessage(first))
	if err != nil || recovered != old {
		t.Fatalf("first retrieval: length %d, error %v", len(recovered), err)
	}
	messages := request(old, newer, old)
	messages = append(messages, snapshotBatch("read_snapshot", first, recovered)...)
	messages = append(messages, snapshotBatch("write_file", `{"content":"final"}`, "Updated parser.go")...)
	if n := snapshots.compress(messages); n != 3 {
		t.Fatalf("repeat count = %d, want 3", n)
	}
	for i, ref := range []string{"parser.go@v1", "parser.go@v2", "parser.go@v1"} {
		marker := messages[2*i+1].Result.Content
		if !strings.Contains(marker, "read_snapshot") || !strings.Contains(marker, ref) {
			t.Errorf("read %d marker = %q, want read_snapshot and %s", i, marker, ref)
		}
	}
	if !strings.Contains(initial[1].Result.Content, "parser.go@v1") {
		t.Error("initial read did not reference the first version")
	}
	if messages[9].Result.Content != old {
		t.Error("retrieved snapshot was rewritten")
	}
	for args, want := range map[string]string{first: old, second: newer} {
		got, err := tool.Execute(context.Background(), json.RawMessage(args))
		if err != nil || got != want {
			t.Errorf("retrieval %s: length %d, error %v", args, len(got), err)
		}
	}
	var other readSnapshots
	if _, err := other.tool().Execute(context.Background(), json.RawMessage(second)); err == nil {
		t.Error("another sample could access the second version")
	}
	other.compress(request(newer))
	if got, err := other.tool().Execute(context.Background(), json.RawMessage(first)); err != nil || got != newer {
		t.Errorf("independent first version: length %d, error %v", len(got), err)
	}
}

func TestReadSnapshotsValidation(t *testing.T) {
	const valid = `{"ref":"parser.go@v1"}`
	var snapshots readSnapshots
	tool := snapshots.tool()
	body := strings.Repeat("x", 1025)
	messages := snapshotBatch("read_file", `{"path":"parser.go"}`, body)
	messages = append(messages, snapshotBatch("write_file", `{"content":"updated"}`, "Updated parser.go")...)
	messages[3].Result.ErrorKind = "tool_error"
	if n := snapshots.compress(messages); n != 0 || messages[1].Result.Content != body {
		t.Fatal("failed write caused a rewrite")
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(valid)); err == nil {
		t.Fatal("failed write archived a version")
	}
	messages[3].Result.ErrorKind = ""
	if n := snapshots.compress(messages); n != 1 {
		t.Fatalf("successful write count = %d, want 1", n)
	}
	for _, args := range []string{
		`{"ref":"parser.go@v2"}`, `{"ref":"parser.go@v1","extra":true}`,
		`{"ref":"parser.go@v1"} trailing`, `{}`, `null`, `{"ref":1}`,
	} {
		if _, err := tool.Execute(context.Background(), json.RawMessage(args)); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tool.Execute(ctx, json.RawMessage(valid)); err != ctx.Err() {
		t.Errorf("canceled retrieval returned %v, want %v", err, ctx.Err())
	}
}

func TestReadSnapshotsConditionalMarker(t *testing.T) {
	const args = `{"ref":"parser.go@v1"}`
	original := "package parser\n" + strings.Repeat("// old version\n", 80)
	var standard readSnapshots
	conditional := readSnapshots{conditional: true}
	if !reflect.DeepEqual(standard.tool().Definition, conditional.tool().Definition) {
		t.Fatal("conditional marker changed the tool definition")
	}
	for _, tc := range []struct {
		store  *readSnapshots
		marker string
	}{
		{&standard, `Archived previous content. Retrieve with read_snapshot({"ref":"parser.go@v1"})`},
		{&conditional, `Archived previous content. Only if the task requires information from the previous version, retrieve with read_snapshot({"ref":"parser.go@v1"})`},
	} {
		messages := snapshotBatch("read_file", `{"path":"parser.go"}`, original)
		messages = append(messages, snapshotBatch("write_file", `{"content":"package parser\n"}`, "Updated parser.go")...)
		if n := tc.store.compress(messages); n != 1 {
			t.Fatalf("replacement count = %d, want 1", n)
		}
		if got := messages[1].Result.Content; got != tc.marker {
			t.Errorf("marker = %q, want %q", got, tc.marker)
		}
		got, err := tc.store.tool().Execute(context.Background(), json.RawMessage(args))
		if err != nil || got != original {
			t.Errorf("retrieval: length %d, error %v", len(got), err)
		}
	}
}
