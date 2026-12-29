package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCSVFixture(t *testing.T) {
	for _, tc := range []struct{ name, repair, csv, compat string }{
		{"original", "", "fail", "pass"}, {"fixed", "fixed.go", "pass", "pass"}, {"regression", "broken.go", "pass", "fail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := prepare(t.TempDir(), false)
			if err != nil {
				t.Fatal(err)
			}
			if tc.repair != "" {
				data, err := fixture.ReadFile("testdata/" + tc.repair)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(p.dir, "parser.go"), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			raw, cmdErr := p.test(context.Background(), true)
			got, err := verdicts(raw)
			if err != nil || got["TestCSV"] != tc.csv || got["TestCompatibility"] != tc.compat || (cmdErr == nil) != (got[""] == "pass") {
				t.Fatalf("results %v, parse %v, command %v\n%s", got, err, cmdErr, raw)
			}
			if tc.name == "original" && !strings.Contains(raw, "parser_test.go:") {
				t.Fatal("expected original assertion failure")
			}
			t.Logf("TestCSV=%s TestCompatibility=%s", tc.csv, tc.compat)
		})
	}
}

func TestIsolatedFixture(t *testing.T) {
	if os.Getenv("REINS_TEST_DOCKER") != "1" {
		t.Skip("set REINS_TEST_DOCKER=1 to check the live sandbox")
	}
	p, err := prepare(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, cmdErr := p.test(context.Background(), true)
	got, err := verdicts(raw)
	if err != nil || got["TestCSV"] != "fail" || got["TestCompatibility"] != "pass" || cmdErr == nil {
		t.Fatalf("results %v, parse %v, command %v\n%s", got, err, cmdErr, raw)
	}
}

func TestIncompatibleSignature(t *testing.T) {
	p, err := prepare(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	data, err := fixture.ReadFile("testdata/fixed.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.Replace(string(data), "ParseLine(line string)", "ParseLine(line string, opts ...string)", 1)
	if err := os.WriteFile(filepath.Join(p.dir, "parser.go"), []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	raw, cmdErr := p.test(context.Background(), true)
	got, err := verdicts(raw)
	if err != nil || cmdErr == nil || got["TestCSV"] != "pass" || got["TestCompatibility"] != "fail" || !strings.Contains(raw, "signature") {
		t.Fatalf("expected a signature regression, got %v, %v, %v", got, err, cmdErr)
	}
}
