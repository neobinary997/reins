package coding

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadTasks(t *testing.T) {
	tasks, err := loadTasks("testdata")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, spec := range tasks {
		ids = append(ids, spec.ID)
		prompt, err := os.ReadFile(filepath.Join("testdata", spec.ID, "prompt.md"))
		if err != nil || string(prompt) != spec.Prompt {
			t.Fatalf("%s: prompt mismatch: %v", spec.ID, err)
		}
	}
	if !slices.IsSorted(ids) {
		t.Fatalf("tasks out of order: %v", ids)
	}
	for _, id := range []string{"batch-paused-run", "csv-acceptance-order", "eval-snapshot-isolation"} {
		if !slices.Contains(ids, id) {
			t.Errorf("missing task %s", id)
		}
	}
}

func TestLoadTasksRejectsInvalidSuite(t *testing.T) {
	const manifest = `{
		"fix":"d650177ab104810afeeced0d7ba509c66de782df",
		"package":"eval", "paths":["eval"], "referenceFiles":["eval.go"],
		"publicTest":"TestPublic", "acceptanceTest":"TestHidden", "failure":"mismatch"
	}`
	for _, tc := range []struct {
		name, file, content string
	}{
		{"unknown field", "task.json", strings.Replace(manifest, "{", `{"id":"other",`, 1)},
		{"trailing object", "task.json", manifest + "{}"},
		{"short hash", "task.json", strings.Replace(manifest, "d650177ab104810afeeced0d7ba509c66de782df", "d650177", 1)},
		{"nonhex hash", "task.json", strings.Replace(manifest, "d650177", "z650177", 1)},
		{"parent package", "task.json", strings.Replace(manifest, `"eval"`, `"../eval"`, 1)},
		{"absolute reference", "task.json", strings.Replace(manifest, "eval.go", "/eval.go", 1)},
		{"backslash reference", "task.json", strings.Replace(manifest, "eval.go", `..\\eval.go`, 1)},
		{"pathspec escape", "task.json", strings.Replace(manifest, `["eval"]`, `["../eval"]`, 1)},
		{"wildcard", "task.json", strings.Replace(manifest, `["eval"]`, `["eval/*"]`, 1)},
		{"git directory", "task.json", strings.Replace(manifest, `["eval"]`, `["eval/.GiT/config"]`, 1)},
		{"newline", "task.json", strings.Replace(manifest, `["eval"]`, `["eval\n"]`, 1)},
		{"test pattern", "task.json", strings.Replace(manifest, "TestPublic", "Test.*", 1)},
		{"invalid acceptance name", "task.json", strings.Replace(manifest, "TestHidden", "Testhidden", 1)},
		{"empty prompt", "prompt.md", " \n"},
		{"empty patch", "regression.patch", ""},
		{"no acceptance test", "acceptance/hidden_test.go", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, id := range []string{"a-valid", "b-invalid"} {
				root := filepath.Join(dir, id)
				if err := os.MkdirAll(filepath.Join(root, "acceptance"), 0755); err != nil {
					t.Fatal(err)
				}
				files := map[string]string{
					"task.json": manifest, "prompt.md": "issue", "regression.patch": "patch",
					"acceptance/hidden_test.go": "package eval", "acceptance/setup.patch": "patch",
				}
				if id == "b-invalid" {
					files[tc.file] = tc.content
				}
				for name, contents := range files {
					if contents == "" {
						continue
					}
					if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0644); err != nil {
						t.Fatal(err)
					}
				}
			}
			tasks, err := loadTasks(dir)
			if err == nil || !strings.Contains(err.Error(), "b-invalid") || tasks != nil {
				t.Fatalf("expected rejection of entire suite, got %v, %v", tasks, err)
			}
		})
	}
}
