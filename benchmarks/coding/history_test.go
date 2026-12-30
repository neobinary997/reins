package coding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func command(t *testing.T, dir string, input []byte, name string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, stderr.Bytes())
	}
	return out
}

func TestHistoricalTasks(t *testing.T) {
	if os.Getenv("REINS_TEST_HISTORY") != "1" {
		t.Skip("requires the pinned Git history")
	}
	verifyTasks(t, false)
}

func TestDockerHistoricalTasks(t *testing.T) {
	if os.Getenv("REINS_TEST_DOCKER") != "1" {
		t.Skip("requires Docker and the pinned Git history")
	}
	verifyTasks(t, true)
}

func verifyTasks(t *testing.T, docker bool) {
	tasks, err := loadTasks("testdata")
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range tasks {
		t.Run(spec.ID, func(t *testing.T) {
			t.Setenv("GOWORK", "off")
			t.Setenv("GOPROXY", "off")
			t.Setenv("GOTOOLCHAIN", "local")
			t.Setenv("GOFLAGS", "")
			t.Setenv("REINS_TEST_DOCKER", "")
			t.Setenv("DASHSCOPE_API_KEY", "")
			w, err := spec.workspace(context.Background(), "../..")
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join("testdata", spec.ID)
			for _, variant := range []string{"original", "reference", "regression"} {
				t.Run(variant, func(t *testing.T) {
					verify(t, dir, spec, w, variant, docker)
				})
			}
		})
	}
}

func variantDir(t *testing.T, dir string, spec task, w *workspace, variant string) string {
	t.Helper()
	work, err := w.materialize(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(work); err != nil {
			t.Error(err)
		}
	})
	switch variant {
	case "reference":
		for _, name := range spec.ReferenceFiles {
			path := filepath.Join(spec.Package, name)
			data := command(t, "../..", nil, "git", "show", spec.Fix+":"+filepath.ToSlash(path))
			if err := os.WriteFile(filepath.Join(work, path), data, 0644); err != nil {
				t.Fatal(err)
			}
		}
	case "regression":
		apply(t, work, filepath.Join(dir, "regression.patch"))
	}
	return work
}

func verify(t *testing.T, dir string, spec task, w *workspace, variant string, docker bool) {
	work := variantDir(t, dir, spec, w, variant)
	if docker {
		// The trusted patches only change existing files. Rebuild this
		// variant's in-memory snapshot before either isolated run.
		candidate := &workspace{pkg: spec.Package, files: make(map[string]string)}
		for name := range w.files {
			candidate.files[name] = string(read(t, filepath.Join(work, name)))
		}
		checkDocker(t, dir, spec, candidate, variant != "reference")
		return
	}
	check(t, work, spec.Package, spec.PublicTest, "", false)
	if err := installAcceptance(context.Background(), dir, work, spec.Package); err != nil {
		t.Fatal(err)
	}
	check(t, work, spec.Package, spec.AcceptanceTest, spec.Failure, variant != "reference")
}

func checkDocker(t *testing.T, dir string, spec task, w *workspace, wantFail bool) {
	ctx := context.Background()
	public, err := w.publicTests(ctx, spec.PublicTest, "")
	if err != nil || public.Outcome != "pass" {
		t.Fatalf("public tests: %v, %s", err, public.Feedback)
	}
	t.Logf("public: %s", public.Outcome)
	acceptance, err := w.acceptanceTests(ctx, spec, dir)
	if err != nil {
		t.Fatal(err)
	}
	if wantFail {
		if acceptance.Outcome != "fail" || !strings.Contains(acceptance.Feedback, spec.Failure) {
			t.Fatalf("did not reproduce %q: %s", spec.Failure, acceptance.Feedback)
		}
	} else if acceptance.Outcome != "pass" {
		t.Fatalf("reference: %s", acceptance.Feedback)
	}
	t.Logf("acceptance: %s (expected)", acceptance.Outcome)
}

func apply(t *testing.T, work, path string) {
	t.Helper()
	command(t, work, read(t, path), "git", "apply", "--unidiff-zero", "-")
}

// A nonzero exit alone could mean a broken fixture, compiler error or timeout.
func check(t *testing.T, work, pkg, name, failure string, wantFail bool) {
	t.Helper()
	args := []string{"test", "-json", "-count=1", "-timeout=2m"}
	if failure != "" {
		args = append(args, "-run", "^"+name+"$")
	}
	cmd := exec.Command("go", append(args, "./"+pkg)...)
	cmd.Dir = work
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	decoder := json.NewDecoder(bytes.NewReader(out))
	var result string
	var matched bool
	for {
		var event struct{ Test, Action, Output string }
		if e := decoder.Decode(&event); e == io.EOF {
			break
		} else if e != nil {
			t.Fatalf("invalid go test output: %v\n%s\n%s", e, out, stderr.Bytes())
		}
		if event.Test == name {
			switch event.Action {
			case "pass", "fail", "skip":
				result = event.Action
			case "output":
				matched = matched || strings.Contains(event.Output, failure)
			}
		}
	}
	var exit *exec.ExitError
	ok := err == nil && result == "pass"
	if wantFail {
		ok = errors.As(err, &exit) && exit.ExitCode() == 1 && result == "fail" && matched
	}
	if !ok {
		t.Fatalf("%s: got %q (%v), want failure=%t\n%s\n%s", name, result, err, wantFail, out, stderr.Bytes())
	}
	t.Logf("%s: %s (expected)", name, result)
}
