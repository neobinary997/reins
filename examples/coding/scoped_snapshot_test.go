package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"unicode/utf8"

	"github.com/neobinary997/reins"
)

// The application gives each authorized session its own store and tool.
// Only trusted, original turns may be passed to save.
type snapshotStore struct {
	mu       sync.Mutex
	maxBytes int
	refs     map[snapshotSource]string
	saved    map[string]savedRead
}

type snapshotSource struct {
	runID string
	index int
}

type savedRead struct {
	callID string
	body   string
}

func newSnapshotStore(maxBytes int) *snapshotStore {
	return &snapshotStore{maxBytes: maxBytes, refs: make(map[snapshotSource]string), saved: make(map[string]savedRead)}
}

var errSnapshotUnavailable = errors.New("snapshot unavailable")

// Decode exactly one object and reject duplicate keys before any lookup.
func snapshotFields(raw json.RawMessage) (map[string]json.RawMessage, error) {
	invalid := errors.New("invalid snapshot arguments")
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, invalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if opening, _ := d.Token(); opening != json.Delim('{') {
		return nil, invalid
	}
	fields := make(map[string]json.RawMessage)
	for d.More() {
		key, _ := d.Token()
		name := key.(string)
		var value json.RawMessage
		if fields[name] != nil || d.Decode(&value) != nil || string(value) == "null" {
			return nil, invalid
		}
		fields[name] = value
	}
	return fields, nil
}

func (s *snapshotStore) save(turn reins.Turn, index int) (string, error) {
	m := turn.Messages
	if turn.RunID == "" || !utf8.ValidString(turn.RunID) || index < 1 || index >= len(m) ||
		m[0].Role != reins.RoleUser || m[index].Role != reins.RoleTool || !successfulResult(m[index].Result) {
		return "", errSnapshotUnavailable
	}
	result := m[index].Result
	start := index - 1
	for m[start].Role == reins.RoleTool {
		start--
	}
	if m[start].Role != reins.RoleAssistant || result.CallID == "" {
		return "", errSnapshotUnavailable
	}
	// Session.History supplies validated turns. Verify the specific source
	// batch again without treating an ID from a different batch as a match.
	pending := make(map[string]bool)
	for _, call := range m[start].Calls {
		if call.ID == "" || pending[call.ID] {
			return "", errSnapshotUnavailable
		}
		pending[call.ID] = true
		if call.ID != result.CallID {
			continue
		}
		fields, err := snapshotFields(call.Arguments)
		var path string
		if call.Name != "read_file" || err != nil || len(fields) != 1 || json.Unmarshal(fields["path"], &path) != nil || path != "parser.go" {
			return "", errSnapshotUnavailable
		}
	}
	for i := start + 1; i < len(m) && m[i].Role == reins.RoleTool; i++ {
		if m[i].Result == nil || !pending[m[i].Result.CallID] {
			return "", errSnapshotUnavailable
		}
		delete(pending, m[i].Result.CallID)
	}
	if len(pending) != 0 {
		return "", errSnapshotUnavailable
	}
	source := snapshotSource{turn.RunID, index}
	read := savedRead{result.CallID, result.Content}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ref, ok := s.refs[source]; ok {
		if previous, active := s.saved[ref]; !active || previous != read {
			return "", errSnapshotUnavailable
		}
		return ref, nil
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	ref := hex.EncodeToString(token[:])
	if _, exists := s.saved[ref]; exists {
		return "", errSnapshotUnavailable
	}
	s.refs[source], s.saved[ref] = ref, read
	return ref, nil
}

// Retain the source binding so later preparations cannot revive a revoked read.
func (s *snapshotStore) revoke(ref string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.saved[ref]; ok {
		s.saved[ref] = savedRead{}
	}
}

// Models see the result text, not the Go error. Do not reveal whether
// a missing reference was revoked, expired or issued to another session.
func (s *snapshotStore) failure(hint string, err error) (string, error) {
	if len(hint) > s.maxBytes {
		return "", err
	}
	return hint, err
}

func (s *snapshotStore) tool() reins.Tool {
	def := (&readSnapshots{partial: true}).tool().Definition
	def.Description = "Read an archived result using its exact ref. Omit selectors for the whole result, or select complete lines by keyword or a 1-based inclusive range."
	return reins.Tool{Definition: def, Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		args, err := snapshotFields(raw)
		var ref string
		if err != nil || json.Unmarshal(args["ref"], &ref) != nil || ref == "" {
			return "", errors.New("invalid snapshot arguments")
		}
		delete(args, "ref")
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return "", err
		}
		read, ok := s.saved[ref]
		if !ok || read.callID == "" {
			return s.failure("Snapshot unavailable.", errSnapshotUnavailable)
		}
		body := read.body
		if len(args) > 0 {
			body, err = (&readSnapshots{}).selectLines(body, args)
			if err != nil {
				return "", err
			}
		}
		if len(body) > s.maxBytes {
			return s.failure("Snapshot too large. Request fewer lines or a more specific keyword.", errors.New("snapshot exceeds return limit"))
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return body, nil
	}}
}
