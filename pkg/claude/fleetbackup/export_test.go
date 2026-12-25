package fleetbackup

import "testing"

// PretendCaseBlindDisk makes restores believe the disk ignores case.
func PretendCaseBlindDisk(t *testing.T) {
	real := ignoresCase
	ignoresCase = func(string) (bool, error) { return true, nil }
	t.Cleanup(func() { ignoresCase = real })
}

// IgnoresCase and SeemsToIgnoreCase are the real answers.
var IgnoresCase, SeemsToIgnoreCase = ignoresCase, seemsToIgnoreCase
