package coding

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDockerTestCommand(t *testing.T) {
	args := dockerArgs("/private/root", "eval", "TestProbe")
	for _, flag := range []string{"--rm", "--pull=never", "--network=none", "--read-only", "--user=65534:65534",
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--memory=1g", "--cpus=2", "--pids-limit=256",
		"--tmpfs=/tmp:rw,exec,size=512m", "type=bind,source=/private/root/src,target=/src,readonly",
		"GOPROXY=off", "GOCACHE=/tmp/cache", "GOTOOLCHAIN=local", "GOWORK=off"} {
		if !slices.Contains(args, flag) {
			t.Errorf("missing %s", flag)
		}
	}
	want := []string{sandboxImage, "timeout", "-k", "5", "150", "go", "test", "-json", "-count=1", "-timeout=2m", "-run", "^TestProbe$", "./eval"}
	if !slices.Equal(args[slices.Index(args, sandboxImage):], want) {
		t.Fatalf("unexpected command: %v", args)
	}
}

func TestReportBuffer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := reportBuffer{cancel: cancel}
	if n, err := b.Write(make([]byte, reportLimit)); err != nil || n != reportLimit || b.exceeded {
		t.Fatalf("at limit: %d %v", n, err)
	}
	if n, err := b.Write([]byte("x")); err != nil || n != 1 || !b.exceeded || ctx.Err() == nil || b.buf.Len() != reportLimit {
		t.Fatalf("limit not enforced: %d %v", n, err)
	}
}

func fakeDocker(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\nset -eu\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PROBE_DIR", dir)
	return dir
}

func TestDockerCancellation(t *testing.T) {
	dir := fakeDocker(t, `
if [ "$1" = rm ]; then
    printf '%s' "$*" > "$PROBE_DIR/removed"
    exit 0
fi
while [ "$1" != --cidfile ]; do shift; done
printf '%064d' 1 > "$2"
touch "$PROBE_DIR/started"
exec sleep 30`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := dockerTest(ctx, dir, "eval", "")
		done <- err
	}()
	for {
		if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case err := <-done:
			t.Fatalf("Docker exited early: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	if got := string(read(t, filepath.Join(dir, "removed"))); got != "rm -f "+strings.Repeat("0", 63)+"1" {
		t.Fatalf("wrong cleanup: %s", got)
	}
}

func TestDockerLiveCancellation(t *testing.T) {
	if os.Getenv("REINS_TEST_DOCKER") != "1" {
		t.Skip("requires the local Docker image")
	}
	root := t.TempDir()
	w := &workspace{files: map[string]string{
		"go.mod":             "module example.org/probe\n\ngo 1.22\n",
		"probe/wait_test.go": "package probe\nimport (\"testing\"; \"time\")\nfunc TestWait(t *testing.T) { time.Sleep(time.Minute) }\n",
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := w.writeFiles(ctx, filepath.Join(root, "src")); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := dockerTest(ctx, root, "probe", "")
		done <- err
	}()
	for {
		select {
		case err := <-done:
			t.Fatalf("test exited before cancellation: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
		data, _ := os.ReadFile(filepath.Join(root, "cid"))
		id := strings.TrimSpace(string(data))
		if len(id) != 64 {
			continue
		}
		out, err := exec.CommandContext(ctx, "docker", "inspect", "-f", "{{.State.Running}}", id).Output()
		if err != nil || strings.TrimSpace(string(out)) != "true" {
			continue
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled test, got %v", err)
		}
		if out := command(t, root, nil, "docker", "ps", "-aq", "--filter", "id="+id); len(out) != 0 {
			t.Fatalf("test container %s still exists", id)
		}
		return
	}
}

func TestSandboxCopies(t *testing.T) {
	// Only an acceptance copy may contain TestHidden. All three invocations
	// see the same edited source and the original workspace stays public.
	dir := fakeDocker(t, `
while [ "$1" != --mount ]; do shift; done
src=${2#type=bind,source=}
src=${src%,target=/src,readonly}
printf '%s\n' "$src" >> "$PROBE_DIR/dirs"
grep -q edited "$src/src/a.go"
case "$*" in
    *TestHidden*) test -f "$src/src/hidden_test.go"; name=TestHidden ;;
    *) test ! -e "$src/src/hidden_test.go"; name=TestPublic ;;
esac
for action in start run pass done; do
    case "$action" in
        start) echo '{"Action":"start","Package":"local/src"}' ;;
        done) echo '{"Action":"pass","Package":"local/src"}' ;;
        *) printf '{"Action":"%s","Package":"local/src","Test":"%s"}\n' "$action" "$name" ;;
    esac
done`)
	w := sampleFiles()
	w.files["src/a.go"] = "edited"
	spec := task{Package: "src", AcceptanceTest: "TestHidden"}
	if err := writeNewFile(filepath.Join(dir, "acceptance", "hidden_test.go"), "package src"); err != nil {
		t.Fatal(err)
	}
	for _, hidden := range []bool{false, true, false} {
		var report testReport
		var err error
		if hidden {
			report, err = w.acceptanceTests(context.Background(), spec, dir)
		} else {
			report, err = w.publicTests(context.Background(), "TestPublic", "")
		}
		if err != nil || report.Outcome != "pass" || len(report.Raw) == 0 {
			t.Fatalf("hidden=%v: %s, %v", hidden, report.Outcome, err)
		}
	}
	paths := strings.Fields(string(read(t, filepath.Join(dir, "dirs"))))
	slices.Sort(paths)
	if len(slices.Compact(paths)) != 3 {
		t.Fatal("reused a test directory")
	}
	for _, path := range paths {
		if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
			t.Errorf("leaked temporary copy %s", path)
		}
	}
}
