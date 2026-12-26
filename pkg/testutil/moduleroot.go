package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

// ModuleRoot returns the directory of the go.mod at or above the test's working
// directory, for a test that reads a file elsewhere in the repository. Go starts
// a test in its package's directory; call this before the test changes it.
//
// Do not find files by runtime.Caller: with -trimpath it gives a module path
// that is no file.
func ModuleRoot(t testing.TB) string {
	t.Helper()
	start, err := os.Getwd()
	if err != nil {
		t.Fatalf("find the module root: %v", err)
	}
	for dir := start; ; {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("find the module root: no go.mod at or above %s", start)
		}
		dir = parent
	}
}
