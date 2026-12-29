package eval

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neobinary997/reins/trace"
)

// Experiment is one batch of runs of a versioned agent configuration.
// ID identifies the batch. Variant identifies the configuration. SuiteRevision
// identifies the fixed inputs, environment, budgets and evaluation rules.
type Experiment struct {
	ID            string
	Variant       string
	SuiteRevision string
	Cases         []CaseSpec
	// Reports may omit planned cases. Each case can have at most one report.
	Reports []Report
}

// CaseSpec declares a planned case and the nonempty set of checks it must pass.
// Checks not listed in Required are diagnostic only.
type CaseSpec struct {
	ID       string
	Required []string
}

// Outcomes validates an experiment and returns one conclusion per planned
// case under the same rules as Compare. Missing reports yield CaseUnknown.
func (e Experiment) Outcomes() (map[string]Outcome, error) {
	plan, err := indexExperiment(e, make(map[string]bool))
	if err != nil {
		return nil, err
	}
	out := make(map[string]Outcome, len(plan))
	for id, c := range plan {
		out[id] = c.result.Outcome
	}
	return out, nil
}

// Comparison pairs planned cases and checks by name in ascending order.
// It contains no verdict reasons, error text or task content.
type Comparison struct {
	BaselineID       string
	CandidateID      string
	BaselineVariant  string
	CandidateVariant string
	SuiteRevision    string
	Cases            []CaseComparison
	Totals           Totals
	Metrics          Metrics
}

// CaseComparison relates one planned task to the evidence on both sides.
type CaseComparison struct {
	CaseID    string
	Change    Change
	Baseline  CaseResult
	Candidate CaseResult
	Checks    []CheckComparison
}

// Change describes the transition from baseline to candidate.
type Change string

const (
	Improved     Change = "improved"
	Regressed    Change = "regressed"
	BothPassed   Change = "both_passed"
	BothFailed   Change = "both_failed"
	Inconclusive Change = "inconclusive"
)

// CaseResult has an empty RunID and a nil Summary when no report was supplied.
type CaseResult struct {
	RunID   string
	Outcome Outcome
	Summary *trace.Summary
}

// Outcome is the task conclusion under the declared required checks.
type Outcome string

const (
	CasePassed  Outcome = "pass"
	CaseFailed  Outcome = "fail"
	CaseUnknown Outcome = "unknown"
)

// CheckComparison aligns a required or observed check across both experiments.
type CheckComparison struct {
	Name      string
	Required  bool
	Baseline  CheckState
	Candidate CheckState
}

// CheckState includes check verdicts and reasons a verdict is unavailable.
type CheckState string

const (
	CheckPassed               CheckState = CheckState(Pass)
	CheckFailed               CheckState = CheckState(Fail)
	CheckInsufficientEvidence CheckState = CheckState(InsufficientEvidence)
	CheckErrored              CheckState = "check_error"
	MissingCheck              CheckState = "missing_check"
	MissingReport             CheckState = "missing_report"
)

// Compare compares saved reports without running checks or resolving references.
// Experiments must have distinct IDs, disjoint run IDs, and the same suite
// revision, planned cases and required checks. Invalid input returns an empty
// comparison and an error wrapping ErrInvalidInput. Missing reports are allowed.
func Compare(baseline, candidate Experiment) (Comparison, error) {
	if baseline.ID == candidate.ID {
		return Comparison{}, fmt.Errorf("%w: experiment IDs must differ", ErrInvalidInput)
	}
	if baseline.SuiteRevision != candidate.SuiteRevision {
		return Comparison{}, fmt.Errorf("%w: suite revisions differ", ErrInvalidInput)
	}
	runs := make(map[string]bool)
	left, err := indexExperiment(baseline, runs)
	if err != nil {
		return Comparison{}, fmt.Errorf("baseline: %w", err)
	}
	right, err := indexExperiment(candidate, runs)
	if err != nil {
		return Comparison{}, fmt.Errorf("candidate: %w", err)
	}
	if len(left) != len(right) {
		return Comparison{}, fmt.Errorf("%w: case plans differ", ErrInvalidInput)
	}
	diff := Comparison{
		BaselineID: baseline.ID, CandidateID: candidate.ID,
		BaselineVariant: baseline.Variant, CandidateVariant: candidate.Variant,
		SuiteRevision: baseline.SuiteRevision,
		Cases:         make([]CaseComparison, 0, len(left)),
	}
	for _, id := range sortedNames(left) {
		a, b := left[id], right[id]
		if b == nil || !maps.Equal(a.required, b.required) {
			return Comparison{}, fmt.Errorf("%w: case plans differ for %q", ErrInvalidInput, id)
		}
		diff.Cases = append(diff.Cases, compareCase(id, a, b))
	}
	diff.Totals, diff.Metrics = Summarize(diff.Cases)
	return diff, nil
}

