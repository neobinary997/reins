package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func validSeed(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// Pin compilation and execution to the same local image, including its target
// architecture. Increment the cache version when changing the build settings.
func (p *project) warmCache(ctx context.Context, dir string) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	p.progress.report("checking Docker build cache")
	out, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", sandboxImage).Output()
	if err != nil {
		return // The required preflight will diagnose an unavailable sandbox.
	}
	id := strings.TrimSpace(string(out))
	digest, ok := strings.CutPrefix(id, "sha256:")
	if _, err := hex.DecodeString(digest); !ok || len(digest) != 64 || err != nil {
		return
	}
	p.image = id
	path := filepath.Join(dir, "v1-"+digest+".tar")
	if !validSeed(path) {
		p.progress.report("preparing Go build cache from the public fixture")
		if err := buildSeed(ctx, id, path); err != nil {
			p.progress.report("cache unavailable, using a cold sandbox")
			return
		}
	}
	p.seed = path
	p.progress.report("Go build cache ready")
}

// Only compile a fresh copy of the embedded public project. Neither a candidate
// nor independent acceptance tests may ever populate the persistent cache.
func buildSeed(ctx context.Context, image, path string) error {
	dir, err := os.MkdirTemp("", "reins-public-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	src, err := prepare(dir, true)
	if err != nil {
		return err
	}
	src.image = image

	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".seed-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	cmd := src.sandbox(ctx, "sh", "-ec", `go test -run '^$' -count=1 . >&2
go build encoding/csv
tar -cf - -C /tmp/cache .`)
	cmd.Stdout = f
	runErr := cmd.Run()
	closeErr := f.Close()
	if runErr != nil {
		return runErr
	}
	if closeErr != nil {
		return closeErr
	}
	if !validSeed(f.Name()) {
		return fmt.Errorf("empty Go cache archive")
	}
	// The container reads the bind-mounted file as uid 65534. Its parent
	// directory on the host is private. Publish only fully written archives.
	if err := os.Chmod(f.Name(), 0644); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
