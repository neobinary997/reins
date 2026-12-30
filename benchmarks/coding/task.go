package coding

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type task struct {
	ID             string `json:"-"`
	Prompt         string `json:"-"`
	Fix            string
	Package        string
	ReferenceFiles []string
	Paths          []string
	PublicTest     string
	AcceptanceTest string
	Failure        string
}

// loadTasks validates the entire suite before any historical project is opened.
func loadTasks(dir string) ([]task, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var tasks []task
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		spec, err := loadTask(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("task %q: %w", entry.Name(), err)
		}
		spec.ID = entry.Name()
		tasks = append(tasks, spec)
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("no tasks in %s", dir)
	}
	return tasks, nil
}

func loadTask(dir string) (task, error) {
	var spec task
	data, err := os.ReadFile(filepath.Join(dir, "task.json"))
	if err != nil {
		return task{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&spec); err != nil {
		return task{}, fmt.Errorf("task.json: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return task{}, fmt.Errorf("task.json: expected a single JSON object")
	}
	if err := spec.validate(); err != nil {
		return task{}, fmt.Errorf("task.json: %w", err)
	}
	for _, name := range []string{"prompt.md", "regression.patch"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return task{}, err
		}
		if len(bytes.TrimSpace(data)) == 0 {
			return task{}, fmt.Errorf("empty %s", name)
		}
		if name == "prompt.md" {
			spec.Prompt = string(data)
		}
	}
	files, err := os.ReadDir(filepath.Join(dir, "acceptance"))
	if err != nil {
		return task{}, err
	}
	hasTest := false
	for _, file := range files {
		if !file.Type().IsRegular() {
			return task{}, fmt.Errorf("invalid acceptance file %q", file.Name())
		}
		switch {
		case strings.HasSuffix(file.Name(), "_test.go"):
			hasTest = true
		case strings.HasSuffix(file.Name(), ".patch"):
		default:
			return task{}, fmt.Errorf("unknown acceptance file %q", file.Name())
		}
	}
	if !hasTest {
		return task{}, fmt.Errorf("missing acceptance test")
	}
	return spec, nil
}

var testName = regexp.MustCompile(`^Test[A-Z0-9_][A-Za-z0-9_]*$`)

func (spec task) validate() error {
	if _, err := hex.DecodeString(spec.Fix); len(spec.Fix) != 40 || err != nil {
		return fmt.Errorf("fix must be a full Git commit hash")
	}
	if !taskPath(spec.Package) || len(spec.ReferenceFiles) == 0 || len(spec.Paths) == 0 {
		return fmt.Errorf("invalid package or missing project files")
	}
	for _, name := range spec.ReferenceFiles {
		if !taskPath(name) || strings.Contains(name, "/") {
			return fmt.Errorf("invalid reference file %q", name)
		}
	}
	for _, path := range spec.Paths {
		// The historical snapshots include root Go files through this Git pathspec.
		if path != ":(glob)*.go" && (!taskPath(path) || strings.ContainsAny(path, "*?[")) {
			return fmt.Errorf("invalid snapshot path %q", path)
		}
	}
	if !testName.MatchString(spec.PublicTest) || !testName.MatchString(spec.AcceptanceTest) ||
		spec.PublicTest == spec.AcceptanceTest || strings.TrimSpace(spec.Failure) == "" {
		return fmt.Errorf("invalid test names or missing failure message")
	}
	return nil
}

func taskPath(path string) bool {
	if path == "." || !fs.ValidPath(path) || !filepath.IsLocal(path) || strings.ContainsAny(path, "\\:\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}
