package coding

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

// Preserve the command's observations for replay. A missing exit code
// cannot be treated as a successful exit.
type testObservation struct {
	Exit *int   `json:"exit"`
	Raw  string `json:"stdout"`
}

func testEvidence(runID, name string, report testReport) (eval.Evidence, error) {
	data, err := json.Marshal(testObservation{Exit: &report.Exit, Raw: string(report.Raw)})
	if err != nil {
		return eval.Evidence{}, err
	}
	return eval.Evidence{
		RunID: runID, Name: name,
		Content: trace.Content{State: trace.Complete, Text: string(data)},
	}, nil
}

func codingChecks(spec task) []eval.Check {
	pkg := "github.com/neobinary997/reins/" + spec.Package
	return []eval.Check{
		{Name: "completed", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
			if in.Trace.StopReason == "token_limit" || in.Trace.StopReason == trace.ContextCanceled && in.Trace.Metadata["codingbench.stop"] == "token_limit" {
				return eval.Verdict{Status: eval.Fail, Reason: "run token limit reached"}, nil
			}
			switch in.Trace.StopReason {
			case trace.Completed:
				return eval.Verdict{Status: eval.Pass, Reason: "agent completed"}, nil
			case trace.StepLimit:
				return eval.Verdict{Status: eval.Fail, Reason: "step limit reached"}, nil
			default:
				return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "agent did not finish normally"}, nil
			}
		}},
		testCheck("public_tests", pkg, spec.PublicTest),
		testCheck("acceptance_tests", pkg, spec.AcceptanceTest),
	}
}

func testCheck(name, pkg, required string) eval.Check {
	return eval.Check{Name: name, Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
		text, ok := in.EvidenceText(name, "")
		if !ok {
			return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "missing test report"}, nil
		}
		var observed testObservation
		if err := json.Unmarshal([]byte(text), &observed); err != nil || observed.Exit == nil {
			return eval.Verdict{}, errors.New("invalid test evidence")
		}
		report, err := parseTestReport([]byte(observed.Raw), *observed.Exit, pkg, required)
		if err != nil {
			return eval.Verdict{}, err
		}
		switch report.Outcome {
		case "pass":
			return eval.Verdict{Status: eval.Pass, Reason: "tests passed"}, nil
		case "fail", "build_failed":
			return eval.Verdict{Status: eval.Fail, Reason: report.Outcome}, nil
		case "not_run":
			return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "required test did not run"}, nil
		default:
			return eval.Verdict{}, errors.New("unknown test outcome")
		}
	}}
}
