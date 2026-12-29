package csvfix

import (
	"reflect"
	"testing"
)

func TestCSV(t *testing.T) {
	const line = `"Doe, Jane","She said ""hello"""`
	want := []string{"Doe, Jane", `She said "hello"`}
	got, err := ParseLine(line)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseLine(%q) = (%q, %v), want (%q, nil)", line, got, err, want)
	}
}
