package agentd

import (
	"errors"
	"fmt"
	"io/fs"
)

// Files are the files that the daemon serves and reads but doesn't import: the
// program that runs it hands them in (pkg/claude/daemon, which says why).
type Files struct {
	Page fs.FS // the dashboard, addressed as "dashboard.html", "js/..."
	Docs fs.FS // docs/, for the Steward's knowledge base
	// ChatSkill is the chat's skill, whose files are built into the CLI's package.
	ChatSkill ChatSkill
}

// ChatSkill is what the daemon does with the chat's skill (pkg/claude/agent has it).
type ChatSkill struct {
	Hint    func() string            // what to run when the chat is on and the skill is missing, "" otherwise
	State   func() (string, error)   // whether the harnesses have it
	Install func() ([]string, error) // writes it for all of them, and says where
}

var chatSkill ChatSkill

// SetFiles hands them in. Call it before anything is served: what is worked out
// from the files (the page's version, its manifest) is worked out once.
func SetFiles(f Files) {
	dashboardAssetsFS, docsFS, chatSkill = f.Page, f.Docs, f.ChatSkill
}

// CheckFiles says whether the files are there. serve refuses to start without
// them, since the dashboard would fail only once somebody opens it.
func CheckFiles() error {
	return errors.Join(
		checkFile("the dashboard's page", dashboardAssetsFS, "dashboard.html"),
		checkFile("the docs", docsFS, "index.md"),
		checkChatSkill(),
		checkChat(),
		checkProcesses(),
		checkTaskboard())
}

func checkChatSkill() error {
	if chatSkill.Hint == nil || chatSkill.State == nil || chatSkill.Install == nil {
		return missingFiles("the chat's skill", errors.New("nothing was handed in"))
	}
	return nil
}

func checkFile(what string, files fs.FS, name string) error {
	err := errors.New("nothing was handed in")
	if files != nil {
		_, err = fs.Stat(files, name)
	}
	if err != nil {
		return missingFiles(what, err)
	}
	return nil
}

func missingFiles(what string, err error) error {
	return fmt.Errorf("this program was built without %s, so the daemon can't start; use `tclaude agentd serve` or `tclaude-agentd serve` (in the code: take the command from pkg/claude/daemon, not from agentd): %w", what, err)
}
