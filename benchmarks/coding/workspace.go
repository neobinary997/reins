// Package coding provides the isolated project fixtures for the coding benchmark.
package coding

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// Each sample owns its files. Tools operate on exact archive names, never
// on host paths. Only a test or acceptance run needs an on-disk copy.
type workspace struct {
	pkg      string
	files    map[string]string
	progress sampleProgress
}

// Do not forward model credentials to Git or the Docker client. Filtering
// per command also leaves the caller's environment intact across runs.
func benchmarkCommand(ctx context.Context, dir, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(cmd.Environ(), func(entry string) bool {
		return strings.HasPrefix(entry, "DASHSCOPE_API_KEY=") || strings.HasPrefix(entry, "DASHSCOPE_BASE_URL=")
	})
	return cmd
}

func (spec task) workspace(ctx context.Context, repo string) (*workspace, error) {
	args := []string{"archive", "--format=tar", spec.Fix + "^", "--", "go.mod"}
	cmd := benchmarkCommand(ctx, repo, "git", append(args, spec.Paths...)...)
	data, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("export %s from %s^ (requires local Git history): %w", spec.ID, spec.Fix, err)
	}
	w, err := readWorkspace(ctx, spec.Package, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if spec.ID == longLogCase {
		if _, exists := w.files["incident.log"]; exists {
			return nil, errors.New("incident.log already present in snapshot")
		}
		w.files["incident.log"] = incidentLog()
	}
	return w, nil
}

const maxFileSize = 1 << 20

func readWorkspace(ctx context.Context, pkg string, src io.Reader) (*workspace, error) {
	w := &workspace{pkg: pkg, files: make(map[string]string)}
	r := tar.NewReader(src)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeXGlobalHeader { // Git commit metadata.
			continue
		}
		if h.Typeflag == tar.TypeDir && taskPath(strings.TrimSuffix(h.Name, "/")) {
			continue
		}
		if h.Typeflag != tar.TypeReg || !taskPath(h.Name) || h.Size > maxFileSize {
			return nil, fmt.Errorf("unsupported snapshot entry %q", h.Name)
		}
		if _, exists := w.files[h.Name]; exists {
			return nil, fmt.Errorf("duplicate snapshot entry %q", h.Name)
		}
		data, err := io.ReadAll(r)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return nil, fmt.Errorf("expected text in %q", h.Name)
		}
		w.files[h.Name] = string(data)
	}
	if _, ok := w.files["go.mod"]; !ok {
		return nil, errors.New("snapshot missing go.mod")
	}
	for name := range w.files {
		if w.editable(name) {
			return w, nil
		}
	}
	return nil, fmt.Errorf("no Go sources in target package %q", pkg)
}

func (w *workspace) editable(name string) bool {
	return path.Dir(name) == w.pkg && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
}

// materialize freezes the current files for one consumer. The caller owns
// the returned directory and must remove it after use.
func (w *workspace) materialize(ctx context.Context) (string, error) {
	dir, err := os.MkdirTemp("", "reins-coding-")
	if err != nil {
		return "", err
	}
	if err := w.writeFiles(ctx, dir); err != nil {
		return "", errors.Join(err, os.RemoveAll(dir))
	}
	return dir, nil
}

func (w *workspace) writeFiles(ctx context.Context, dir string) error {
	for name, content := range w.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := writeNewFile(path, content); err != nil {
			return err
		}
	}
	return nil
}

func writeNewFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	// Catch collisions on case-insensitive filesystems.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	return errors.Join(err, f.Close())
}
