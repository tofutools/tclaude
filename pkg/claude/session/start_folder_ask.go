package session

import (
	"fmt"
	"io"
	"strings"
)

// StartFolderQuestion says on the command line that who's start folder leads
// elsewhere, and asks whether to start there.
type StartFolderQuestion struct {
	Who, Was, Now string
	// Again is the command that starts it there without being asked.
	Again string
}

// Ask is true for a yes. Without a terminal it asks nothing and names the command.
func (q StartFolderQuestion) Ask(in io.Reader, terminal bool, out io.Writer) bool {
	_, _ = fmt.Fprintf(out, "%s's start folder leads elsewhere now:\n  was           %s\n  now leads to  %s\n", q.Who, PathText(q.Was), PathText(q.Now))
	if !terminal {
		_, _ = fmt.Fprintf(out, "Not started. To start in the new folder: %s --start-folder %s\n", q.Again, ShellPath(q.Now))
		return false
	}
	_, _ = fmt.Fprint(out, "Start in the new folder? [y/N] ")
	if answer := strings.ToLower(strings.TrimSpace(readLine(in))); answer == "y" || answer == "yes" {
		return true
	}
	_, _ = fmt.Fprintln(out, "Not started.")
	return false
}

// readLine reads one line and nothing after it: the next question reads on there.
func readLine(in io.Reader) string {
	var line []byte
	for next := make([]byte, 1); ; {
		n, err := in.Read(next)
		if n == 1 && next[0] == '\n' || err != nil {
			return string(line)
		}
		line = append(line, next[:n]...)
	}
}

// ShellPath is path as a word for a shell.
func ShellPath(path string) string { return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'" }
