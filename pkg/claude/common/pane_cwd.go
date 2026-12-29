package common

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// tmuxEscapedDollar is what tmux 3.4 (Ubuntu 24.04) prints for a $ that a name
// follows: with a backslash before it, though the value holds none.
var tmuxEscapedDollar = regexp.MustCompile(`\\(\$[A-Za-z_{])`)

// TmuxText returns the value that tmux printed as printed. length is the
// value's length in bytes as tmux gives it (#{n:name}): only when the text
// without tmux's own backslashes has it are they taken away.
func TmuxText(printed, length string) string {
	plain := tmuxEscapedDollar.ReplaceAllString(printed, "$1")
	if n, err := strconv.Atoi(strings.TrimSpace(length)); err == nil && len(plain) == n {
		return plain
	}
	return printed
}

// LivePaneCwd returns tmux's view of a live pane process's physical working
// directory. It follows the cwd inode the pane actually entered rather than a
// launch pathname whose symlink may have been retargeted later.
func LivePaneCwd(tmuxSession string) (string, error) {
	out, err := TmuxOutput("display-message", "-p", "-t", ExactTarget(tmuxSession)+":", "#{pane_current_path}")
	if err != nil {
		return "", fmt.Errorf("query live pane working directory: %w", err)
	}
	cwd := strings.TrimSpace(string(out))
	if tmuxEscapedDollar.MatchString(cwd) {
		if length, err := TmuxOutput("display-message", "-p", "-t", ExactTarget(tmuxSession)+":", "#{n:pane_current_path}"); err == nil {
			cwd = TmuxText(cwd, string(length))
		}
	}
	if cwd == "" || !filepath.IsAbs(cwd) {
		return "", fmt.Errorf("query live pane working directory: tmux returned %q", cwd)
	}
	physical, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", fmt.Errorf("resolve live pane working directory %s: %w", cwd, err)
	}
	info, err := os.Stat(physical)
	if err != nil {
		return "", fmt.Errorf("stat live pane working directory %s: %w", physical, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("live pane working directory is not a directory: %s", physical)
	}
	return physical, nil
}
