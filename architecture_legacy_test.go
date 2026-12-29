//go:build !go1.24

package reins_test

import (
	"flag"
	"go/build"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Older test binaries lack build settings, and embed reads the files on
// disk even when the Go command has replaced them with an overlay.
func sdkImports(t *testing.T, dir string) []string {
	t.Helper()
	if strings.Contains(os.Getenv("GOFLAGS"), "-overlay") {
		// A cached result cannot track replacements outside the module.
		if log := flag.Lookup("test.testlogfile"); log != nil && log.Value.String() != "" {
			t.Fatal("use go test -count=1 with overlays on Go < 1.24")
		}
		out, err := exec.Command("go", "list", "-f", `{{join .Imports " "}}`, dir).CombinedOutput()
		if err != nil {
			t.Fatalf("inspect %s: %v\n%s", dir, err, out)
		}
		return strings.Fields(string(out))
	}

	// Check all source variants when the active tags cannot be recovered.
	ctx := build.Default
	ctx.UseAllFiles = true
	p, err := ctx.ImportDir(dir, 0)
	if err != nil {
		t.Fatalf("inspect %s: %v", dir, err)
	}
	return p.Imports
}
