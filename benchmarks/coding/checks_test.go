package coding

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestCodingChecksReplay(t *testing.T) {
	spec := task{Package: "eval", PublicTest: "TestProbe", AcceptanceTest: "TestHidden"}
	const pkg = "github.com/neobinary997/reins/eval"
	events := func(raw string) []byte {
		return []byte(strings.ReplaceAll(raw, reportPackage, pkg))
	}
	passed := reportStart + reportRun + reportPass + reportDone
	for _, tc := range []struct {
		name, public, acceptance string
		exit                     int
		wantPublic, wantHidden   eval.Status
	}{
		{"pass", passed, strings.ReplaceAll(passed, "TestProbe", "TestHidden"), 0, eval.Pass, eval.Pass},
		{"wrong test", passed, passed, 0, eval.Pass, eval.InsufficientEvidence},
		{"failed", reportStart + reportFail, reportStart + reportFail, 1, eval.Fail, eval.Fail},
		{"build failed", reportBuild + reportStart + reportBuildDone, reportStart + reportFail, 1, eval.Fail, eval.Fail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := eval.Input{Trace: trace.Run{Version: 1, Record: trace.Record{ID: "run"}, StopReason: trace.Completed}}
			for name, raw := range map[string]string{"public_tests": tc.public, "acceptance_tests": tc.acceptance} {
				evidence, err := testEvidence(in.Trace.ID, name, testReport{Exit: tc.exit, Raw: events(raw), Outcome: "wrong", Feedback: "private"})
				if err != nil {
					t.Fatal(err)
				}
				in.Evidence = append(in.Evidence, evidence)
			}
			data, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			var saved eval.Input
			if err := json.Unmarshal(data, &saved); err != nil {
				t.Fatal(err)
			}
			report, err := eval.Evaluate(context.Background(), saved, codingChecks(spec)...)
			if err != nil || len(report.Errors) != 0 || len(report.Results) != 3 {
				t.Fatalf("report=%+v err=%v", report, err)
			}
			want := []eval.Status{eval.Pass, tc.wantPublic, tc.wantHidden}
			for i, result := range report.Results {
				if result.Name != []string{"completed", "public_tests", "acceptance_tests"}[i] ||
					result.Status != want[i] || strings.Contains(result.Reason, "private") || strings.Contains(result.Reason, "undefined: bad") {
					t.Errorf("unexpected verdict: %+v", result)
				}
			}
		})
	}
}

func TestCodingChecksMissingAndCorruptEvidence(t *testing.T) {
	spec := task{Package: "eval", PublicTest: "TestProbe", AcceptanceTest: "TestHidden"}
	raw := strings.ReplaceAll(reportStart+reportRun+reportPass+reportDone, reportPackage, "github.com/neobinary997/reins/eval")
	encoded, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"private", `{"stdout":` + string(encoded) + `}`, `{"exit":null,"stdout":` + string(encoded) + `}`,
		`{"exit":1,"stdout":` + string(encoded) + `}`, `{"exit":0,"stdout":"private"}`,
	} {
		in := eval.Input{
			Trace:    trace.Run{Version: 1, Record: trace.Record{ID: "run"}, StopReason: trace.Completed},
			Evidence: []eval.Evidence{{Name: "public_tests", RunID: "run", Content: trace.Content{State: trace.Complete, Text: text}}},
		}
		report, err := eval.Evaluate(context.Background(), in, codingChecks(spec)...)
		if err != nil || len(report.Errors) != 1 || report.Errors[0].Name != "public_tests" ||
			strings.Contains(report.Errors[0].Err.Error(), "private") || len(report.Results) != 2 ||
			report.Results[0].Status != eval.Pass || report.Results[1].Status != eval.InsufficientEvidence {
			t.Fatalf("report=%+v err=%v", report, err)
		}
	}
}

func TestCodingChecksStopReasons(t *testing.T) {
	for _, tc := range []struct {
		reason trace.StopReason
		want   eval.Status
	}{
		{trace.StepLimit, eval.Fail},
		{trace.ModelError, eval.InsufficientEvidence},
		{trace.ContextCanceled, eval.InsufficientEvidence},
	} {
		in := eval.Input{Trace: trace.Run{Version: 1, Record: trace.Record{ID: "run"}, StopReason: tc.reason}}
		report, err := eval.Evaluate(context.Background(), in, codingChecks(task{})...)
		if err != nil || len(report.Errors) != 0 || len(report.Results) != 3 || report.Results[0].Status != tc.want ||
			report.Results[1].Status != eval.InsufficientEvidence || report.Results[2].Status != eval.InsufficientEvidence {
			t.Fatalf("%s: report=%+v err=%v", tc.reason, report, err)
		}
	}
}
