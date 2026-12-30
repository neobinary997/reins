package coding

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

type testReport struct {
	Exit     int
	Raw      []byte
	Outcome  string
	Feedback string
}

type testEvent struct {
	Action, Package, Test, Output, ImportPath, FailedBuild string
}

// parseTestReport checks the single-package stream emitted by go test -json
// -count=1. A package can pass even when a test filter matches nothing.
func parseTestReport(raw []byte, exit int, pkg, required string) (testReport, error) {
	invalid := errors.New("invalid or incomplete Go test report")
	if pkg == "" || required == "" || (exit != 0 && exit != 1) || !utf8.Valid(raw) {
		return testReport{}, invalid
	}
	var events []testEvent
	var started bool
	var terminal testEvent
	buildFailures := make(map[string]bool)
	tests := make(map[string]string)
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var e testEvent
		if terminal.Action != "" || json.Unmarshal(line, &e) != nil {
			return testReport{}, invalid
		}
		events = append(events, e)
		if e.Action == "build-output" || e.Action == "build-fail" {
			// A dependency can fail to compile before the target package starts.
			if started || e.ImportPath == "" || e.Package != "" || e.Test != "" || buildFailures[e.ImportPath] {
				return testReport{}, invalid
			}
			buildFailures[e.ImportPath] = e.Action == "build-fail"
			continue
		}
		if e.Package != pkg || e.ImportPath != "" || (e.FailedBuild != "" && (e.Action != "fail" || e.Test != "")) {
			return testReport{}, invalid
		}
		if e.Action == "start" {
			if started || e.Test != "" {
				return testReport{}, invalid
			}
			started = true
			continue
		}
		if !started {
			return testReport{}, invalid
		}
		switch e.Action {
		case "output", "pause", "cont", "bench":
		case "run":
			if e.Test == "" || tests[e.Test] != "" {
				return testReport{}, invalid
			}
			tests[e.Test] = "run"
		case "pass", "fail", "skip":
			if e.Test == "" {
				terminal = e
				continue
			}
			if tests[e.Test] != "run" {
				return testReport{}, invalid
			}
			tests[e.Test] = e.Action
		default:
			return testReport{}, invalid
		}
	}
	if terminal.Action == "" || (terminal.Action == "fail") != (exit == 1) {
		return testReport{}, invalid
	}
	for name, failed := range buildFailures {
		if failed && name != terminal.FailedBuild {
			return testReport{}, invalid
		}
	}
	for _, result := range tests {
		// A panic can end the process before the running test emits a verdict.
		if terminal.Action != "fail" && (result == "fail" || result == "run" || terminal.Action == "skip") {
			return testReport{}, invalid
		}
	}
	report := testReport{Exit: exit, Raw: bytes.Clone(raw)}
	switch {
	case terminal.FailedBuild != "":
		if len(tests) != 0 {
			return testReport{}, invalid
		}
		report.Outcome, report.Feedback = "build_failed", "Build failed."
	case terminal.Action == "fail":
		report.Outcome, report.Feedback = "fail", "Tests failed."
	case tests[required] != "pass":
		report.Outcome, report.Feedback = "not_run", "Required test "+required+" did not run or was skipped."
	default:
		report.Outcome, report.Feedback = "pass", "Tests passed."
	}
	if report.Outcome == "fail" || report.Outcome == "build_failed" {
		report.Feedback = failureFeedback(report.Feedback, events, tests)
	}
	return report, nil
}

func failureFeedback(header string, events []testEvent, tests map[string]string) string {
	const limit = 4 << 10
	const suffix = "\n[diagnostics truncated]"
	var feedback strings.Builder
	feedback.WriteString(header)
	for _, e := range events {
		if e.Action != "build-output" && e.Action != "output" {
			continue
		}
		if tests[e.Test] == "pass" || tests[e.Test] == "skip" || strings.HasPrefix(e.Output, "=== ") {
			continue
		}
		if e.Output == "FAIL\n" || strings.HasPrefix(e.Output, "FAIL\t") {
			continue
		}
		if feedback.Len()+len(e.Output)+1 > limit {
			text := feedback.String() + "\n" + e.Output
			n := limit - len(suffix)
			for !utf8.RuneStart(text[n]) {
				n--
			}
			return text[:n] + suffix
		}
		feedback.WriteByte('\n')
		feedback.WriteString(strings.TrimSuffix(e.Output, "\n"))
	}
	return feedback.String()
}
