// Package testhome keeps tests out of the tclaude folder of the account that runs them.
// It imports nothing of tclaude, so that every package and its tests can use it.
package testhome

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

// accountHome is the home in the user database, whatever HOME says; "" when it is not known.
var accountHome = sync.OnceValue(func() string {
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return ""
	}
	return u.HomeDir
})

// IsAccountHome reports whether home is the home of the account, under whatever name.
func IsAccountHome(home string) bool { return sameDir(home, accountHome()) }

func sameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// Refuse panics when home is the account's: a test must not read, change or migrate the
// ~/.tclaude there. An error would not do, as most callers go on without a folder.
func Refuse(home string) {
	if IsAccountHome(home) {
		panic("this test has the HOME of the account that runs it (" + home + ") and would use the real ~/.tclaude there: " +
			`give it one of its own with t.Setenv("HOME", t.TempDir()), or the whole package with testhome.Run in TestMain`)
	}
}

// AtLoad is dir() for a variable of a package, which is set before a test or TestMain can give
// a HOME. In a test binary with the account's home it is a path that nobody can make.
func AtLoad(dir func() string) string {
	if home, err := os.UserHomeDir(); err == nil && testing.Testing() && IsAccountHome(home) {
		return filepath.Join(os.DevNull, "tests-have-no-tclaude-folder", "data")
	}
	return dir()
}

// Run is m.Run with a HOME of its own that goes away afterwards. A process that has another
// HOME than the account's keeps it, as a helper that a test started. Go's caches and settings
// stay where they are, for the tests that run go.
func Run(run func() int) int {
	home, err := os.UserHomeDir()
	if err != nil || !IsAccountHome(home) {
		return run()
	}
	scratch, err := os.MkdirTemp("", "tclaude-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "a HOME for the tests:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	keep := map[string]string{"GOPATH": filepath.Join(home, "go")}
	if dir, err := os.UserCacheDir(); err == nil {
		keep["GOCACHE"] = filepath.Join(dir, "go-build")
	}
	if dir, err := os.UserConfigDir(); err == nil {
		keep["GOENV"] = filepath.Join(dir, "go", "env")
	}
	for name, value := range keep {
		if os.Getenv(name) == "" {
			_ = os.Setenv(name, value)
		}
	}
	if err := os.Setenv("HOME", scratch); err != nil {
		fmt.Fprintln(os.Stderr, "a HOME for the tests:", err)
		return 1
	}
	return run()
}
