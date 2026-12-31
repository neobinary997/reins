package repeat_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/repeat"
)

// This lookup service returns a revision and an opaque answer. The application
// chooses which queries can be compared and what counts as new information.
func classify(r repeat.Result) repeat.Fact {
	if r.Call.Name != "lookup" {
		return repeat.Fact{}
	}
	var key string
	if json.Unmarshal(r.Call.Arguments, &key) != nil {
		return repeat.Fact{}
	}
	return repeat.Fact{Operation: key, Outcome: r.Content, Progress: "catalog-1"}
}

func ExamplePolicy_Detect() {
	p := repeat.Policy{Classify: classify}
	messages := queries("ABAB")
	s, ok := p.Detect(messages)
	fmt.Println(ok, s.Period, s.Count, s.Confirmed)
	_, again := p.Detect(append(messages, queries("A")[1:]...))
	fmt.Println(again)
	// Output:
	// true 2 2 true
	// false
}

func queries(keys string) []reins.Message {
	m := []reins.Message{{Role: reins.RoleUser, Text: "check catalog"}}
	for _, key := range keys {
		m = append(m, batch(string(key))...)
	}
	return m
}

func batch(keys string) []reins.Message {
	m := []reins.Message{{Role: reins.RoleAssistant}}
	for i, key := range keys {
		args, _ := json.Marshal(string(key))
		id := fmt.Sprint(i)
		m[0].Calls = append(m[0].Calls, reins.ToolCall{ID: id, Name: "lookup", Arguments: args})
		m = append(m, reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{Source: "tool", CallID: id, Content: "answer " + string(key)}})
	}
	return m
}

func TestDetect(t *testing.T) {
	for _, tc := range []struct {
		keys                           string
		singles, cycles, period, count int
	}{
		{"AA", 0, 0, 0, 0}, {"AAA", 0, 0, 1, 3}, {"AAAA", 0, 0, 0, 0}, {"AAAAAA", 0, 0, 0, 0},
		{"AAAB", 0, 0, 0, 0}, {"AAABAAA", 0, 0, 1, 3}, {"ABAC", 0, 0, 0, 0}, {"ABAB", 0, 0, 2, 2}, {"ABABA", 0, 0, 0, 0}, {"ABABAB", 0, 0, 0, 0},
		{"ABAABAB", 0, 0, 2, 2}, {"ABAB", 0, 3, 0, 0}, {"ABABAB", 0, 3, 2, 3}, {"AAA", 4, 0, 0, 0}, {"AAAA", 4, 0, 1, 4}, {"AA", 2, 0, 1, 2},
	} {
		p := repeat.Policy{Consecutive: tc.singles, Cycles: tc.cycles, Classify: classify}
		got, ok := p.Detect(queries(tc.keys))
		if ok != (tc.period > 0) || got.Period != tc.period || got.Count != tc.count || got.Confirmed != ok {
			t.Errorf("%+v: %+v %v", tc, got, ok)
		}
	}
}

func TestDetectBoundaries(t *testing.T) {
	for _, tc := range []string{"new version", "different result", "retry", "untrusted", "interrupted", "poll", "steering", "missing result", "invalid ID", "new information"} {
		t.Run(tc, func(t *testing.T) {
			m := queries("AAA")
			p := repeat.Policy{Classify: classify}
			switch tc {
			case "new version":
				p.Classify = func(r repeat.Result) repeat.Fact {
					f := classify(r)
					if r.Step == 3 {
						f.Progress = "catalog-2"
					}
					return f
				}
			case "different result":
				m[6].Result.Content = "changed"
			case "retry":
				m[4].Result.ErrorKind = "tool_error"
			case "untrusted":
				m[4].Result.Source = "loop"
			case "interrupted":
				m[4].Result.InterruptedBy = "context_canceled"
			case "poll":
				m[3].Calls[0].Name = "poll"
			case "steering":
				m = append(queries("AA"), queries("A")...)
			case "missing result":
				m = m[:len(m)-1]
			case "invalid ID":
				m[4].Result.CallID = "other"
			case "new information":
				m = queries("ABAB")
				m[6].Result.Content = "new"
			}
			if s, ok := p.Detect(m); ok {
				t.Fatalf("unexpected %+v", s)
			}
		})
	}
	p := repeat.Policy{Classify: func(r repeat.Result) repeat.Fact { return repeat.Fact{Operation: "query", Outcome: r.Content} }}
	if s, ok := p.Detect(queries("AAA")); !ok || s.Confirmed {
		t.Fatalf("missing progress evidence: %+v", s)
	}
	if _, ok := (repeat.Policy{}).Detect(queries("AAA")); ok {
		t.Fatal("zero policy compared calls")
	}
}

func TestDetectBatch(t *testing.T) {
	p := repeat.Policy{Classify: classify}
	for _, tc := range []struct {
		prior, last string
		want        bool
	}{
		{"AA", "AA", true}, {"AAA", "AA", false}, {"AA", "AB", false}, {"AB", "ABA", true}, {"ABAB", "AB", false}, {"AA", "ABBB", true},
	} {
		m := append(queries(tc.prior), batch(tc.last)...)
		if _, ok := p.Detect(m); ok != tc.want {
			t.Errorf("%s / %s: %v", tc.prior, tc.last, ok)
		}
	}
	m := append(queries("AB"), batch("AB")...)
	m[6], m[7] = m[7], m[6]
	var steps []int
	p.Classify = func(r repeat.Result) repeat.Fact {
		steps = append(steps, r.Step)
		f := classify(r)
		r.Call.Arguments[0] = '!'
		return f
	}
	if s, ok := p.Detect(m); !ok || s.Period != 2 || !reflect.DeepEqual(steps, []int{1, 2, 3, 3}) || string(m[5].Calls[0].Arguments) != `"A"` {
		t.Fatalf("ordered pairs: %+v %v", s, steps)
	}
}

func TestDetectChangedAnswerStartsNewCycle(t *testing.T) {
	m := queries("ABABAB")
	m[2].Result.Content = "old"
	p := repeat.Policy{Classify: classify}
	if _, ok := p.Detect(m[:11]); ok {
		t.Fatal("paired a pre-change query with a new answer")
	}
	if s, ok := p.Detect(m); !ok || s.Period != 2 {
		t.Fatal("missed two complete cycles after the change")
	}
}

func TestDetectRetainedInput(t *testing.T) {
	m := queries("AAA")
	p := repeat.Policy{Classify: func(r repeat.Result) repeat.Fact {
		if r.Step == 1 {
			m[3].Calls[0].Arguments[1] = 'B'
			m[4].Result = nil
		}
		return classify(r)
	}}
	if signal, ok := p.Detect(m); !ok || !signal.Confirmed {
		t.Fatalf("callback changed the measured sequence: %+v", signal)
	}
}
