package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"

	"github.com/neobinary997/reins/eval"
)

func TestBenchmarkCSVOrder(t *testing.T) {
	for _, tc := range []struct {
		source, missing string
		want            eval.Status
		accept          bool
	}{
		{"broken.go", "", eval.Fail, true},
		{"broken.go", "", eval.Pass, false},
		{"fixed.go", "TestCSV", eval.Pass, false},
		{"fixed.go", "TestCompatibility", eval.Pass, false},
	} {
		t.Setenv("REINS_OMIT_CHECK", tc.missing)
		var summary bytes.Buffer
		err := runCases(context.Background(), "", &summary, io.Discard,
			scenario{"probe", scripted(tc.source), false, tc.want})
		out := summary.String()
		if !strings.Contains(out, "stop=completed") || !strings.Contains(out, "first_model_call=pass") {
			t.Fatalf("incomplete run: %s (err=%v)", out, err)
		}
		for _, name := range []string{"TestCSV", "TestCompatibility"} {
			if strings.Contains(out, "  "+name+"=") != (name != tc.missing) {
				t.Fatalf("unexpected report for omitted %q: %s", tc.missing, out)
			}
		}
		if tc.source == "broken.go" && (!strings.Contains(out, "TestCSV=pass") || !strings.Contains(out, "TestCompatibility=fail")) {
			t.Fatalf("expected real compatibility failure: %s", out)
		}
		var exit *exec.ExitError
		if err != nil && !strings.Contains(err.Error(), "unexpected CSV acceptance outcome") &&
			(!errors.As(err, &exit) || exit.ExitCode() != 1) {
			t.Fatalf("unexpected runner failure: %v", err)
		}
		if (err == nil) != tc.accept || strings.Contains(out, "expected regression detected") != tc.accept {
			t.Errorf("wrong CSV decision for %+v: err=%v, output=%s", tc, err, out)
		}
	}
}
