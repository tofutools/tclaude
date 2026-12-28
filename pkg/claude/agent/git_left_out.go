package agent

import (
	"fmt"
	"io"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/common/termtext"
)

// printGitOutcome says what of the repository's own did not run, or failed, when the worktree was made.
// Names and output come from the repository.
func printGitOutcome(w io.Writer, out agentwire.GitOutcome) {
	printGitLeftOut(w, out)
	for _, f := range out.Failed {
		how := fmt.Sprintf("failed with exit code %d", f.ExitCode)
		if f.ExitCode < 0 {
			how = "did not run to its end"
		}
		fmt.Fprintf(w, "  Failed:   the %s %s %s. The worktree is there all the same.\n", f.Kind, shortGitName(f.Name), how)
		const shown = 20
		lines := strings.Split(strings.TrimSpace(f.Output), "\n")
		if len(lines) > shown {
			fmt.Fprintf(w, "            (the last %d of %d lines)\n", shown, len(lines))
			lines = lines[len(lines)-shown:]
		}
		for _, line := range lines {
			if line = termtext.Line(line); line != "" {
				fmt.Fprintf(w, "            | %s\n", line)
			}
		}
	}
	if out.LFSMissing {
		fmt.Fprintln(w, "  Git LFS:  its files couldn't be fetched, so the worktree has placeholders in their place.")
		if why := termtext.Line(out.LFSMissingWhy); why != "" {
			fmt.Fprintf(w, "            %s\n", why)
		}
	}
}

// printGitOutcomes says it once for members whose worktrees came out alike.
func printGitOutcomes(w io.Writer, agents []instantiateAgentResult) {
	said := map[string]bool{}
	for _, a := range agents {
		var text strings.Builder
		printGitOutcome(&text, a.GitOutcome)
		if !said[text.String()] {
			said[text.String()] = true
			fmt.Fprint(w, text.String())
		}
	}
}

func shortGitName(name string) string {
	short := []rune(termtext.Line(name))
	if len(short) > 80 {
		short = append(short[:80:80], '…')
	}
	return string(short)
}

func printGitLeftOut(w io.Writer, left agentwire.GitOutcome) {
	if len(left.Programs) == 0 {
		if left.Count > 0 {
			fmt.Fprintf(w, "  Left out: %d of the repository's hooks and filters: they run only once the operator of its machine allows them\n", left.Count)
		}
		return
	}
	const shown = 4
	var names, inCommand, lfs, unseen []string
	for _, p := range left.Programs {
		name := shortGitName(p.Name)
		switch {
		case p.NameInCommand:
			inCommand = append(inCommand, name)
		case p.Kind == gitallow.LFS && p.ID == "":
			lfs = append(lfs, name)
		case p.TooLong || p.Binary:
			unseen = append(unseen, name)
		default:
			names = append(names, name)
		}
	}
	list := func(names []string) string {
		if more := len(names) - shown; more > 0 {
			names = append(names[:shown:shown], fmt.Sprintf("%d more", more))
		}
		return strings.Join(names, ", ")
	}
	for _, never := range []struct {
		names []string
		why   string
	}{
		{inCommand, gitallow.NameInCommandText},
		{lfs, "tclaude fetches Git LFS files itself and runs no other program for it."},
		{unseen, "It's longer than 64 KiB or isn't text."},
	} {
		if len(never.names) > 0 {
			fmt.Fprintf(w, "  Left out: %s, which can't be allowed. %s\n", list(never.names), never.why)
		}
	}
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(w, "  Left out: %s: hooks and filters of a repository run only once the operator allows them\n", list(names))
	if left.AllowURL != "" {
		fmt.Fprintf(w, "            The operator can look at them and allow them in the dashboard: %s\n", left.AllowURL)
	} else {
		fmt.Fprintln(w, "            The operator can look at them and allow them in the dashboard, under Config, Git.")
	}
}
