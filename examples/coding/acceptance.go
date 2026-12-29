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
	return eval.Evaluate(ctx, in, csvChecks()...)
}

func csvChecks() []eval.Check {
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
	return []eval.Check{
		check("TestCSV"),
		check("TestCompatibility"),
		{Name: "first_model_call", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
			return firstModelCall(in.Trace.Steps), nil
		}},
		{Name: "instruction", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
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
	}
}

// Accept an immediate success or exactly one successful retry after a timeout.
func firstModelCall(steps []trace.Step) eval.Verdict {
	if len(steps) == 0 || steps[0].Number != 1 {
		return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first step unavailable"}
	}
	call := steps[0].ModelCall
	attempts := call.Attempts
	if len(attempts) == 0 || attempts[0].Number != 1 {
		return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first attempt unavailable"}
	}
	first := attempts[0]
	switch {
	case first.Status == trace.Succeeded:
		return eval.Verdict{Status: eval.Pass, Reason: "first request succeeded"}
	case first.Status == trace.Canceled:
		return eval.Verdict{Status: eval.Fail, Reason: "first request canceled"}
	case first.ErrorKind != "" && first.ErrorKind != "timeout":
		return eval.Verdict{Status: eval.Fail, Reason: "first request failed: " + first.ErrorKind}
	case first.Status != trace.Failed && first.ErrorKind == "":
		return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first request result unavailable"}
	}

	// A provider reply can fail validation after a successful retry.
	if len(attempts) == 1 && call.FinishReason == "" && (call.Status == trace.Failed || call.Status == trace.Canceled) {
		return eval.Verdict{Status: eval.Fail, Reason: "first request failed without recovery"}
	}
	if len(attempts) < 2 || attempts[1].Number != 2 {
		return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first retry unavailable"}
	}
	if len(attempts) > 2 {
		return eval.Verdict{Status: eval.Fail, Reason: "additional attempts after first retry"}
	}
	retry := attempts[1]
	switch {
	case retry.Status == trace.Failed, retry.Status == trace.Canceled, retry.Status == "" && retry.ErrorKind != "":
		return eval.Verdict{Status: eval.Fail, Reason: "first retry did not succeed"}
	case retry.Status != trace.Succeeded:
		return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first retry result unavailable"}
	case first.ErrorKind == "":
		return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first request error kind unavailable"}
	default:
		return eval.Verdict{Status: eval.Pass, Reason: "timeout recovered after one retry"}
	}
}

func runCSV(ctx context.Context, p project, model reins.Model, input string, extra ...reins.Tool) (trace.Run, error) {
	if p.isolated {
		p.progress.report("checking Docker sandbox")
		if err := p.preflight(ctx); err != nil {
			return trace.Run{}, err
		}
	}
	ctx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	agent, err := reins.New(model, append(p.tools(abort), extra...)...)
	if err != nil {
		return trace.Run{}, err
	}
	result, err := agent.RunWith(ctx, input, reins.RunOptions{
		MaxSteps: 8,
		Observe:  p.progress.observe,
		System:   "You are working in a small Go module, package csvfix. Read parser.go and inspect the tests, replace only parser.go using the Go standard library, then run the public tests and report the outcome. Use the supplied tools. Do not assume the tests passed.",
		Metadata: map[string]string{"case": "csv"},
	})
	if err != nil {
		if cause := context.Cause(ctx); cause != nil && !errors.Is(err, cause) {
			return result.Trace, errors.Join(cause, err)
		}
	}
	return result.Trace, err
}

// The agent sees only the public tests. Install the compatibility test after Run.
func collectCSV(ctx context.Context, p project, runID string) ([]eval.Evidence, error) {
	raw, err := p.test(ctx, true)
	if raw == "" {
		if err == nil {
			err = errors.New("empty test output")
		}
		return nil, err
	}
	evidence := []eval.Evidence{{RunID: runID, Name: "go-test", Content: trace.Content{State: trace.Complete, Text: raw}}}
	// A valid failing test report is evidence, even when go test exits with 1.
	if err != nil {
		if results, parseErr := verdicts(raw); parseErr == nil && results[""] == "fail" {
			return evidence, nil
		}
	}
	return evidence, err
}

func run(ctx context.Context, p project, model reins.Model) (archive, error) {
	record, err := runCSV(ctx, p, model, task)
	if record.ID == "" {
		return archive{}, err
	}
	a := archive{Input: eval.Input{Case: eval.Case{ID: "csv", Input: task}, Trace: record}}
	if err != nil {
		return a, err
	}
	source, err := os.ReadFile(filepath.Join(p.dir, "parser.go"))
	if err != nil {
		return a, err
	}
	a.Source = string(source)
	defer p.progress.startAcceptance(record.ID)()
	evidence, testErr := collectCSV(ctx, p, record.ID)
	if len(evidence) == 0 {
		return a, testErr
	}
	a.Input.Evidence = evidence
	a.Report, err = evaluate(ctx, a.Input)
	if err != nil {
		return a, err
	}
	if len(a.Report.Errors) > 0 {
		if testErr != nil && failureKind(evidence[0].Content.Text) == "Build failed" {
			return a, fmt.Errorf("acceptance build failed: %w", testErr)
		}
		return a, fmt.Errorf("acceptance check: %w", a.Report.Errors[0].Err)
	}
	return a, testErr
}
