package testutil

import (
	"strings"
	"testing"
)

// FixedForm checks valid, which accepts text of one length with fixed characters
// at each place, against that rule: every byte is tried at every place of good.
// allowed gives the characters that may stand at place i.
func FixedForm(t testing.TB, valid func(string) bool, good string, allowed func(i int) string) {
	t.Helper()
	if !valid(good) {
		t.Fatalf("%q should be accepted", good)
	}
	for i := range len(good) {
		for b := range 256 {
			s := good[:i] + string([]byte{byte(b)}) + good[i+1:]
			if got, want := valid(s), strings.IndexByte(allowed(i), byte(b)) >= 0; got != want {
				t.Errorf("%q: accepted %t, want %t (place %d)", s, got, want, i)
			}
		}
	}
	last := len(good) - 1
	for _, s := range []string{
		"", good[:last], good[1:], good + good[last:], good + "\n", "\n" + good, " " + good, good + " ",
		good + "\x00", good + "/..", "../" + good, good + "\n" + good, strings.Repeat(good, 1000),
		good[:last-1] + "é", good[:last] + "а", good[:last] + "５", good[:last-2] + "５", // of the right length too
	} {
		if valid(s) {
			t.Errorf("%q should be refused", s)
		}
	}
}
