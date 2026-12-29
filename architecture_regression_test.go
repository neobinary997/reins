//go:build archtest

package reins_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Run the real check in a small module, including the outer go test cache.
func TestSDKDependencyBuildContext(t *testing.T) {
	const forbidden = "forbidden direct dependency: " + sdkModule + "/eval -> " + sdkModule
	const invalid = "package eval\nimport _ \"" + sdkModule + "\"\n"
	dir := filepath.Join(t.TempDir(), "sdk")
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	check, err := os.ReadFile("architecture_test.go")
	if err != nil {
		t.Fatal(err)
	}
	write("architecture_test.go", string(check))
	write("go.mod", "module "+sdkModule+"\ngo 1.22\n")
	for pkg := range sdkDependencies() {
		write("."+strings.TrimPrefix(pkg, sdkModule)+"/pkg.go", "package "+filepath.Base(pkg)+"\n")
	}
	write("eval/generate.go", "//go:build ignore\n\npackage main\nfunc main() {}\n")
	write("eval/pkg_test.go", invalid)
	write("examples/app.go", "package main\nimport _ \""+sdkModule+"\"\n")
	write("eval/tagged.go", "//go:build reins_custom || race\n\n"+invalid)

	run := func(t *testing.T, flags string, wantForbidden bool) {
		t.Helper()
		cmd := exec.Command("go", "test", ".")
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "GOWORK=off", "GOFLAGS="+flags)
		out, err := cmd.CombinedOutput()
		if flags == "-race" && (strings.Contains(string(out), "-race requires") || strings.Contains(string(out), "-race is not supported")) {
			t.Skip(string(out))
		}
		if wantForbidden && err != nil && strings.Contains(string(out), forbidden) {
			return
		}
		if err != nil || wantForbidden {
			t.Fatalf("GOFLAGS=%q, want forbidden import=%t: %v\n%s", flags, wantForbidden, err, out)
		}
	}
	run(t, "", false)
	run(t, "-tags=reins_custom", true)
	t.Run("race", func(t *testing.T) { run(t, "-race", true) })

	// A cached pass must not hide changes to an unrelated SDK package.
	write("eval/pkg.go", invalid)
	run(t, "", true)

	// The replacement changes in place outside the module.
	write("overlay.json", `{"Replace":{"eval/pkg.go":"../replacement.go"}}`)
	const overlay = "-overlay=overlay.json -count=1"
	write("../replacement.go", "package eval\n")
	run(t, overlay, false)
	write("../replacement.go", invalid)
	run(t, overlay, true)
}
