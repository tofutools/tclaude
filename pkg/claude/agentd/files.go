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
}

// SetFiles hands them in. Call it before anything is served: what is worked out
// from the files (the page's version, its manifest) is worked out once.
func SetFiles(f Files) {
	dashboardAssetsFS, docsFS = f.Page, f.Docs
}

// CheckFiles says whether the files are there. serve refuses to start without
// them, since the dashboard would fail only once somebody opens it.
func CheckFiles() error {
	return errors.Join(
		checkFile("the dashboard's page", dashboardAssetsFS, "dashboard.html"),
		checkFile("the docs", docsFS, "index.md"))
}

func checkFile(what string, files fs.FS, name string) error {
	err := errors.New("nothing was handed in")
	if files != nil {
		_, err = fs.Stat(files, name)
	}
	if err != nil {
		return fmt.Errorf("this program was built without %s, so the daemon can't start; use `tclaude agentd serve` or `tclaude-agentd serve` (in the code: take the command from pkg/claude/daemon, not from agentd): %w", what, err)
	}
	return nil
}
