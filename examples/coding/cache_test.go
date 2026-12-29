package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCacheMissFallsBackToColdSandbox(t *testing.T) {
	p, err := prepare(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	id := "sha256:" + strings.Repeat("a", 64)
	// A failed seed build must not publish partially written output.
	fake := "#!/bin/sh\nif [ \"$1\" = image ]; then echo " + id + "; exit 0; fi\necho partial; exit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(fake), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	cache := t.TempDir()
	p.warmCache(context.Background(), cache)
	files, err := os.ReadDir(cache)
	if err != nil || len(files) != 0 || p.image != id || p.seed != "" {
		t.Fatalf("unexpected cache %v, %v, %+v", files, err, p)
	}
	args := strings.Join(p.sandbox(context.Background(), "go", "test").Args, " ")
	if strings.Contains(args, "seed.tar") || !strings.Contains(args, id) || !strings.Contains(args, "--network=none") {
		t.Fatalf("unsafe fallback %q", args)
	}
}

func TestIsolatedCache(t *testing.T) {
	if os.Getenv("REINS_TEST_DOCKER") != "1" {
		t.Skip("set REINS_TEST_DOCKER=1 for fresh sandbox checks")
	}
	ctx := context.Background()
	cache := t.TempDir()
	var seed string
	for _, tc := range []struct{ file, compat string }{{"fixed.go", "pass"}, {"broken.go", "fail"}} {
		p, err := prepare(t.TempDir(), true)
		if err != nil {
			t.Fatal(err)
		}
		// A candidate must not enter the seed, even if it exists before warmup.
		if err := os.WriteFile(filepath.Join(p.dir, "parser.go"), []byte("invalid"), 0644); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		p.warmCache(ctx, cache)
		t.Logf("prepare=%v", time.Since(start))
		if !validSeed(p.seed) || (seed != "" && p.seed != seed) {
			t.Fatalf("invalid seed %q", p.seed)
		}
		seed = p.seed
		if err := p.preflight(ctx); err != nil {
			t.Fatal(err)
		}
		src, err := fixture.ReadFile("testdata/" + tc.file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p.dir, "parser.go"), src, 0644); err != nil {
			t.Fatal(err)
		}
		before, err := os.Stat(seed)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.test(ctx, false); err != nil {
			t.Fatal(err)
		}
		start = time.Now()
		raw, cmdErr := p.test(ctx, true)
		t.Logf("acceptance=%v", time.Since(start))
		got, err := verdicts(raw)
		if err != nil || got["TestCompatibility"] != tc.compat || got["TestCSV"] != "pass" || (cmdErr == nil) != (tc.compat == "pass") {
			t.Fatalf("%v %v %v %.500s", got, err, cmdErr, raw)
		}
		after, err := os.Stat(seed)
		if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
			t.Fatal("test changed the trusted cache")
		}
	}
}
