// Package testutil provides shared assertions for SDK behavior tests.
package testutil

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/neobinary997/reins/trace"
)

// AssertPrivate checks that test payloads marked "private" stay out of the default trace.
func AssertPrivate(t testing.TB, run trace.Run) {
	t.Helper()
	data, err := json.Marshal(run)
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatalf("trace includes sensitive data or is unreadable: %s, %v", data, err)
	}
}
