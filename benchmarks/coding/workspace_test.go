package coding

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func fixtureArchive(t *testing.T, extra tar.Header) []byte {
	t.Helper()
	return fixtureSource(t, extra, "eval/check.go")
}

func fixtureSource(t *testing.T, extra tar.Header, source string) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, name := range []string{"go.mod", "eval/check.go", "eval/check_test.go", "trace/run.go"} {
		body := name
		if name == "go.mod" {
			body = "module github.com/neobinary997/reins\n"
		}
		if name == "eval/check.go" {
			body = source
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if extra.Name != "" {
		if err := tw.WriteHeader(&extra); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestWorkspaceIsolation(t *testing.T) {
	ctx := context.Background()
	data := fixtureArchive(t, tar.Header{})
	open := func() *workspace {
		w, err := readWorkspace(ctx, "eval", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	first, second := open(), open()
	freeze := func(w *workspace) string {
		dir, err := w.materialize(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		return filepath.Join(dir, "eval", "check.go")
	}
	const file = "eval/check.go"
	first.files[file] = "edit"
	before := freeze(first)
	first.files[file] = "later edit"
	after := freeze(first)
	if string(read(t, before)) != "edit" || string(read(t, after)) != "later edit" || string(read(t, freeze(second))) != file {
		t.Fatal("two samples or materialized copies shared edits")
	}
	if err := os.WriteFile(before, []byte("test data"), 0600); err != nil {
		t.Fatal(err)
	}
	if first.files[file] != "later edit" || string(read(t, after)) != "later edit" {
		t.Fatal("test changes reached the workspace")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if dir, err := first.materialize(canceled); dir != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled export returned %q, %v", dir, err)
	}
}

func TestWorkspaceRejectsUnsafeEntries(t *testing.T) {
	for _, entry := range []tar.Header{
		{Name: "../other.go"}, {Name: "/other.go"}, {Name: "eval/.git/config"},
		{Name: "eval/check.go"}, {Name: "eval/link.go", Typeflag: tar.TypeSymlink, Linkname: "../outside"},
		{Name: "eval/link.go", Typeflag: tar.TypeLink, Linkname: "eval/check_test.go"},
	} {
		w, err := readWorkspace(context.Background(), "eval", bytes.NewReader(fixtureArchive(t, entry)))
		if err == nil || w != nil {
			t.Errorf("accepted entry %+v", entry)
		}
	}
}
