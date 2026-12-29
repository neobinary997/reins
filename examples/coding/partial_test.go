package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestPartialSnapshotRecovery(t *testing.T) {
	snapshots := readSnapshots{partial: true}
	const read = `{"path":"parser.go"}`
	padding := strings.Repeat("x", 1025) + "\n"
	messages := snapshotBatch("read_file", read, padding+"  é.a\r\néXa\nÉ.a\nlast é.a")
	messages = append(messages, snapshotBatch("read_file", read, padding+"new\n")...)
	messages = append(messages, snapshotBatch("write_file", `{"content":"updated"}`, "Updated parser.go")...)
	if n := snapshots.compress(messages); n != 2 {
		t.Fatalf("compressed %d reads, want 2", n)
	}
	for i := 0; i < 2; i++ {
		marker := messages[2*i+1].Result.Content
		ref := fmt.Sprintf("parser.go@v%d", i+1)
		if !strings.Contains(marker, ref) || !strings.Contains(marker, "read_snapshot") {
			t.Errorf("marker = %q, want %s and read_snapshot", marker, ref)
		}
	}

	tool := snapshots.tool()
	var restored, bytes int
	for _, tc := range []struct{ args, want string }{
		{`{"ref":"parser.go@v1","keyword":"é.a"}`, "  é.a\r\nlast é.a"},
		{`{"ref":"parser.go@v1","start_line":2}`, "  é.a\r\n"},
		{`{"ref":"parser.go@v1","start_line":3,"end_line":4}`, "éXa\nÉ.a\n"},
		{`{"ref":"parser.go@v1","start_line":5,"end_line":99}`, "last é.a"},
		{`{"ref":"parser.go@v2","start_line":1}`, padding},
		{`{"ref":"parser.go@v2","keyword":"é.a"}`, "No matching lines."},
	} {
		got, err := tool.Execute(context.Background(), json.RawMessage(tc.args))
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v, want %q", tc.args, got, err, tc.want)
		}
		if tc.want != "No matching lines." {
			restored++
			bytes += len(tc.want)
		}
		if snapshots.restored != restored || snapshots.bytes != bytes {
			t.Errorf("%s: restored %d, bytes %d, want %d, %d", tc.args, snapshots.restored, snapshots.bytes, restored, bytes)
		}
	}
	if snapshots.keywords != 1 || snapshots.ranges != 4 || snapshots.misses != 1 {
		t.Errorf("keyword hits=%d, range hits=%d, misses=%d", snapshots.keywords, snapshots.ranges, snapshots.misses)
	}
}

func TestPartialSnapshotValidation(t *testing.T) {
	body := strings.Repeat("x", 1025) + "\nsecond\n"
	partial := readSnapshots{partial: true, byRef: map[string]string{"parser.go@v1": body}}
	full := readSnapshots{byRef: partial.byRef}
	for _, tc := range []struct {
		store *readSnapshots
		args  []string
	}{
		{&partial, []string{
			`{"ref":"parser.go@v1"}`,
			`{"ref":"parser.go@v2","start_line":1}`,
			`{"ref":"parser.go@v1","start_line":1,"extra":true}`,
			`{"ref":"parser.go@v1","keyword":"x","start_line":1}`,
			`{"ref":"parser.go@v1","keyword":"x","end_line":1}`,
			`{"ref":"parser.go@v1","keyword":""}`,
			`{"ref":"parser.go@v1","keyword":" \t"}`,
			`{"ref":"parser.go@v1","keyword":"x\n"}`,
			`{"ref":"parser.go@v1","keyword":1}`,
			`{"ref":"parser.go@v1","end_line":1}`,
			`{"ref":"parser.go@v1","start_line":0}`,
			`{"ref":"parser.go@v1","start_line":-1}`,
			`{"ref":"parser.go@v1","start_line":3}`,
			`{"ref":"parser.go@v1","start_line":1.5}`,
			`{"ref":"parser.go@v1","start_line":"1"}`,
			`{"ref":"parser.go@v1","start_line":2,"end_line":1}`,
			`{"ref":"parser.go@v1","start_line":1,"end_line":null}`,
		}},
		{&full, []string{
			`{"ref":"parser.go@v1","keyword":"x"}`,
			`{"ref":"parser.go@v1","start_line":1,"end_line":1}`,
		}},
	} {
		tool := tc.store.tool()
		for _, args := range tc.args {
			got, err := tool.Execute(context.Background(), json.RawMessage(args))
			if err == nil || got == body {
				t.Errorf("partial=%t, %s: got %q, %v, want rejection", tc.store.partial, args, got, err)
			}
		}
		if tc.store.restored != 0 || tc.store.bytes != 0 || tc.store.keywords != 0 || tc.store.ranges != 0 || tc.store.misses != 0 {
			t.Errorf("rejected calls counted as %d restorations, %d bytes", tc.store.restored, tc.store.bytes)
		}
	}
}
