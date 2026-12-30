package coding

import (
	"context"
	"encoding/json"
	"testing"
)

func TestToolDiagnosticsPublicPass(t *testing.T) {
	fakeDocker(t, `
case "$*" in *TestFocused*) name=TestFocused ;; *) name=TestPublic ;; esac
echo '{"Action":"start","Package":"local/src"}'
printf '{"Action":"run","Package":"local/src","Test":"%s"}\n' "$name"
printf '{"Action":"pass","Package":"local/src","Test":"%s"}\n' "$name"
echo '{"Action":"pass","Package":"local/src"}'`)
	w := sampleFiles()
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	run := w.tools("TestPublic", cancel)[4]
	test := func(args string) {
		t.Helper()
		if _, err := run.Execute(ctx, json.RawMessage(args)); err != nil {
			t.Fatal(err)
		}
	}
	edit := func(args string) {
		t.Helper()
		if _, err := executeFileTool(ctx, w, "edit_file", args); err != nil {
			t.Fatal(err)
		}
	}
	w.progress.step = 1
	test("{}")
	edit(`{"path":"src/a.go","old_text":"aaa","new_text":"fix"}`)
	test(`{"test":"TestFocused"}`)
	if d := w.progress.snapshot(); d.FirstPublicPassStep != 0 || d.StepsAfterPublicPass != nil {
		t.Fatalf("premature package pass: %+v", d)
	}
	w.progress.step = 2
	test("{}")
	if d := w.progress.snapshot(); d.FirstPublicPassStep != 2 || d.StepsAfterPublicPass == nil || *d.StepsAfterPublicPass != 0 || d.RepeatedTests != 0 {
		t.Fatalf("first package pass: %+v", d)
	}
	test(`{"test":"TestFocused"}`)
	test("{}")
	edit(`{"path":"src/b.go","old_text":"猫","new_text":"dog"}`)
	w.progress.step = 3
	test("{}")
	if _, err := w.publicTests(ctx, "TestPublic", ""); err != nil {
		t.Fatal(err)
	}
	w.progress.step = 4
	d := w.progress.snapshot()
	if d.WorkspaceVersion != 2 || d.RepeatedTests != 2 || d.FirstPublicPassStep != 2 || d.StepsAfterPublicPass == nil || *d.StepsAfterPublicPass != 2 {
		t.Fatalf("after another edit and final verification: %+v", d)
	}
}

func TestToolDiagnosticsOverlappingReads(t *testing.T) {
	w := sampleFiles()
	ctx := context.Background()
	call := func(tool, args string) {
		t.Helper()
		if _, err := executeFileTool(ctx, w, tool, args); err != nil {
			t.Fatal(err)
		}
	}
	call("read_file", `{"path":"src/a.go","end_line":2}`)
	call("read_file", `{"path":"src/a.go","start_line":2,"end_line":99}`)
	call("read_file", `{"path":"src/a.go"}`)
	call("edit_file", `{"path":"src/b.go","old_text":"猫","new_text":"dog"}`)
	call("read_file", `{"path":"src/a.go","end_line":1}`)
	call("edit_file", `{"path":"src/a.go","old_text":"aaa","new_text":"aaa"}`)
	call("read_file", `{"path":"src/a.go","end_line":1}`)
	call("edit_file", `{"path":"src/a.go","old_text":"aaa","new_text":"x"}`)
	call("read_file", `{"path":"src/a.go","end_line":1}`)
	if _, err := executeFileTool(ctx, w, "read_file", `{"path":"src/a.go","start_line":9}`); err == nil {
		t.Fatal("expected invalid range")
	}
	d := w.progress.snapshot()
	// The original three lines occupy 5, 6 and 5 bytes.
	if d.WorkspaceVersion != 2 || d.ReadBytes != 11+11+16+5+5+3 || d.RepeatedReadBytes != 6+16+5+5 {
		t.Fatalf("read counts: %+v", d)
	}
}
