package coding

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	reportPackage = "example.org/task"
	reportStart   = `{"Action":"start","Package":"example.org/task"}` + "\n"
	reportRun     = `{"Action":"run","Package":"example.org/task","Test":"TestProbe"}` + "\n"
	reportPass    = `{"Action":"pass","Package":"example.org/task","Test":"TestProbe"}` + "\n"
	reportDone    = `{"Action":"pass","Package":"example.org/task"}` + "\n"
	reportFail    = `{"Action":"fail","Package":"example.org/task"}` + "\n"
	reportBuild   = `{"ImportPath":"example.org/task","Action":"build-output","Output":"./task.go:2:14: undefined: bad\n"}
{"ImportPath":"example.org/task","Action":"build-fail"}
`
	reportBuildDone = `{"Action":"fail","Package":"example.org/task","FailedBuild":"example.org/task"}` + "\n"
)

func TestParseTestReport(t *testing.T) {
	for _, tc := range []struct {
		name, raw         string
		exit              int
		outcome, feedback string
	}{
		{"pass", reportStart + reportRun + reportPass + reportDone, 0, "pass", "Tests passed."},
		{"filter missed", reportStart + reportDone, 0, "not_run", "TestProbe"},
		{"skip", reportStart + reportRun + `{"Action":"skip","Package":"example.org/task","Test":"TestProbe"}` + "\n" + reportDone, 0, "not_run", "TestProbe"},
		{"assertion", reportStart + reportRun + `{"Action":"output","Package":"example.org/task","Test":"TestProbe","Output":"    task_test.go:3: bad\n"}
{"Action":"fail","Package":"example.org/task","Test":"TestProbe"}
` + reportFail, 1, "fail", "task_test.go:3: bad"},
		{"process failure", reportStart + reportRun + `{"Action":"output","Package":"example.org/task","Test":"TestProbe","Output":"panic: test timed out\n"}` + "\n" + reportFail, 1, "fail", "panic: test timed out"},
		{"other test failed", reportStart + reportRun + reportPass + reportFail, 1, "fail", "Tests failed."},
		{"build", reportBuild + reportStart + reportBuildDone, 1, "build_failed", "undefined: bad"},
		{"dependency build", strings.ReplaceAll(reportBuild, reportPackage, "example.org/dep") + reportStart + strings.ReplaceAll(reportBuildDone, `"FailedBuild":"example.org/task"`, `"FailedBuild":"example.org/dep"`), 1, "build_failed", "undefined: bad"},
		{"failed build marker", reportStart + reportBuildDone, 1, "build_failed", "Build failed."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.raw)
			report, err := parseTestReport(raw, tc.exit, reportPackage, "TestProbe")
			if err != nil || report.Outcome != tc.outcome || !strings.Contains(report.Feedback, tc.feedback) || !bytes.Equal(report.Raw, raw) {
				t.Fatalf("report = %+v, err = %v", report, err)
			}
			raw[0] = '!'
			if string(report.Raw) != tc.raw {
				t.Fatal("raw evidence changed with the caller's buffer")
			}
		})
	}
}

func TestParseTestReportRejectsInvalidEvidence(t *testing.T) {
	good := reportStart + reportRun + reportPass + reportDone
	for _, tc := range []struct {
		name, raw string
		exit      int
	}{
		{"empty", "", 0},
		{"wrong package", strings.Replace(good, reportPackage, "example.org/other", 1), 0},
		{"missing package verdict", reportStart + reportRun + reportPass, 0},
		{"duplicate package verdict", good + reportDone, 0},
		{"duplicate test verdict", reportStart + reportRun + reportPass + reportPass + reportDone, 0},
		{"contradictory test verdict", reportStart + reportRun + `{"Action":"fail","Package":"example.org/task","Test":"TestProbe"}` + "\n" + reportDone, 0},
		{"missing test verdict", reportStart + reportRun + reportDone, 0},
		{"missing run event", reportStart + reportPass + reportDone, 0},
		{"build and pass", reportBuild + good, 0},
		{"wrong build marker", reportBuild + reportStart + strings.ReplaceAll(reportBuildDone, `"FailedBuild":"example.org/task"`, `"FailedBuild":"example.org/dep"`), 1},
		{"invalid JSON", reportStart + "private diagnostics\n" + reportDone, 0},
		{"trailing output", good + "private diagnostics", 0},
		{"command failure", good, 125},
		{"exit disagrees with pass", good, 1},
		{"exit disagrees with failure", reportStart + reportFail, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report, err := parseTestReport([]byte(tc.raw), tc.exit, reportPackage, "TestProbe")
			if err == nil || strings.Contains(err.Error(), "private diagnostics") || report.Raw != nil || report.Feedback != "" || report.Outcome != "" {
				t.Fatalf("report = %+v, err = %v", report, err)
			}
		})
	}
}

func TestParseTestReportLimitsFeedback(t *testing.T) {
	raw := reportStart + reportRun + `{"Action":"output","Package":"example.org/task","Test":"TestProbe","Output":"successful test noise\n"}` + "\n" + reportPass +
		`{"Action":"output","Package":"example.org/task","Output":"panic: ` + strings.Repeat("猫", 2000) + `\n"}` + "\n" + reportFail
	report, err := parseTestReport([]byte(raw), 1, reportPackage, "TestProbe")
	if err != nil || len(report.Feedback) > 4096 || !utf8.ValidString(report.Feedback) || !strings.Contains(report.Feedback, "panic: 猫") ||
		!strings.Contains(report.Feedback, "truncated") || strings.Contains(report.Feedback, "successful test noise") || string(report.Raw) != raw {
		t.Fatalf("invalid bounded feedback, length = %d, err = %v", len(report.Feedback), err)
	}
}
