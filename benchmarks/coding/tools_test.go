package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
)

func sampleFiles() *workspace {
	return &workspace{pkg: "src", files: map[string]string{
		"go.mod":   "module local",
		"src/a.go": "aaa\r\n猫.a\nthird", "src/b.go": "猫.a\n",
		"src/a_test.go": "test", "src/testdata/input.go": "fixture",
		"src2/helper.go": "other", "src/config.json": "{}",
	}}
}

func executeFileTool(ctx context.Context, w *workspace, name, args string) (string, error) {
	for _, tool := range w.fileTools() {
		if tool.Definition.Name == name {
			return tool.Execute(ctx, json.RawMessage(args))
		}
	}
	panic("unknown tool " + name)
}

func TestFileTools(t *testing.T) {
	w := sampleFiles()
	for _, tc := range []struct{ tool, args, want string }{
		{"list_files", `{"path":"src"}`, "src/a.go\nsrc/a_test.go\nsrc/b.go\nsrc/config.json\nsrc/testdata/input.go"},
		{"search", `{"query":"猫.a"}`, "src/a.go:2:猫.a\nsrc/b.go:1:猫.a"},
		{"search", `{"query":"猫.a","path":"src/b.go"}`, "src/b.go:1:猫.a"},
		{"search", `{"query":"other","path":"src"}`, "No matches."},
		{"read_file", `{"path":"src/a.go","end_line":2}`, "aaa\r\n猫.a\n"},
		{"read_file", `{"path":"src/a.go","start_line":2,"end_line":99}`, "猫.a\nthird"},
		{"read_file", `{"path":"src/a.go","start_line":3}`, "third"},
		{"edit_file", `{"path":"src/a.go","old_text":"aaa\r\n猫.a","new_text":"changed"}`, "Updated src/a.go"},
		{"edit_file", `{"path":"src/b.go","old_text":"猫.a\n","new_text":""}`, "Updated src/b.go"},
		{"read_file", `{"path":"src/b.go"}`, ""},
		{"read_file", `{"path":"src/a.go"}`, "changed\nthird"},
		{"search", `{"query":"猫.a"}`, "No matches."},
	} {
		got, err := executeFileTool(context.Background(), w, tc.tool, tc.args)
		if err != nil || got != tc.want {
			t.Errorf("%s %s: got %q, %v; want %q", tc.tool, tc.args, got, err, tc.want)
		}
	}
}

