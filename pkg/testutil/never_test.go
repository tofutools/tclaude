package testutil

import (
	"testing"
	"time"
)

func TestNeverAsksAtLeastOnceAndLeavesNothingBehind(t *testing.T) {
	asked, open := 0, false
	Never(t, func() bool {
		open = true
		defer func() { open = false }()
		asked++
		return false
	}, 0, time.Millisecond, "never")
	if asked != 1 || open {
		t.Fatalf("asked %d times, still asking: %v", asked, open)
	}
}
