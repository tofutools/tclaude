package agentd

import (
	"bytes"
	"errors"
	"os/exec"
	"strings"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/tmuxctl"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// tmuxOutputWithTimeout runs a tmux command under tmuxCommandTimeout and
// returns its stdout. The read twin of runTmuxCommand, for the probes the
// lifecycle paths make while a request is blocked on them.
func tmuxOutputWithTimeout(args ...string) ([]byte, error) {
	if out, err, ok := clcommon.TryTmuxControl(args...); ok {
		return out, err
	}
	cmd := clcommon.TmuxCommand(args...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := core.RunCommandWithTimeout(cmd, core.TmuxCommandTimeout); err != nil {
		return nil, err
	}
	return stdout.Bytes(), nil
}

// liveTmuxSessionsWithTimeout returns one batch liveness snapshot under the
// same subprocess deadline as the nudge path. Snapshot-shaped delivery (cron
// group fan-out) must not fork one has-session command per recipient, and a
// wedged tmux server must not hold cronAuthorityMu forever.
func liveTmuxSessionsWithTimeout() (map[string]struct{}, error) {
	var stdout bytes.Buffer
	if out, err, ok := clcommon.TryTmuxControl("list-sessions", "-F", "#{session_name}"); ok && err == nil {
		stdout.Write(out)
	} else if err := core.RunCommandWithTimeout(func() *exec.Cmd {
		cmd := clcommon.TmuxCommand("list-sessions", "-F", "#{session_name}")
		cmd.Stdout = &stdout
		return cmd
	}(), core.TmuxCommandTimeout); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			// tmux exits non-zero when no server exists. That is the normal
			// all-offline state, matching common.LiveTmux.ListSessions.
			return map[string]struct{}{}, nil
		}
		return nil, err
	}
	alive := map[string]struct{}{}
	for line := range strings.SplitSeq(stdout.String(), "\n") {
		if name := strings.TrimSpace(line); name != "" && name != tmuxctl.SessionName {
			alive[name] = struct{}{}
		}
	}
	return alive, nil
}
