package agent

import (
	"fmt"
	"io"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common/termtext"
)

// printGitLeftOut says which hooks and filters of the repository did not run in the new worktree.
// The names come from the repository.
func printGitLeftOut(w io.Writer, left agentwire.GitLeftOut) {
	if len(left.Programs) == 0 {
		if left.Count > 0 {
			fmt.Fprintf(w, "  Left out: %d of the repository's hooks and filters: they run only once the operator of its machine allows them\n", left.Count)
		}
		return
	}
	const shown = 4
	var names []string
	for i, p := range left.Programs {
		if i == shown {
			names = append(names, fmt.Sprintf("%d more", len(left.Programs)-shown))
			break
		}
		name := []rune(termtext.Line(p.Name))
		if len(name) > 80 {
			name = append(name[:80:80], '…')
		}
		names = append(names, string(name))
	}
	fmt.Fprintf(w, "  Left out: %s: hooks and filters of a repository run only once the operator allows them\n", strings.Join(names, ", "))
	if left.AllowURL != "" {
		fmt.Fprintf(w, "            The operator can look at them and allow them in the dashboard: %s\n", left.AllowURL)
	} else {
		fmt.Fprintln(w, "            The operator can look at them and allow them in the dashboard, under Config, Git.")
	}
}
