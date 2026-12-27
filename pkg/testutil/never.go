package testutil

import (
	"testing"
	"time"
)

// Never fails the test when cond comes true within the time. It asks in the test's own goroutine:
// testify's Never returns while its last question may still be on its way, which then reads, and
// fails, after the test has ended.
func Never(t testing.TB, cond func() bool, within, every time.Duration, why string) {
	t.Helper()
	for end := time.Now().Add(within); ; time.Sleep(every) {
		if cond() {
			t.Fatal(why)
		}
		if !time.Now().Before(end) {
			return
		}
	}
}
