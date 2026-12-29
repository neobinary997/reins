package reins_test

import (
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

	for pkg, deps := range allowed {
		dir := "." + strings.TrimPrefix(pkg, module)
		for _, dep := range sdkImports(t, dir) {
			if dep != module && !strings.HasPrefix(dep, module+"/") {
				continue
			}
			if !slices.Contains(deps, dep) {
				t.Errorf("forbidden direct dependency: %s -> %s", pkg, dep)
			}
		}
	}
}
