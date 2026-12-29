package reins_test

import (
	"fmt"
	"go/build"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSDKDependencyBuildContext(t *testing.T) {
	const module = "github.com/neobinary997/reins"
	const forbidden = "forbidden direct dependency: " + module + "/eval -> " + module
	const invalid = "package eval\nimport _ \"" + module + "\"\n"
	dir := t.TempDir()
	write := func(t *testing.T, name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	modern := slices.Contains(build.Default.ReleaseTags, "go1.24")
	loader := "architecture_go124_test.go"
	if !modern {
		loader = "architecture_legacy_test.go"
	}
	for _, file := range []string{"architecture_test.go", loader} {
		check, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		write(t, file, string(check))
	}
	write(t, "go.mod", "module "+module+"\ngo 1.22\n")
	write(t, "reins.go", "package reins\n")
	for _, pkg := range []string{"eval", "model", "trace", "internal/loop", "providers/openai"} {
		write(t, pkg+"/pkg.go", "package "+filepath.Base(pkg)+"\n")
	}
	// Neither test-only imports nor example applications constrain SDK packages.
	write(t, "eval/pkg_test.go", invalid)
	write(t, "examples/app.go", "package main\nimport _ \""+module+"\"\n")

	run := func(t *testing.T, goflags, wantError string, args ...string) {
		t.Helper()
		args = append([]string{"test", "-run", "^TestSDKDirectDependencies$"}, args...)
		cmd := exec.Command("go", append(args, ".")...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "GOWORK=off", "GOFLAGS="+goflags)
		out, err := cmd.CombinedOutput()
		if wantError != "" {
			if err == nil || !strings.Contains(string(out), wantError) {
				t.Fatalf("GOFLAGS=%q %v: expected %s, got %v\n%s", goflags, args, wantError, err, out)
			}
		} else if err != nil {
			t.Fatalf("GOFLAGS=%q: %v\n%s", goflags, err, out)
		}
	}
	run(t, "", "")
	t.Run("tags", func(t *testing.T) {
		defer write(t, "eval/tagged.go", "package eval\n")
		write(t, "eval/tagged.go", "//go:build reins_custom\n\n"+invalid)
		if modern {
			run(t, "-tags=reins_custom", "", "-tags=other")
		}
		run(t, "", forbidden, "-tags=reins_custom")
	})
	t.Run("race", func(t *testing.T) {
		cmd := exec.Command("go", "list", "-race", ".")
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "GOWORK=off", "GOFLAGS=")
		if out, err := cmd.CombinedOutput(); err != nil &&
			(strings.Contains(string(out), "-race requires") || strings.Contains(string(out), "-race is not supported")) {
			t.Skip(string(out))
		}
		defer write(t, "eval/race.go", "package eval\n")
		write(t, "eval/race.go", "//go:build race\n\n"+invalid)
		run(t, "", forbidden, "-race")
	})
	t.Run("overlay", func(t *testing.T) {
		replacement := filepath.Join(t.TempDir(), "replacement.go")
		write(t, "overlay.json", fmt.Sprintf(`{"Replace":{"eval/pkg.go":%q}}`, replacement))
		flags := "-overlay=overlay.json"
		if err := os.WriteFile(replacement, []byte("package eval\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if !modern {
			run(t, flags, "use go test -count=1")
			flags += " -count=1"
		}
		run(t, flags, "")
		if err := os.WriteFile(replacement, []byte(invalid), 0644); err != nil {
			t.Fatal(err)
		}
		run(t, flags, forbidden)
	})
}
