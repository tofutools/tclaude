package testharness

import "os"

func lintProbe() {
	os.Remove("probe")
}
