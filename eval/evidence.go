package eval

import (
	"fmt"
	"strings"

	"github.com/neobinary997/reins/trace"
)

// Evidence is an application-provided observation for a run. RecordID can
// narrow its scope to a step, model call, attempt or tool call.
type Evidence struct {
	RunID    string
	RecordID string
	Name     string
	Content  trace.Content
}

// CompleteText returns inline content only when it is complete. A known empty
// string is distinct from missing, redacted or externally stored text.
func CompleteText(c trace.Content) (string, bool) {
	if c.State != trace.Complete || c.Ref != "" {
		return "", false
	}
	return c.Text, true
}

// EvidenceText looks up complete inline evidence at exactly the requested
// scope. Use an empty recordID for run-wide evidence.
func (in Input) EvidenceText(name, recordID string) (string, bool) {
	for _, e := range in.Evidence {
		if e.RunID == in.Trace.ID && e.Name == name && e.RecordID == recordID {
			return CompleteText(e.Content)
		}
	}
	return "", false
}

func (in Input) validateEvidence() error {
	if len(in.Evidence) == 0 {
		return nil
	}
	ids := make(map[string]bool)
	for _, step := range in.Trace.Steps {
		ids[step.ID] = true
		ids[step.ModelCall.ID] = true
		for _, attempt := range step.ModelCall.Attempts {
			ids[attempt.ID] = true
		}
		for _, tool := range step.ToolCalls {
			ids[tool.ID] = true
		}
	}
	type key struct{ name, recordID string }
	seen := make(map[key]bool, len(in.Evidence))
	for i, e := range in.Evidence {
		if e.RunID != in.Trace.ID || (e.RecordID != "" && !ids[e.RecordID]) {
			return fmt.Errorf("%w: evidence %d does not match this run or record", ErrInvalidInput, i)
		}
		k := key{e.Name, e.RecordID}
		if strings.TrimSpace(e.Name) == "" || seen[k] {
			return fmt.Errorf("%w: evidence %d needs a unique name within its scope", ErrInvalidInput, i)
		}
		seen[k] = true
	}
	return nil
}
