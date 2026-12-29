package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/neobinary997/reins"
)

// Each sample owns one store. Only successful reads of parser.go that
// qualify for replacement can populate it, never arbitrary file paths.
type readSnapshots struct {
	conditional bool
	partial     bool
	byRef       map[string]string
	restored    int
	bytes       int
	keywords    int
	ranges      int
	misses      int
}

func (s *readSnapshots) compress(messages []reins.Message) int {
	return replaceReads(messages, func(body string) string {
		if s.byRef == nil {
			s.byRef = make(map[string]string)
		}
		// Each Generate sees the full history again. Reuse the same reference.
		for ref, saved := range s.byRef {
			if saved == body {
				return s.marker(ref)
			}
		}
		ref := fmt.Sprintf("parser.go@v%d", len(s.byRef)+1)
		s.byRef[ref] = body
		return s.marker(ref)
	})
}

func (s *readSnapshots) marker(ref string) string {
	prefix := "Archived previous content. Retrieve with "
	if s.conditional || s.partial {
		prefix = "Archived previous content. Only if the task requires information from the previous version, retrieve with "
	}
	if s.partial {
		return prefix + "read_snapshot using ref " + ref + " and a keyword or line range."
	}
	return prefix + `read_snapshot({"ref":"` + ref + `"})`
}

// Select complete original lines, including their line endings. No implicit
// whole-file fallback on an invalid selector or an unsuccessful search.
func (s *readSnapshots) selectLines(body string, args map[string]json.RawMessage) (string, error) {
	lines := strings.SplitAfter(body, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if raw, ok := args["keyword"]; ok {
		var keyword string
		if len(args) != 1 || json.Unmarshal(raw, &keyword) != nil ||
			strings.TrimSpace(keyword) == "" || strings.ContainsAny(keyword, "\r\n") {
			return "", errors.New("provide a nonblank literal keyword without a line range")
		}
		var matches strings.Builder
		for _, line := range lines {
			if strings.Contains(line, keyword) {
				matches.WriteString(line)
			}
		}
		if matches.Len() == 0 {
			s.misses++
			return "", nil
		}
		s.keywords++
		return matches.String(), nil
	}
	var start, end int
	if json.Unmarshal(args["start_line"], &start) != nil || start < 1 || start > len(lines) {
		return "", errors.New("provide a keyword or a valid 1-based start_line")
	}
	if raw, ok := args["end_line"]; ok {
		if len(args) != 2 || json.Unmarshal(raw, &end) != nil || end < start {
			return "", errors.New("provide only start_line and an inclusive end_line at or after it")
		}
	} else if len(args) == 1 {
		end = start
	} else {
		return "", errors.New("unexpected line range arguments")
	}
	s.ranges++
	return strings.Join(lines[start-1:min(end, len(lines))], ""), nil
}

func (s *readSnapshots) tool() reins.Tool {
	definition := reins.ToolDefinition{
		Name:        "read_snapshot",
		Description: "Retrieve the original file content from an archived read, before the file was overwritten. Use the exact ref from that read.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"}},"required":["ref"],"additionalProperties":false}`),
	}
	if s.partial {
		definition.Description = "Retrieve selected lines from an archived read before the file was overwritten. Use the exact ref and either a case-sensitive literal keyword (all matching lines) or a 1-based start_line with optional inclusive end_line (default: one line)."
		definition.Parameters = json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"keyword":{"type":"string","minLength":1},"start_line":{"type":"integer","minimum":1},"end_line":{"type":"integer","minimum":1}},"required":["ref"],"additionalProperties":false}`)
	}
	return reins.Tool{
		Definition: definition,
		Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			var args map[string]json.RawMessage
			var ref string
			if json.Unmarshal(raw, &args) != nil || json.Unmarshal(args["ref"], &ref) != nil || ref == "" || (!s.partial && len(args) != 1) {
				return "Provide one snapshot ref.", errors.New("invalid snapshot arguments")
			}
			body, ok := s.byRef[ref]
			if !ok {
				return "Snapshot unavailable. Use the exact ref from an archived read.", errors.New("unknown snapshot")
			}
			if s.partial {
				delete(args, "ref")
				var err error
				body, err = s.selectLines(body, args)
				if err != nil {
					return err.Error(), err
				}
				if body == "" {
					return "No matching lines.", nil
				}
			}
			s.restored++
			s.bytes += len(body)
			return body, nil
		},
	}
}
