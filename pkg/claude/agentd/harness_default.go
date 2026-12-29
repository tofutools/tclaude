package agentd

import (
	"os"
	"path/filepath"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// harnessOnPath is a variable so that no test depends on what is installed where it runs.
var harnessOnPath = harness.Installed

// harnessFound reports whether a coding CLI is taken for installed here. An agent is started with
// this daemon's PATH, so that is where it is looked for. A daemon can have a shorter one than the
// operator's terminal, though. Claude Code is therefore taken for missing only without any sign of
// it: its installer's program, or a conversation it has had here.
func harnessFound(h *harness.Harness) bool {
	return harnessOnPath(h) || h != nil && h.Name == harness.DefaultName && claudeCodeSeen()
}

func claudeCodeSeen() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return true
	}
	for _, path := range []string{filepath.Join(home, ".local", "bin", "claude"), filepath.Join(home, ".claude", "local", "claude")} {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	projects, err := os.ReadDir(convops.ClaudeProjectsDir())
	return err == nil && len(projects) > 0
}

// defaultHarness is what an agent is started with when neither the request nor a profile names a
// coding CLI, and where that came from: Claude Code, or the first that is installed when it is not.
func defaultHarness() (name, source string) {
	if h := harness.FirstInstalled(harnessFound); h != nil && h.Name != harness.DefaultName {
		return h.Name, agentwire.ProvFirstInstalled
	}
	return harness.DefaultName, agentwire.ProvHarnessDefault
}
