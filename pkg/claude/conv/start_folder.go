package conv

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/term"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/resumeprovenance"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// resumeStartFolder is where convID's last start was, if a sandbox holds the next one,
// and where that leads now if that's elsewhere. Without a sandbox, or if no start
// recorded a folder or it is gone, was is "".
func resumeStartFolder(convID, harnessName string) (was, now string, err error) {
	profile, err := db.ConversationResumeProfileForConv(convID)
	if err != nil || profile == nil {
		return "", "", err
	}
	recorded, err := resumeprovenance.Decode(profile.ResumeProvenance)
	if err != nil {
		return "", "", nil // no start recorded it
	}
	was = recorded.Cwd.Path
	if info, err := os.Stat(was); err != nil || !info.IsDir() {
		return "", "", nil
	}
	folder, elsewhere := session.StartFolderNow(was)
	h, err := harness.Resolve(harnessName)
	if err != nil {
		return "", "", err
	}
	implementation, err := resumeSandboxImplementation(convID)
	if err != nil {
		return "", "", err
	}
	if !session.SandboxHolds(h, resumeHarnessBuiltinMode(convID), implementation, folder) {
		return "", "", nil
	}
	if elsewhere {
		now = folder
	}
	return was, now, nil
}

// askStartFolder asks about a changed start folder, unless accepted is the one it
// leads to. It returns the folder to start in, and whether to start.
func askStartFolder(rc *resolvedConv, accepted string, in io.Reader, terminal bool, out io.Writer) (string, bool, error) {
	was, now, err := resumeStartFolder(rc.ConvID, rc.Harness)
	if err != nil {
		return "", false, err
	}
	switch {
	case was == "":
		return rc.ProjectPath, true, nil
	case now == "":
		return was, true, nil
	}
	if h, err := harness.Resolve(rc.Harness); err != nil {
		return "", false, err
	} else if tied := session.StartFolderTied(h); tied != "" {
		return "", false, fmt.Errorf("the start folder leads elsewhere now: it was %s, now it leads to %s. %s", session.PathText(was), session.PathText(now), tied)
	}
	if accepted != "" && filepath.Clean(accepted) == now {
		return now, true, nil
	}
	question := session.StartFolderQuestion{Who: "The conversation", Was: was, Now: now, Again: "tclaude conv resume -g " + rc.ConvID}
	if !question.Ask(in, terminal, out) {
		return "", false, nil
	}
	// The yes is for the folder that was shown.
	if _, again, err := resumeStartFolder(rc.ConvID, rc.Harness); err != nil {
		return "", false, err
	} else if again != now {
		return "", false, errors.New("the start folder changed again meanwhile, so nothing was started; resume once more")
	}
	return now, true, nil
}

func stdinIsTerminal() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
