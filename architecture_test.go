package reins_test

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestSDKDirectDependencies(t *testing.T) {
	const module = "github.com/neobinary997/reins"
	// Keep these permissions in sync with the package table in docs/design.md.
	allowed := map[string][]string{
		module:                       {module + "/internal/loop", module + "/model", module + "/trace"},
		module + "/internal/loop":    {module + "/model", module + "/trace"},
		module + "/model":            {module + "/trace"},
		module + "/trace":            nil,
		module + "/eval":             {module + "/trace"},
		module + "/providers/openai": {module + "/model"},
	}

	// Include source directory changes and GOFLAGS in the test cache key.
	// The test runner cannot track reads made by the go list subprocess.
	_ = os.Getenv("GOFLAGS")
	args := []string{"list", "-f", `{{.ImportPath}} {{join .Imports " "}}`}
	for pkg := range allowed {
		dir := "." + strings.TrimPrefix(pkg, module)
		if _, err := os.ReadDir(dir); err != nil {
			t.Fatal(err)
		}
		args = append(args, pkg)
	}
	out, err := exec.Command("go", args...).Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("go list: %v\n%s", err, exit.Stderr)
		}
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		pkg := fields[0]
		for _, dep := range fields[1:] {
			if dep != module && !strings.HasPrefix(dep, module+"/") {
				continue
			}
			if !slices.Contains(allowed[pkg], dep) {
				t.Errorf("forbidden direct dependency: %s -> %s", pkg, dep)
			}
		}
	}
}
