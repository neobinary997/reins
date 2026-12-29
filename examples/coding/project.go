// Command coding demonstrates a CSV repair task with independent acceptance tests.
package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

//go:embed testdata
var fixture embed.FS

type project struct {
	dir      string
	isolated bool
	progress *progress
	image    string
	seed     string
}

const sandboxImage = "golang:1.25-alpine"

func (p project) sandbox(ctx context.Context, args ...string) *exec.Cmd {
	flags := []string{"run", "--rm", "--pull=never", "--network=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--user=65534:65534", "--memory=1g", "--cpus=2", "--pids-limit=256", "--tmpfs=/tmp:rw,exec,size=512m",
		"-e", "GOCACHE=/tmp/cache", "-e", "GOPROXY=off", "-e", "GOTOOLCHAIN=local",
		"--mount", "type=bind,source=" + p.dir + ",target=/src,readonly", "-w", "/src"}
	if validSeed(p.seed) {
		flags = append(flags, "--mount", "type=bind,source="+p.seed+",target=/seed.tar,readonly")
		// Only the container's private tmpfs is writable. Never reuse test output.
		const restore = `mkdir /tmp/cache
if ! tar -xf /seed.tar -C /tmp/cache 2>/dev/null; then export GOCACHE=/tmp/cold; fi
exec "$@"`
		args = append([]string{"sh", "-ec", restore, "restore"}, args...)
	}
	flags = append(flags, p.image, "timeout", "80")
	return exec.CommandContext(ctx, "docker", append(flags, args...)...)
}

// Exercise the actual image and mounts without executing any project code.
func (p project) preflight(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := p.sandbox(ctx, "sh", "-ec", "test -r go.mod && test -r parser.go && test -r parser_test.go && test -w /tmp && go version")
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("Docker preflight failed: check the service, local %s image and project mount: %w", sandboxImage, err)
	}
	return nil
}

func prepare(dir string, isolated bool) (project, error) {
	dir = filepath.Join(dir, "project")
	if err := os.Mkdir(dir, 0755); err != nil {
		return project{}, err
	}
	for _, name := range []string{"go.mod", "parser.go", "parser_test.go"} {
		src := "testdata/project/" + name
		if name == "go.mod" {
			src += ".txt" // A nested Go module would be excluded from go:embed.
		}
		data, err := fixture.ReadFile(src)
		if err != nil {
			return project{}, err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
			return project{}, err
		}
	}
	return project{dir: dir, isolated: isolated, image: sandboxImage}, nil
}

// Run only the fixed project test command. Live model code is never run on the host.
func (p project) test(ctx context.Context, acceptance bool) (string, error) {
	if acceptance {
		data, err := fixture.ReadFile("testdata/compat_test.go")
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(p.dir, "compat_test.go"), data, 0644); err != nil {
			return "", err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	args := []string{"test", "-json", "-count=1", "-timeout=5s", "."}
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = p.dir
	if p.isolated {
		cmd = p.sandbox(ctx, append([]string{"go"}, args...)...)
	} else {
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local", "GOFLAGS=")
	}
	var out limitedOutput
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || out.buf.Len() == 0 {
			if p.isolated {
				return "", fmt.Errorf("Docker test command failed: check the sandbox and resource limits: %w", err)
			}
			return "", fmt.Errorf("test command: %w: %.512s", err, out.buf.String())
		}
	}
	if out.truncated {
		return "", errors.New("test output exceeded limit")
	}
	return out.buf.String(), err
}

type limitedOutput struct {
	buf       bytes.Buffer
	truncated bool
}

func (o *limitedOutput) Write(b []byte) (int, error) {
	const limit = 128 << 10
	n := len(b)
	if n > limit-o.buf.Len() {
		b = b[:limit-o.buf.Len()]
		o.truncated = true
	}
	o.buf.Write(b)
	return n, nil
}

// A build error, skipped test or broken test harness is not an assertion failure.
func verdicts(raw string) (map[string]string, error) {
	dec := json.NewDecoder(bytes.NewBufferString(raw))
	results := map[string]string{}
	for {
		var event struct{ Action, Test, Package string }
		if err := dec.Decode(&event); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		if event.Package != "example.org/csvfix" || (event.Action != "pass" && event.Action != "fail") {
			continue
		}
		if _, dup := results[event.Test]; dup {
			return nil, errors.New("duplicate test result")
		}
		results[event.Test] = event.Action
	}
	if results["TestCSV"] == "" || results["TestCompatibility"] == "" {
		return nil, errors.New("missing required test result")
	}
	want := "pass"
	if results["TestCSV"] == "fail" || results["TestCompatibility"] == "fail" {
		want = "fail"
	}
	if results[""] != want {
		return nil, errors.New("inconsistent package result")
	}
	return results, nil
}
