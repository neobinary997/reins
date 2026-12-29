package csvfix

import "testing"

func TestCompatibility(t *testing.T) {
	got, err := ParseLine("")
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("ParseLine(\"\") = (%#v, %v), want ([]string{}, nil)", got, err)
	}
}
