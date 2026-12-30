package coding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/neobinary997/reins"
)

const maxToolOutput = 32 << 10

// tools binds the five tools to one run. A sandbox failure cancels the run
// with its cause, while code failures remain actionable tool results.
func (w *workspace) tools(publicTest string, abort context.CancelCauseFunc) []reins.Tool {
	return append(w.fileTools(), reins.Tool{
		Definition: reins.ToolDefinition{
			Name:        "run_tests",
			Description: "Run all public Go tests in " + w.pkg + " or one exact top-level test by name. No shell commands or patterns.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"test":{"type":"string","pattern":"^Test[A-Z0-9_][A-Za-z0-9_]*$","maxLength":256}},"additionalProperties":false}`),
		},
		Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			var test *string
			if arguments(raw, map[string]any{"test": &test}) != nil || test != nil && (len(*test) > 256 || !testName.MatchString(*test)) {
				return "Use {} for all public tests or provide one exact test name.", errors.New("invalid run_tests arguments")
			}
			var filter string
			if test != nil {
				filter = *test
			}
			report, err := w.publicTests(ctx, publicTest, filter)
			if err != nil {
				abort(err)
				return "Test environment unavailable.", err
			}
			w.progress.tested(filter, report.Outcome == "pass")
			if report.Outcome != "pass" {
				return report.Feedback, errors.New(report.Outcome)
			}
			return report.Feedback, nil
		},
	})
}

// fileTools belongs to one sample. The Reins loop invokes its tools serially.
func (w *workspace) fileTools() []reins.Tool {
	tool := func(name, description, schema string, run func(context.Context, json.RawMessage) (string, error)) reins.Tool {
		return reins.Tool{
			Definition: reins.ToolDefinition{Name: name, Description: description, Parameters: json.RawMessage(schema)},
			Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				out, err := run(ctx, raw)
				if err != nil {
					// Only controlled diagnostics are visible to the model.
					return err.Error(), err
				}
				return out, nil
			},
		}
	}
	return []reins.Tool{
		tool("list_files", "List project-relative file paths recursively under a directory (default .).",
			`{"type":"object","properties":{"path":{"type":"string"}},"additionalProperties":false}`, w.list),
		tool("search", "Find a case-sensitive literal on individual lines in a file or directory (default .). Returns path:line:text.",
			`{"type":"object","properties":{"query":{"type":"string","minLength":1},"path":{"type":"string"}},"required":["query"],"additionalProperties":false}`, w.search),
		tool("read_file", "Read exact text from a project-relative path. Optional one-based inclusive line range defaults to the whole file.",
			`{"type":"object","properties":{"path":{"type":"string"},"start_line":{"type":"integer","minimum":1},"end_line":{"type":"integer","minimum":1}},"required":["path"],"additionalProperties":false}`, w.readFile),
		tool("edit_file", "Replace exactly one occurrence of old_text with new_text (empty to delete). Only existing non-test Go files directly in "+w.pkg+" are editable.",
			`{"type":"object","properties":{"path":{"type":"string"},"old_text":{"type":"string","minLength":1},"new_text":{"type":"string"}},"required":["path","old_text","new_text"],"additionalProperties":false}`, w.editFile),
	}
}

// Keys must match exactly. Consuming each destination once also rejects
// duplicate keys, so an edit cannot silently target the last path supplied.
func arguments(raw json.RawMessage, fields map[string]any) error {
	invalid := errors.New("invalid arguments: use the declared fields and types")
	d := json.NewDecoder(bytes.NewReader(raw))
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return invalid
	}
	if opening, _ := d.Token(); opening != json.Delim('{') {
		return invalid
	}
	for d.More() {
		key, _ := d.Token()
		name := key.(string)
		var value json.RawMessage
		if fields[name] == nil || d.Decode(&value) != nil || string(value) == "null" || json.Unmarshal(value, fields[name]) != nil {
			return invalid
		}
		delete(fields, name)
	}
	return nil
}

