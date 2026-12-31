package reins_test

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const sdkModule = "github.com/neobinary997/reins"

// Keep these permissions in sync with the package table in docs/design.md.
func sdkDependencies() map[string][]string {
	return map[string][]string{
		sdkModule:                       {sdkModule + "/internal/loop", sdkModule + "/model", sdkModule + "/trace"},
		sdkModule + "/internal/loop":    {sdkModule + "/model", sdkModule + "/trace"},
		sdkModule + "/window":           {sdkModule + "/internal/loop", sdkModule + "/model"},
		sdkModule + "/repeat":           {sdkModule + "/internal/loop", sdkModule + "/model"},
		sdkModule + "/model":            {sdkModule + "/trace"},
		sdkModule + "/trace":            nil,
		sdkModule + "/eval":             {sdkModule + "/trace"},
		sdkModule + "/batch":            {sdkModule + "/eval", sdkModule + "/trace"},
		sdkModule + "/providers/openai": {sdkModule + "/model"},
	}
}

func TestSDKDirectDependencies(t *testing.T) {
	allowed := sdkDependencies()
	// The test cache cannot see reads by go list. Track the shared build
	// flags and package directories here. Use -count=1 for overlays.
	_ = os.Getenv("GOFLAGS")
	args := []string{"list", "-f", `{{.ImportPath}} {{join .Imports " "}}`}
	for pkg := range allowed {
		if _, err := os.ReadDir("." + strings.TrimPrefix(pkg, sdkModule)); err != nil {
			t.Fatal(err)
		}
		args = append(args, pkg)
	}
	cmd := exec.Command("go", args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			t.Fatal("go list returned an empty package record")
		}
		pkg := fields[0]
		for _, dep := range fields[1:] {
			if dep != sdkModule && !strings.HasPrefix(dep, sdkModule+"/") {
				continue
			}
			if !slices.Contains(allowed[pkg], dep) {
				t.Errorf("forbidden direct dependency: %s -> %s", pkg, dep)
			}
		}
	}
}
