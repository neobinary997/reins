// Package repeat detects repeated tool operations in a single Reins run.
// It does not execute tools or retain a history between decisions.
package repeat

import (
	"github.com/neobinary997/reins/internal/loop"
	"github.com/neobinary997/reins/model"
)

// Result is one successful, completed tool call. Step is the one-based
// model decision within this run. Call IDs are unique only within a step.
type Result struct {
	Step    int
	Call    model.ToolCall
	Content string
}

// Fact contains application-defined comparison keys. Leave Operation empty
// to exclude a call and reset detection. Outcome identifies the information
// returned. A nonempty Progress must stay equal only while the application
// can confirm no relevant progress, e.g. the same workspace revision.
type Fact struct {
	Operation, Outcome, Progress string
}

// Signal describes a new repetition without carrying any comparison keys.
// Period is one for consecutive calls or two for an alternating pair.
// Count is the number of repetitions at the threshold. Without a progress
// marker, the signal is only a suspicion.
type Signal struct {
	Period, Count int
	Confirmed     bool
}

// Policy compares facts from a single run. Thresholds below two select
// the defaults of three consecutive calls and two alternating cycles.
type Policy struct {
	Consecutive, Cycles int
	// Classify must be deterministic for a given completed result. It can
	// be called again for earlier steps, including after a restart. A nil
	// classifier disables detection.
	Classify func(Result) Fact
}

// Detect reports a threshold first reached in the last completed batch,
// provided the repetition is still active at the end of that batch. Pass
// the full, unprepared messages of the current run, excluding prior turns.
// Malformed or incomplete histories produce no signal.
func (p Policy) Detect(messages []model.Message) (Signal, bool) {
	if p.Classify == nil || len(messages) == 0 || messages[len(messages)-1].Role != model.RoleTool || loop.ValidateHistory(messages) != nil {
		return Signal{}, false
	}
	if p.Consecutive < 2 {
		p.Consecutive = 3
	}
	if p.Cycles < 2 {
		p.Cycles = 2
	}
	// The classifier can retain the caller's slice through a closure.
	messages = loop.CloneMessages(messages)
	var seq sequence
	step := 0
	for i, m := range messages {
		if m.Role == model.RoleUser {
			seq = sequence{}
			continue
		}
		if m.Role != model.RoleAssistant {
			continue
		}
		step++
		seq.signal = Signal{}
		results := make(map[string]*model.ToolResult, len(m.Calls))
		for _, msg := range messages[i+1 : i+1+len(m.Calls)] {
			results[msg.Result.CallID] = msg.Result
		}
		for _, call := range m.Calls {
			r := results[call.ID]
			if r.Source != "tool" || r.ErrorKind != "" || r.InterruptedBy != "" {
				seq = sequence{}
				continue
			}
			seq.add(p, p.Classify(Result{Step: step, Call: call, Content: r.Content}))
		}
	}
	return seq.signal, seq.signal.Period != 0
}

type sequence struct {
	older, previous   Fact
	same, alternating int
	signal            Signal
}

func (s *sequence) add(p Policy, f Fact) {
	if f.Operation == "" {
		*s = sequence{}
		return
	}
	switch {
	case f == s.previous:
		s.same++
		s.alternating = 1
	case s.previous.Operation != "" && f.Operation != s.previous.Operation && f.Progress == s.previous.Progress:
		s.same = 1
		switch {
		case f == s.older:
			s.alternating++
		case s.alternating >= 2 && f.Operation == s.older.Operation:
			// A changed answer starts a fresh comparison, even if the
			// other half of the old pair is still identical.
			s.alternating = 1
		default:
			s.alternating = 2
		}
	default:
		s.same, s.alternating = 1, 1
	}
	s.older, s.previous = s.previous, f

	// Keep a crossing through more copies in this batch, but discard stale
	// advice if a later tool in the same batch breaks the repetition.
	switch {
	case s.same == p.Consecutive:
		s.signal = Signal{Period: 1, Count: p.Consecutive, Confirmed: f.Progress != ""}
	case s.alternating%2 == 0 && s.alternating/2 == p.Cycles:
		s.signal = Signal{Period: 2, Count: p.Cycles, Confirmed: f.Progress != ""}
	case s.same < p.Consecutive && s.alternating/2 < p.Cycles:
		s.signal = Signal{}
	}
}
