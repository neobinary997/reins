package coding

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Only the benchmark supplies these files. Never accept a patch or an
// acceptance directory from a tool call.
func installAcceptance(ctx context.Context, dir, work, pkg string) error {
	dir = filepath.Join(dir, "acceptance")
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, file := range files {
		if !file.Type().IsRegular() {
			return fmt.Errorf("unexpected acceptance entry %q", file.Name())
		}
		path := filepath.Join(dir, file.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		switch {
		case strings.HasSuffix(path, ".patch"):
			if err := applyPatch(ctx, work, data); err != nil {
				return fmt.Errorf("install acceptance patch: %w", err)
			}
		case strings.HasSuffix(path, "_test.go"):
			if err := writeNewFile(filepath.Join(work, pkg, file.Name()), string(data)); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unknown acceptance file %q", path)
		}
	}
	return nil
}

func applyPatch(ctx context.Context, work string, data []byte) error {
	cmd := exec.CommandContext(ctx, "git", "apply", "--unidiff-zero", "-")
	cmd.Dir = work
	cmd.Stdin = strings.NewReader(string(data))
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