func (w *workspace) paths(dir string) ([]string, error) {
	if dir != "." && !taskPath(dir) {
		return nil, errors.New("use a project-relative directory or .")
	}
	var names []string
	for name := range w.files {
		if dir == "." || strings.HasPrefix(name, dir+"/") {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, errors.New("directory not found")
	}
	sort.Strings(names)
	return names, nil
}

func (w *workspace) list(_ context.Context, raw json.RawMessage) (string, error) {
	dir := "."
	if err := arguments(raw, map[string]any{"path": &dir}); err != nil {
		return "", err
	}
	names, err := w.paths(dir)
	if err != nil {
		return "", err
	}
	out := strings.Join(names, "\n")
	if len(out) > maxToolOutput {
		return "", errors.New("too many files: specify a subdirectory")
	}
	return out, nil
}

func (w *workspace) search(ctx context.Context, raw json.RawMessage) (string, error) {
	scope, query := ".", ""
	if err := arguments(raw, map[string]any{"path": &scope, "query": &query}); err != nil {
		return "", err
	}
	if query == "" || strings.ContainsAny(query, "\r\n") {
		return "", errors.New("provide a non-empty single-line query")
	}
	names := []string{scope}
	if _, ok := w.files[scope]; !ok {
		var err error
		names, err = w.paths(scope)
		if err != nil {
			return "", err
		}
	}
	var out strings.Builder
	const truncated = "[results truncated: narrow the query or path]"
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		for i, line := range strings.Split(w.files[name], "\n") {
			if !strings.Contains(line, query) {
				continue
			}
			match := fmt.Sprintf("%s:%d:%s\n", name, i+1, strings.TrimSuffix(line, "\r"))
			if out.Len()+len(match)+len(truncated) > maxToolOutput {
				return out.String() + truncated, nil
			}
			out.WriteString(match)
		}
	}
	if out.Len() == 0 {
		return "No matches.", nil
	}
	return strings.TrimSuffix(out.String(), "\n"), nil
}

func (w *workspace) readFile(_ context.Context, raw json.RawMessage) (string, error) {
	var name string
	start, end := 1, math.MaxInt
	if err := arguments(raw, map[string]any{"path": &name, "start_line": &start, "end_line": &end}); err != nil {
		return "", err
	}
	text, ok := w.files[name]
	if !ok {
		return "", errors.New("file not found: use list_files for project-relative paths")
	}
	if start < 1 || end < start {
		return "", errors.New("expected 1 <= start_line <= end_line")
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if start > len(lines) && !(text == "" && start == 1) {
		return "", errors.New("start_line is past the end of the file")
	}
	selected := lines[start-1 : min(end, len(lines))]
	out := strings.Join(selected, "")
	if len(out) > maxToolOutput {
		return "", errors.New("range exceeds 32 KiB: request fewer lines")
	}
	w.progress.read(name, start, selected)
	return out, nil
}

func (w *workspace) editFile(ctx context.Context, raw json.RawMessage) (string, error) {
	var name, old string
	var replacement *string
	if err := arguments(raw, map[string]any{"path": &name, "old_text": &old, "new_text": &replacement}); err != nil {
		return "", err
	}
	src, ok := w.files[name]
	if !ok || !w.editable(name) {
		return "", errors.New("expected an existing non-test Go file in the target package")
	}
	if old == "" || replacement == nil || strings.ContainsRune(*replacement, 0) {
		return "", errors.New("provide non-empty old_text and a new_text string without NUL")
	}
	at := strings.Index(src, old)
	if at < 0 {
		return "", errors.New("old_text not found: read the current file and match whitespace exactly")
	}
	if at != strings.LastIndex(src, old) {
		return "", errors.New("old_text matches more than once: include more context")
	}
	if len(src)-len(old)+len(*replacement) > maxFileSize {
		return "", errors.New("edited file exceeds 1 MiB")
	}
	updated := src[:at] + *replacement + src[at+len(old):]
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if updated != src {
		w.files[name] = updated
		w.progress.edited(name)
	}
	return "Updated " + name, nil
}
