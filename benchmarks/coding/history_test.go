// Package coding verifies trusted historical fixtures without running an agent.
package coding

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type task struct {
	Fix            string
	Package        string
	ReferenceFiles []string
	Paths          []string
	PublicTest     string
	AcceptanceTest string
	Failure        string
}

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
	// A shallow checkout can validate the task definitions without fetching history.
	dirs, err := os.ReadDir("testdata")
	if err != nil || len(dirs) == 0 {
		t.Fatalf("no tasks: %v", err)
	}
	for _, entry := range dirs {
		t.Run(entry.Name(), func(t *testing.T) {
			dir := filepath.Join("testdata", entry.Name())
			var spec task
			decoder := json.NewDecoder(bytes.NewReader(read(t, filepath.Join(dir, "task.json"))))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&spec); err != nil {
				t.Fatal(err)
			}
			if len(spec.Fix) != 40 || len(spec.Paths) == 0 || spec.Package == "" || len(spec.ReferenceFiles) == 0 ||
				spec.PublicTest == "" || spec.AcceptanceTest == "" || spec.Failure == "" {
				t.Fatal("incomplete task definition")
			}
			for _, name := range []string{"prompt.md", "regression.patch"} {
				if len(bytes.TrimSpace(read(t, filepath.Join(dir, name)))) == 0 {
					t.Fatalf("empty %s", name)
				}
			}
			files, err := os.ReadDir(filepath.Join(dir, "acceptance"))
			if err != nil || len(files) == 0 {
				t.Fatalf("no acceptance files: %v", err)
			}
			if os.Getenv("REINS_TEST_HISTORY") != "1" {
				t.Skip("set REINS_TEST_HISTORY=1 in a checkout with the pinned Git history")
			}
			t.Setenv("GOWORK", "off")
			t.Setenv("GOPROXY", "off")
			t.Setenv("GOTOOLCHAIN", "local")
			t.Setenv("GOFLAGS", "")
			t.Setenv("REINS_TEST_DOCKER", "")
			t.Setenv("DASHSCOPE_API_KEY", "")
			args := []string{"archive", "--format=tar", spec.Fix + "^", "--", "go.mod"}
			snapshot := command(t, "../..", nil, "git", append(args, spec.Paths...)...)
			for _, variant := range []string{"original", "reference", "regression"} {
				t.Run(variant, func(t *testing.T) {
					verify(t, dir, spec, snapshot, variant, files)
				})
			}
		})
	}
}

func verify(t *testing.T, dir string, spec task, snapshot []byte, variant string, files []os.DirEntry) {
	work := t.TempDir()
	command(t, work, snapshot, "tar", "-xf", "-")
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
	check(t, work, spec.Package, spec.PublicTest, "", false)
	installAcceptance(t, dir, work, spec.Package, files)
	check(t, work, spec.Package, spec.AcceptanceTest, spec.Failure, variant != "reference")
}

func installAcceptance(t *testing.T, dir, work, pkg string, files []os.DirEntry) {
	for _, file := range files {
		path := filepath.Join(dir, "acceptance", file.Name())
		switch {
		case strings.HasSuffix(path, ".patch"):
			apply(t, work, path)
		case strings.HasSuffix(path, "_test.go"):
			if err := os.WriteFile(filepath.Join(work, pkg, file.Name()), read(t, path), 0644); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("unknown acceptance file %s", path)
		}
	}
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
