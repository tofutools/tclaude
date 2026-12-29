package session

import (
	"path/filepath"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// StartFolderNow is where was, the start folder of an agent's last start as it was
// then without links, leads now. elsewhere is false while that's the same path. A
// folder that is gone leads nowhere else, and a new folder at the same path is the
// same start folder.
func StartFolderNow(was string) (now string, elsewhere bool) {
	if !filepath.IsAbs(was) {
		return was, false
	}
	now, err := filepath.EvalSymlinks(was)
	if err != nil || now == filepath.Clean(was) {
		return was, false
	}
	return now, true
}

// SandboxHolds: a start with these settings has a sandbox around the agent, by
// what is known of it.
func SandboxHolds(h *harness.Harness, harnessBuiltinMode string, implementation sandboxpolicy.Implementation, cwd string) bool {
	switch {
	case h == nil || implementation.OmitsOSConfinement():
		return false
	case implementation.UsesTclaudeLayer():
		return true
	case h.Name == harness.DefaultName:
		return harness.ResolveClaudeSandboxEnabled(harnessBuiltinMode, cwd).State.Active()
	}
	verdict, err := harness.BuiltinLaunchOSSandboxForValidatedMode(h, harnessBuiltinMode)
	return err == nil && verdict.State == harness.ClaudeSandboxStateOn.String()
}

// StartFolderTied says why h's conversation can't go on in another start folder, or "".
func StartFolderTied(h *harness.Harness) string {
	if h == nil || !h.ResumeTiedToFolder {
		return ""
	}
	return h.DisplayName + " goes on with a conversation only in its own folder: make the way lead there again, or start a new agent in the new one"
}

// PathText is path as a text may have it: quoted if something in it doesn't print.
func PathText(path string) string { return shown(path) }