type plannedCase struct {
	required map[string]bool
	checks   map[string]CheckState
	result   CaseResult
}

func indexExperiment(e Experiment, runs map[string]bool) (map[string]*plannedCase, error) {
	if strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.Variant) == "" || strings.TrimSpace(e.SuiteRevision) == "" || len(e.Cases) == 0 {
		return nil, fmt.Errorf("%w: expected experiment ID, variant, suite revision and cases", ErrInvalidInput)
	}
	plan := make(map[string]*plannedCase, len(e.Cases))
	for i, spec := range e.Cases {
		if strings.TrimSpace(spec.ID) == "" || plan[spec.ID] != nil || len(spec.Required) == 0 {
			return nil, fmt.Errorf("%w: case %d needs a unique ID and required checks", ErrInvalidInput, i)
		}
		required := make(map[string]bool, len(spec.Required))
		for _, name := range spec.Required {
			if strings.TrimSpace(name) == "" || required[name] {
				return nil, fmt.Errorf("%w: invalid or duplicate required check in case %d", ErrInvalidInput, i)
			}
			required[name] = true
		}
		plan[spec.ID] = &plannedCase{required: required, result: CaseResult{Outcome: CaseUnknown}}
	}
	for i, report := range e.Reports {
		c := plan[report.CaseID]
		if c == nil || c.checks != nil {
			return nil, fmt.Errorf("%w: report %d has an unplanned or duplicate case", ErrInvalidInput, i)
		}
		if strings.TrimSpace(report.RunID) == "" || runs[report.RunID] {
			return nil, fmt.Errorf("%w: report %d needs a unique run ID", ErrInvalidInput, i)
		}
		runs[report.RunID] = true
		if err := c.load(report); err != nil {
			return nil, fmt.Errorf("report %d: %w", i, err)
		}
	}
	return plan, nil
}

func (c *plannedCase) load(r Report) error {
	s := r.Summary
	if s.Steps < 0 || s.ModelCalls < 0 || s.Attempts < 0 || s.ToolCalls < 0 || s.ToolsStarted < 0 ||
		s.Duration < 0 || s.Usage.InputTokens < 0 || s.Usage.OutputTokens < 0 {
		return fmt.Errorf("%w: negative count or duration", ErrInvalidInput)
	}
	c.checks = make(map[string]CheckState, len(r.Results)+len(r.Errors))
	for _, result := range r.Results {
		if err := result.Verdict.validate(); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		if err := c.record(result.Name, CheckState(result.Status)); err != nil {
			return err
		}
	}
	for _, failure := range r.Errors {
		// Only the name survives a report's JSON round trip.
		if err := c.record(failure.Name, CheckErrored); err != nil {
			return err
		}
	}
	c.result = CaseResult{RunID: r.RunID, Outcome: c.outcome(), Summary: &s}
	return nil
}

func (c *plannedCase) record(name string, state CheckState) error {
	if strings.TrimSpace(name) == "" || c.checks[name] != "" {
		return fmt.Errorf("%w: missing or duplicate check name", ErrInvalidInput)
	}
	c.checks[name] = state
	return nil
}

func (c *plannedCase) outcome() Outcome {
	outcome := CasePassed
	for name := range c.required {
		switch c.checks[name] {
		case CheckFailed:
			return CaseFailed
		case CheckPassed:
		default:
			outcome = CaseUnknown
		}
	}
	return outcome
}

func (c *plannedCase) state(name string) CheckState {
	if c.checks == nil {
		return MissingReport
	}
	if state, ok := c.checks[name]; ok {
		return state
	}
	return MissingCheck
}

func compareCase(id string, a, b *plannedCase) CaseComparison {
	row := CaseComparison{CaseID: id, Baseline: a.result, Candidate: b.result}
	switch {
	case a.result.Outcome == CaseUnknown || b.result.Outcome == CaseUnknown:
		row.Change = Inconclusive
	case a.result.Outcome == CasePassed && b.result.Outcome == CasePassed:
		row.Change = BothPassed
	case a.result.Outcome == CaseFailed && b.result.Outcome == CaseFailed:
		row.Change = BothFailed
	case a.result.Outcome == CasePassed:
		row.Change = Regressed
	default:
		row.Change = Improved
	}

	names := maps.Clone(a.required)
	for name := range a.checks {
		names[name] = true
	}
	for name := range b.checks {
		names[name] = true
	}
	for _, name := range sortedNames(names) {
		row.Checks = append(row.Checks, CheckComparison{
			Name: name, Required: a.required[name], Baseline: a.state(name), Candidate: b.state(name),
		})
	}
	return row
}

func sortedNames[T any](items map[string]T) []string {
	names := make([]string, 0, len(items))
	for name := range items {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
