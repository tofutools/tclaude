// Package testhome keeps tests out of the tclaude folder of the account that runs them.
// It imports nothing of tclaude, so that every package and its tests can use it.
package testhome

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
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

// replaced is the HOME that Run took away, "" when it took none.
var replaced string

// Before is the HOME from before Run, for a test that needs it: a sandbox smoke whose folders
// must not be temporary ones, or a run with the real login of a harness.
func Before() (string, error) {
	if replaced != "" {
		return replaced, nil
	}
	return os.UserHomeDir()
}

// inherited are the variables that lead to the account's daemon or to a harness's folder there,
// whatever HOME says.
var inherited = []string{"TCLAUDE_AGENTD_SOCKET", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "COPILOT_HOME", "GEMINI_CLI_HOME",
	"PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR"}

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
	keepGo(home)
	if err := os.Setenv("HOME", scratch); err != nil {
		fmt.Fprintln(os.Stderr, "a HOME for the tests:", err)
		return 1
	}
	for _, name := range inherited {
		_ = os.Unsetenv(name)
	}
	replaced = home
	defer func() { replaced = "" }()
	return run()
}

// keepGo names Go's settings and caches as they are in home. What go env -w has set stays so,
// as a variable would go before it.
func keepGo(home string) {
	set := func(name, value string) {
		if os.Getenv(name) == "" {
			_ = os.Setenv(name, value)
		}
	}
	if dir, err := os.UserConfigDir(); err == nil {
		set("GOENV", filepath.Join(dir, "go", "env"))
	}
	written, _ := os.ReadFile(os.Getenv("GOENV"))
	named := func(name string) bool { return strings.Contains("\n"+string(written), "\n"+name+"=") }
	if !named("GOPATH") {
		set("GOPATH", filepath.Join(home, "go"))
	}
	if dir, err := os.UserCacheDir(); err == nil && !named("GOCACHE") {
		set("GOCACHE", filepath.Join(dir, "go-build"))
	}
}
