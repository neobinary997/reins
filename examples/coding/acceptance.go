package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

const task = "Fix ParseLine so quoted CSV commas and escaped quotes work. Preserve the existing API and documented behavior, including empty input."

type archive struct {
	Input  eval.Input
	Report eval.Report
	Source string
}

// Only the two independent test verdicts determine the expected CSV outcome.
func matchesAcceptance(report eval.Report, wantCompatibility eval.Status) bool {
	var csv, compatibility bool
	for _, result := range report.Results {
		switch result.Name {
		case "TestCSV":
			csv = result.Status == eval.Pass
		case "TestCompatibility":
			compatibility = result.Status == wantCompatibility
		}
	}
	return csv && compatibility
}

func evaluate(ctx context.Context, in eval.Input) (eval.Report, error) {
	check := func(name string) eval.Check {
		return eval.Check{Name: name, Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
			raw, ok := in.EvidenceText("go-test", "")
			if !ok {
				return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "missing independent test report"}, nil
			}
			results, err := verdicts(raw)
			if err != nil {
				return eval.Verdict{}, err
			}
			return eval.Verdict{Status: eval.Status(results[name]), Reason: name + " " + results[name]}, nil
		}}
	}
	return eval.Evaluate(ctx, in, check("TestCSV"), check("TestCompatibility"), eval.Check{
		Name: "first_model_call", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
			if len(in.Trace.Steps) == 0 || in.Trace.Steps[0].Number != 1 {
				return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first step unavailable"}, nil
			}
			call := in.Trace.Steps[0].ModelCall
			attempts := call.Attempts
			if len(attempts) == 0 || attempts[0].Number != 1 {
				return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first attempt unavailable"}, nil
			}
			first := attempts[0]
			if first.Status == trace.Succeeded {
				return eval.Verdict{Status: eval.Pass, Reason: "first request succeeded"}, nil
			}
			if first.ErrorKind == "timeout" {
				if len(attempts) == 1 && (call.Status == trace.Failed || call.Status == trace.Canceled) {
					return eval.Verdict{Status: eval.Fail, Reason: "timeout without recovery"}, nil
				}
				if len(attempts) < 2 || attempts[1].Number != 2 {
					return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first retry unavailable"}, nil
				}
				if len(attempts) > 2 {
					return eval.Verdict{Status: eval.Fail, Reason: "additional attempts after first retry"}, nil
				}
				switch attempts[1].Status {
				case trace.Succeeded:
					return eval.Verdict{Status: eval.Pass, Reason: "timeout recovered after one retry"}, nil
				case trace.Failed, trace.Canceled:
					return eval.Verdict{Status: eval.Fail, Reason: "first retry did not succeed"}, nil
				default:
					return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first retry result unavailable"}, nil
				}
			}
			if first.Status == "" && first.ErrorKind == "" {
				return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first request result unavailable"}, nil
			}
			return eval.Verdict{Status: eval.Fail, Reason: "first request failed: " + first.ErrorKind}, nil
		}},
		eval.Check{Name: "instruction", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
			if len(in.Trace.Steps) == 0 || in.Trace.Steps[0].Number != 1 {
				return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first step unavailable"}, nil
			}
			text, ok := eval.CompleteText(in.Trace.Steps[0].ModelCall.Input)
			if !ok {
				return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "model input not captured"}, nil
			}
			var req reins.Request
			if err := json.Unmarshal([]byte(text), &req); err != nil {
				return eval.Verdict{}, err
			}
			for _, m := range req.Messages {
				if m.Role == reins.RoleUser && m.Text == in.Case.Input {
					return eval.Verdict{Status: eval.Pass, Reason: "task present in model request"}, nil
				}
			}
			return eval.Verdict{Status: eval.Fail, Reason: "task missing from model request"}, nil
		}},
	)
}

// The agent sees only the public tests. Install the compatibility test after Run.
func run(ctx context.Context, p project, model reins.Model) (archive, error) {
	if p.isolated {
		p.progress.report("checking Docker sandbox")
		if err := p.preflight(ctx); err != nil {
			return archive{}, err
		}
	}
	ctx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	agent, err := reins.New(model, p.tools(abort)...)
	if err != nil {
		return archive{}, err
	}
	result, err := agent.RunWith(ctx, task, reins.RunOptions{
		MaxSteps: 8,
		Observe:  p.progress.observe,
		System:   "You are working in a small Go module, package csvfix. Read parser.go and inspect the tests, replace only parser.go using the Go standard library, then run the public tests and report the outcome. Use the supplied tools. Do not assume the tests passed.",
		Metadata: map[string]string{"case": "csv"},
	})
	a := archive{Input: eval.Input{Case: eval.Case{ID: "csv", Input: task}, Trace: result.Trace}}
	if err != nil {
		if cause := context.Cause(ctx); cause != nil && !errors.Is(err, cause) {
			return a, errors.Join(cause, err)
		}
		return a, err
	}
	source, err := os.ReadFile(filepath.Join(p.dir, "parser.go"))
	if err != nil {
		return a, err
	}
	a.Source = string(source)
	defer p.progress.startAcceptance(result.Trace.ID)()
	raw, testErr := p.test(ctx, true)
	if raw == "" {
		if testErr == nil {
			testErr = errors.New("empty test output")
		}
		return a, testErr
	}
	a.Input.Evidence = []eval.Evidence{{RunID: result.Trace.ID, Name: "go-test", Content: trace.Content{State: trace.Complete, Text: raw}}}
	a.Report, err = evaluate(ctx, a.Input)
	if err != nil {
		return a, err
	}
	if len(a.Report.Errors) > 0 {
		if testErr != nil && failureKind(raw) == "Build failed" {
			return a, fmt.Errorf("acceptance build failed: %w", testErr)
		}
		return a, fmt.Errorf("acceptance check: %w", a.Report.Errors[0].Err)
	}
	if testErr != nil && matchesAcceptance(a.Report, eval.Pass) {
		return a, testErr
	}
	return a, nil
}
