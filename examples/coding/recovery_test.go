package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/neobinary997/reins"
)

// Each sample owns one store. Only successful reads of parser.go that
// qualify for replacement can populate it, never arbitrary file paths.
type readSnapshots struct {
	conditional bool
	byRef       map[string]string
	restored    int
	bytes       int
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
	if s.conditional {
		prefix = "Archived previous content. Only if the task requires information from the previous version, retrieve with "
	}
	return prefix + `read_snapshot({"ref":"` + ref + `"})`
}

func (s *readSnapshots) tool() reins.Tool {
	return reins.Tool{
		Definition: reins.ToolDefinition{
			Name:        "read_snapshot",
			Description: "Retrieve the original file content from an archived read, before the file was overwritten. Use the exact ref from that read.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"}},"required":["ref"],"additionalProperties":false}`),
		},
		Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			var args map[string]string
			if json.Unmarshal(raw, &args) != nil || len(args) != 1 || args["ref"] == "" {
				return "Provide one snapshot ref.", errors.New("invalid snapshot arguments")
			}
			body, ok := s.byRef[args["ref"]]
			if !ok {
				return "Snapshot unavailable. Use the exact ref from an archived read.", errors.New("unknown snapshot")
			}
			s.restored++
			s.bytes += len(body)
			return body, nil
		},
	}
}
