package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/neobinary997/reins"
)

// File access is restricted to two known files. Never join an arbitrary model path.
func (p project) tools(abort context.CancelCauseFunc) []reins.Tool {
	tool := func(name, description, schema string, run func(context.Context, string) (string, error)) reins.Tool {
		return reins.Tool{
			Definition: reins.ToolDefinition{Name: name, Description: description, Parameters: json.RawMessage(schema)},
			Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
				var args map[string]string
				if err := json.Unmarshal(raw, &args); err != nil || args == nil {
					return "Expected a JSON object with string values.", errors.New("invalid arguments")
				}
				key := map[string]string{"search": "query", "read_file": "path", "write_file": "content"}[name]
				if key != "" && (len(args) != 1 || args[key] == "") || key == "" && len(args) != 0 {
					return "Check the required arguments.", errors.New("invalid arguments")
				}
				return run(ctx, args[key])
			},
		}
	}
	read := func(name string) (string, error) {
		if name != "parser.go" && name != "parser_test.go" {
			return "Only parser.go and parser_test.go are readable.", errors.New("unknown file")
		}
		data, err := os.ReadFile(filepath.Join(p.dir, name))
		return string(data), err
	}
	return []reins.Tool{
		tool("search", "Find a literal substring in the Go sources.", `{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`, func(_ context.Context, q string) (string, error) {
			var matches []string
			for _, name := range []string{"parser.go", "parser_test.go"} {
				src, err := read(name)
				if err != nil {
					return "", err
				}
				for i, line := range strings.Split(src, "\n") {
					if strings.Contains(line, q) {
						matches = append(matches, fmt.Sprintf("%s:%d: %s", name, i+1, line))
					}
				}
			}
			return strings.Join(matches, "\n"), nil
		}),
		tool("read_file", "Read one Go source file.", `{"type":"object","properties":{"path":{"type":"string","enum":["parser.go","parser_test.go"]}},"required":["path"],"additionalProperties":false}`, func(_ context.Context, name string) (string, error) { return read(name) }),
		tool("write_file", "Replace parser.go with the complete Go source, without markdown.", `{"type":"object","properties":{"content":{"type":"string"}},"required":["content"],"additionalProperties":false}`, func(_ context.Context, source string) (string, error) {
			if len(source) > 16384 {
				return "Source too large.", errors.New("source exceeds 16 KiB")
			}
			if err := os.WriteFile(filepath.Join(p.dir, "parser.go"), []byte(source), 0644); err != nil {
				return "", err
			}
			return "Updated parser.go", nil
		}),
		tool("run_tests", "Run the public Go tests.", `{"type":"object","properties":{},"additionalProperties":false}`, func(ctx context.Context, _ string) (string, error) {
			out, err := p.test(ctx, false)
			if err != nil {
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				if kind := failureKind(out); kind != "" {
					return fmt.Sprintf("%s. %.3000s", kind, out), err
				}
				// An unavailable runner cannot be fixed by editing the candidate.
				if p.isolated {
					err = fmt.Errorf("Docker test environment unavailable: %w", err)
				}
				abort(err)
				return "", err
			}
			return "Tests passed.", nil
		}),
	}
}

// Retain Go 1.22's plain compiler diagnostics alongside newer JSON build events.
func failureKind(raw string) string {
	if strings.HasPrefix(raw, "# example.org/csvfix") {
		return "Build failed"
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	for {
		var event struct{ Action, Package, Test, FailedBuild string }
		if dec.Decode(&event) != nil {
			return ""
		}
		if event.Action == "build-fail" || event.FailedBuild != "" {
			return "Build failed"
		}
		if event.Package == "example.org/csvfix" && event.Action == "fail" {
			if event.Test == "" {
				return "Test process failed"
			}
			return "Tests failed"
		}
	}
}
