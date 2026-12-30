package coding

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	sandboxImage = "golang:1.25-alpine"
	reportLimit  = 2 << 20
)

// publicTests exposes only the current source snapshot. An optional filter
// selects one exact top-level test, never a command or regular expression.
func (w *workspace) publicTests(ctx context.Context, required, filter string) (testReport, error) {
	if filter != "" {
		required = filter
	}
	return w.sandboxTest(ctx, required, filter, "")
}

// acceptanceTests installs trusted checks in a fresh copy after the agent stops.
func (w *workspace) acceptanceTests(ctx context.Context, spec task, taskDir string) (testReport, error) {
	if spec.Package != w.pkg || taskDir == "" {
		return testReport{}, errors.New("invalid acceptance task")
	}
	return w.sandboxTest(ctx, spec.AcceptanceTest, spec.AcceptanceTest, taskDir)
}

func (w *workspace) sandboxTest(ctx context.Context, required, filter, taskDir string) (report testReport, err error) {
	if !testName.MatchString(required) || !taskPath(w.pkg) {
		return testReport{}, errors.New("invalid test target")
	}
	fields := strings.Fields(w.files["go.mod"])
	if len(fields) < 2 || fields[0] != "module" {
		return testReport{}, errors.New("expected a leading module directive in go.mod")
	}
	// Keep the parent private. Only its readable src child is mounted for
	// the unprivileged container user. The Docker ID stays outside that mount.
	root, err := os.MkdirTemp("", "reins-tests-")
	if err != nil {
		return testReport{}, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(root)) }()
	src := filepath.Join(root, "src")
	if err := w.writeFiles(ctx, src); err != nil {
		return testReport{}, err
	}
	if taskDir != "" {
		if err := installAcceptance(ctx, taskDir, src, w.pkg); err != nil {
			return testReport{}, err
		}
	}
	output, exit, err := dockerTest(ctx, root, w.pkg, filter)
	if err != nil {
		return testReport{}, err
	}
	return parseTestReport(output, exit, fields[1]+"/"+w.pkg, required)
}

func dockerArgs(root, pkg, filter string) []string {
	args := []string{
		"run", "--rm", "--init", "--pull=never", "--network=none", "--read-only",
		"--user=65534:65534", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--memory=1g", "--cpus=2", "--pids-limit=256", "--log-driver=none",
		"--tmpfs=/tmp:rw,exec,size=512m", "--cidfile", filepath.Join(root, "cid"),
		"--mount", "type=bind,source=" + filepath.Join(root, "src") + ",target=/src,readonly",
		"-w", "/src", "-e", "GOCACHE=/tmp/cache", "-e", "GOPROXY=off",
		"-e", "GOTOOLCHAIN=local", "-e", "GOWORK=off",
		sandboxImage, "timeout", "-k", "5", "150", "go", "test", "-json", "-count=1", "-timeout=2m",
	}
	if filter != "" {
		args = append(args, "-run", "^"+filter+"$")
	}
	return append(args, "./"+pkg)
}

// Docker's client and container have independent lifetimes. Enforce a time
// limit in both, and explicitly remove the container on early client exit.
func dockerTest(parent context.Context, root, pkg, filter string) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(parent, 165*time.Second)
	defer cancel()
	cmd := benchmarkCommand(ctx, "", "docker", dockerArgs(root, pkg, filter)...)
	cmd.WaitDelay = 3 * time.Second
	out := reportBuffer{cancel: cancel}
	cmd.Stdout = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		cause := ctx.Err()
		if out.exceeded {
			cause = errors.New("go test report exceeded 2 MiB")
		}
		return nil, 0, errors.Join(cause, removeContainer(root))
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return nil, 0, errors.Join(fmt.Errorf("Docker test failed (check service, local %s image and limits): %w", sandboxImage, err), removeContainer(root))
		}
	}
	return out.buf.Bytes(), cmd.ProcessState.ExitCode(), nil
}

func removeContainer(root string) error {
	data, err := os.ReadFile(filepath.Join(root, "cid"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	id := strings.TrimSpace(string(data))
	if decoded, err := hex.DecodeString(id); err != nil || len(decoded) != 32 {
		return errors.New("invalid Docker container ID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := benchmarkCommand(ctx, "", "docker", "rm", "-f", id).Run(); err != nil {
		return fmt.Errorf("remove test container %s: %w", id, err)
	}
	return nil
}

type reportBuffer struct {
	buf      bytes.Buffer
	cancel   context.CancelFunc
	exceeded bool
}

func (b *reportBuffer) Write(p []byte) (int, error) {
	if b.exceeded || len(p) > reportLimit-b.buf.Len() {
		b.exceeded = true
		b.cancel()
		return len(p), nil
	}
	return b.buf.Write(p)
}