func TestFileToolRejections(t *testing.T) {
	w := sampleFiles()
	initial := maps.Clone(w.files)
	reject := func(tool, args string) {
		t.Helper()
		message, err := executeFileTool(context.Background(), w, tool, args)
		if err == nil || message == "" || !maps.Equal(w.files, initial) {
			t.Fatalf("%s should reject %.120s without changing files: %.120s, %v", tool, args, message, err)
		}
	}
	for _, name := range []string{"../src/a.go", "/src/a.go", "src/../src/a.go", "src\\a.go", ".git/config", "src/missing.go"} {
		reject("list_files", fmt.Sprintf(`{"path":%q}`, name))
		reject("search", fmt.Sprintf(`{"path":%q,"query":"aaa"}`, name))
		reject("read_file", fmt.Sprintf(`{"path":%q}`, name))
		reject("edit_file", fmt.Sprintf(`{"path":%q,"old_text":"aaa","new_text":"x"}`, name))
	}
	for _, name := range []string{"go.mod", "src/a_test.go", "src2/helper.go", "src/testdata/input.go", "src/config.json"} {
		args, _ := json.Marshal(map[string]string{"path": name, "old_text": w.files[name], "new_text": "x"})
		reject("edit_file", string(args))
	}
	for _, args := range []string{
		`{"path":"src/a.go","old_text":"aaa"}`,
		`{"path":"src/a.go","old_text":"aaa","new_text":null}`,
		`{"path":"src/a.go","old_text":"aa","new_text":"x"}`,
		`{"path":"src/a.go","old_text":"","new_text":"x"}`,
		`{"path":"src/a.go","old_text":"missing","new_text":"x"}`,
		`{"path":"src/b.go","path":"src/a.go","old_text":"aaa","new_text":"x"}`,
		`{"path":"src/a.go","old_text":"aaa","new_text":"x","extra":true}`,
		`{"path":"src/a.go","old_text":"aaa","new_text":"\u0000"}`,
		`{"path":"src/a.go","old_text":"aaa","new_text":"` + strings.Repeat("x", maxFileSize) + `"}`,
	} {
		reject("edit_file", args)
	}
	for _, args := range []string{`{}`, `null`, `[]`, `{}{}`, `{"query":1}`, `{"query":"a\nb"}`, `{"query":"a","path":null}`} {
		reject("search", args)
	}
	for _, bounds := range []string{`"start_line":0`, `"start_line":2`, `"end_line":null`, `"start_line":2,"end_line":1`, `"start_line":1.5`} {
		reject("read_file", `{"path":"src/b.go",`+bounds+`}`)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := executeFileTool(ctx, w, "edit_file", `{"path":"src/a.go","old_text":"aaa","new_text":"x"}`)
	if !errors.Is(err, context.Canceled) || !maps.Equal(w.files, initial) {
		t.Fatalf("canceled edit changed files or lost cancellation: %v", err)
	}
}

func TestFileToolOutputLimits(t *testing.T) {
	w := sampleFiles()
	w.files["src/a.go"] = strings.Repeat("large line\n", 5000)
	out, err := executeFileTool(context.Background(), w, "search", `{"query":"large"}`)
	if err != nil || len(out) > maxToolOutput || !strings.Contains(out, "truncated") {
		t.Fatalf("search output length %d, %v", len(out), err)
	}
	if _, err := executeFileTool(context.Background(), w, "read_file", `{"path":"src/a.go"}`); err == nil {
		t.Fatal("large read returned success")
	}
	got, err := executeFileTool(context.Background(), w, "read_file", `{"path":"src/a.go","start_line":5000}`)
	if err != nil || got != "large line\n" {
		t.Fatalf("narrowed range: %q, %v", got, err)
	}
}

func TestHistoricalFileTools(t *testing.T) {
	if os.Getenv("REINS_TEST_HISTORY") != "1" {
		t.Skip("requires the pinned Git history")
	}
	tasks, err := loadTasks("testdata")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, spec := range tasks {
		t.Run(spec.ID, func(t *testing.T) {
			w, err := spec.workspace(ctx, "../..")
			if err != nil {
				t.Fatal(err)
			}
			name := spec.Package + "/" + spec.ReferenceFiles[0]
			original := w.files[name]
			marker := "// workspace probe\n"
			model := reins.Model{Name: "scripted", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
				last := req.Messages[len(req.Messages)-1]
				call := func(tool string, args map[string]any) (reins.Reply, error) {
					raw, err := json.Marshal(args)
					return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: tool, Name: tool, Arguments: raw}}}, err
				}
				if last.Result == nil {
					if last.Text != spec.Prompt || len(req.Tools) != 4 {
						t.Fatal("unexpected task or tools")
					}
					return call("list_files", map[string]any{})
				}
				r := last.Result
				if r.ErrorKind != "" {
					t.Fatalf("%s: %s", r.CallID, r.Content)
				}
				switch r.CallID {
				case "list_files":
					if !strings.Contains(r.Content, name) || strings.Contains(r.Content, "regression.patch") || strings.Contains(r.Content, ".git/") {
						t.Fatalf("unexpected files: %s", r.Content)
					}
					return call("read_file", map[string]any{"path": name, "end_line": 4})
				case "read_file":
					if r.Content == "" || !strings.HasPrefix(original, r.Content) {
						t.Fatal("expected the start of the historical source")
					}
					return call("edit_file", map[string]any{"path": name, "old_text": r.Content, "new_text": marker + r.Content})
				case "edit_file":
					return call("search", map[string]any{"query": "workspace probe", "path": spec.Package})
				default:
					return reins.Reply{Text: r.Content, FinishReason: reins.FinishStop}, nil
				}
			}}
			agent, err := reins.New(model, w.fileTools()...)
			if err != nil {
				t.Fatal(err)
			}
			result, err := agent.Run(ctx, spec.Prompt)
			if err != nil || result.Output != name+":1:// workspace probe" || result.Trace.Summary().ToolsStarted != 4 {
				t.Fatalf("file tool loop: %q, %v", result.Output, err)
			}
			dir, err := w.materialize(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			if string(read(t, filepath.Join(dir, name))) != marker+original {
				t.Fatal("export lost the edit")
			}
			fresh, err := spec.workspace(ctx, "../..")
			if err != nil || fresh.files[name] != original {
				t.Fatalf("edit leaked to another sample: %v", err)
			}
		})
	}
}
