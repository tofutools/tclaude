package agent

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/term"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// startFolderChange is the daemon's word that an agent's start folder leads
// elsewhere now. Decide: the caller is the operator, whose yes starts it there.
type startFolderChange struct {
	Was    string `json:"was"`
	Now    string `json:"now"`
	Decide bool   `json:"decide"`
}

// startFolderPrompt is where the operator is asked about one.
type startFolderPrompt struct {
	in       io.Reader
	terminal bool
	out      io.Writer
}

func newStartFolderPrompt(in io.Reader, out io.Writer) startFolderPrompt {
	file, ok := in.(*os.File)
	return startFolderPrompt{in: in, terminal: ok && term.IsTerminal(int(file.Fd())), out: out}
}

// startInFolder runs send with the folder accepted, and again with the one that the
// operator says yes to. started is false after a no.
func (p startFolderPrompt) startInFolder(who, accepted string, send func(folder string) error) (started bool, err error) {
	if accepted != "" {
		accepted = filepath.Clean(accepted)
	}
	for {
		err := send(accepted)
		var refusal *agentwire.DaemonError
		if !errors.As(err, &refusal) || refusal.Code != "start_folder_changed" {
			return err == nil, err
		}
		var body struct {
			Change startFolderChange `json:"start_folder"`
		}
		if json.Unmarshal(refusal.Raw, &body) != nil || !body.Change.Decide {
			return false, err
		}
		question := session.StartFolderQuestion{Who: who, Was: body.Change.Was, Now: body.Change.Now, Again: "repeat the command with"}
		if !question.Ask(p.in, p.terminal, p.out) {
			return false, nil
		}
		accepted = body.Change.Now
	}
}
