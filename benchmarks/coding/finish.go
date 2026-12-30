package coding

import (
	"context"
	"fmt"

	"github.com/neobinary997/reins"
)

// This state describes the current files, unlike the first pass in diagnostics.
type verificationState uint8

const (
	unverified verificationState = iota
	focusedPassed
	packagePassed
	needsRetest
)

func (p *sampleProgress) withFinishHints(m reins.Model, maxSteps int) reins.Model {
	generate := m.Generate
	if generate == nil {
		return m
	}
	m.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) {
		req.System += "\n\n" + p.finishHint(maxSteps-p.step+1)
		return generate(ctx, req)
	}
	return m
}

func (p *sampleProgress) finishHint(remaining int) string {
	var status string
	switch {
	case p.counts.WorkspaceVersion == 0:
		status = "No files have changed. Any tests so far cover only the original code."
	case p.verification == packagePassed:
		status = "The current changes passed the full package's public tests."
	case p.verification == focusedPassed:
		status = "A selected test passed. The full package still needs verification."
	case p.verification == needsRetest:
		status = "A public test run did not pass. Full package verification is still needed."
	default:
		status = "The current changes have not been tested."
	}

	if remaining == 1 {
		return status + " This is your last decision. A tool call leaves no further turn to answer. Reply now with the actual progress and anything still unverified."
	}
	hint := fmt.Sprintf("You have %d decisions left, including this one. %s ", remaining, status)
	switch {
	case p.counts.WorkspaceVersion == 0:
		return hint + "After editing, run the full public tests with run_tests {}."
	case p.verification == packagePassed:
		return hint + "Summarize the changes and test results now unless you have a specific unresolved issue to investigate."
	default:
		return hint + "Check any failures and run the full public tests with run_tests {}."
	}
}
