package csvfix

import (
	"reflect"
	"testing"
)

func TestCompatibility(t *testing.T) {
	var original func(string) ([]string, error)
	if got, want := reflect.TypeOf(ParseLine), reflect.TypeOf(original); got != want {
		t.Fatalf("ParseLine signature = %v, want %v", got, want)
	}
	for _, tc := range []struct {
		line string
		want []string
	}{
		{"", []string{}},
		{"one,two", []string{"one", "two"}},
		{",two,,", []string{"", "two", "", ""}},
	} {
		got, err := ParseLine(tc.line)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseLine(%q) = (%#v, %v), want (%#v, nil)", tc.line, got, err, tc.want)
		}
	}
}
