package session

import (
	"path/filepath"
	"regexp"
	"slices"

	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// IsHarnessProcessName reports whether a process name is one of the
// coding-harness runtimes tclaude drives. It is the NAME half of the
// harness-ancestor test; walks call IsHarnessProcessAt, which falls back to
// the process's executable when the name misses, because a harness may
// rename its main thread (Copilot does — TCL-1049). Two process-tree walks
// rely on the test to recognise the harness ancestor of a descendant
// process:
//
//   - FindClaudePID, walking up from a `tclaude session hook-callback`
//     (the callback is a child of the harness that invoked it), records a
//     real ancestor PID instead of 0.
//   - agentd's identity resolution (convIDForPID), walking up from the
//     socket peer, recognises an agent's harness ancestor so a Codex agent
//     is identified the same way a Claude Code one is (JOH-206).
//
// "node" is matched because Claude Code runs as a node process; the rest
// come from the harness registry (claude, codex, …), so a newly-registered
// harness binary is recognised without editing this function — the gap
// that left a Codex session at PID 0 (its parent is "codex", which the old
// hard-coded claude/node match missed), risking a false-positive reap of a
// non-tmux row.
func IsHarnessProcessName(name string) bool {
	return name == "node" || slices.Contains(harness.SpawnBinaries(), name)
}

// nativeClaudeVersionRe matches the file name Claude Code's native installer
// gives its executable: the bare release version, e.g. "2.1.332" (a
// pre-release or build suffix is tolerated).
var nativeClaudeVersionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.+-]+)?$`)

// IsNativeClaudeExecutable reports whether exePath is a Claude Code native
// install: the installer keeps each release at .../claude/versions/<version>
// (~/.local/share/claude/versions/2.1.332 on Linux and macOS) and runs it
// directly, so the process's name is the version ("2.1.332"), not "claude" or
// "node". Requiring the whole layout — a version-shaped file inside a
// "versions" directory inside a "claude" directory — keeps an unrelated
// process that merely happens to be named like a version from matching.
func IsNativeClaudeExecutable(exePath string) bool {
	if exePath == "" || !filepath.IsAbs(exePath) {
		return false
	}
	versions := filepath.Dir(exePath)
	return nativeClaudeVersionRe.MatchString(filepath.Base(exePath)) &&
		filepath.Base(versions) == "versions" &&
		filepath.Base(filepath.Dir(versions)) == "claude"
}

// HarnessRuntimeName returns the harness runtime name of a process, given the
// name a caller read for it and the path of the executable it runs (either
// may be ""), or "" when it is not a harness runtime. The name is tried first;
// the executable's basename next, because a harness may rename its main
// thread (Copilot, TCL-1049); and a Claude Code native install, whose
// executable is named after its version, is reported as "claude".
func HarnessRuntimeName(name, exePath string) string {
	if IsHarnessProcessName(name) {
		return name
	}
	if exePath == "" {
		return ""
	}
	if exe := filepath.Base(exePath); exe != name && IsHarnessProcessName(exe) {
		return exe
	}
	if IsNativeClaudeExecutable(exePath) {
		return harness.DefaultName
	}
	return ""
}
