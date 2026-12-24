//go:build !windows

package session

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/spf13/cobra"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// Claude Code draws images with the kitty graphics protocol. Inside tmux it
// decides once, at startup, by asking tmux what terminal is attached. A
// tclaude agent starts before any terminal attaches, so with
// features.terminal_images on the launch attaches a short-lived tmux client
// that answers as kitty. tmux reports its most recent client, so a web terminal
// that attaches while the agent starts (an open tab after a restart) answers
// the same: it draws what Claude Code sends (dashboard/js/terminal-images.js).

const (
	// Claude Code accepts only a real terminal's name with a version, so the
	// probe names the kitty release whose protocol the web terminal follows.
	imageProbeTerminal = "kitty(0.42.0)"
	// How long a launch waits for the probe before starting the harness anyway.
	imageProbeAttachWait = 1500 * time.Millisecond
	// The probe leaves this long after the harness has drawn its screen, or
	// after imageProbeMax if it never does.
	imageProbeSettle = 3 * time.Second
	imageProbeMax    = 30 * time.Second
	imageProbePoll   = 100 * time.Millisecond
)

// terminalImagesEnabledFn is the seam tests use to pin the opt-in.
var terminalImagesEnabledFn = func() bool {
	cfg, _ := config.Load()
	return cfg.TerminalImagesEnabled()
}

// startImageProbeFn starts the probe client in its own process, so it outlives
// this launch command.
var startImageProbeFn = func(tmuxSession string) error {
	cmd := exec.Command(clcommon.SelfTclaudePath(), "session", "image-probe", tmuxSession)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// enableTerminalImages prepares a launched, still gated pane for Claude Code's
// images. Best-effort: on any failure the agent simply starts without them.
// A launch that attaches the operator's own terminal is left to that terminal.
func enableTerminalImages(tmuxSession string, h *harness.Harness, detached bool) {
	if !detached || h == nil || h.Name != harness.DefaultName || !terminalImagesEnabledFn() {
		return
	}
	// Claude Code requires focus events to draw in tmux: it resends its images
	// when a terminal attaches. This is a tmux server option, and stays on.
	if err := clcommon.TmuxRun("set-option", "-s", "focus-events", "on"); err != nil {
		slog.Warn("terminal images: tmux focus events unavailable", "tmux_session", tmuxSession, "error", err)
		return
	}
	if err := startImageProbeFn(tmuxSession); err != nil {
		slog.Warn("terminal images: probe did not start", "tmux_session", tmuxSession, "error", err)
		return
	}
	for deadline := time.Now().Add(imageProbeAttachWait); time.Now().Before(deadline); time.Sleep(imageProbePoll / 4) {
		out, err := clcommon.TmuxOutput("list-clients", "-t", clcommon.ExactTarget(tmuxSession), "-F", "#{client_termtype}")
		if err == nil && strings.Contains(string(out), imageProbeTerminal) {
			return
		}
	}
	slog.Warn("terminal images: probe not attached in time; the agent may start without images", "tmux_session", tmuxSession)
}

// onlyImageProbeAttached reports whether tmuxSession has clients and every one
// is an image probe, which must not make the session look taken.
func onlyImageProbeAttached(tmuxSession string) bool {
	out, err := clcommon.TmuxOutput("list-clients", "-t", clcommon.ExactTarget(tmuxSession), "-F", clcommon.TmuxViewerTTYFormat)
	return err == nil && len(out) > 0 && strings.TrimSpace(string(out)) == ""
}

func imageProbeCmd() *cobra.Command {
	return &cobra.Command{Use: "image-probe TMUX_SESSION", Hidden: true, Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return runImageProbe(args[0]) },
	}
}

// runImageProbe attaches to tmuxSession as a kitty terminal until the harness
// has asked about it. Read-only and ignore-size: it never types or resizes.
func runImageProbe(tmuxSession string) error {
	size := &pty.Winsize{Cols: clcommon.CanonicalAgentPaneWidth, Rows: clcommon.CanonicalAgentPaneHeight}
	// tmux sizes a window by an ignore-size client when it is the only one, so
	// the probe must be exactly as large as the window plus its status line.
	if out, err := clcommon.TmuxOutput("display-message", "-p", "-t", clcommon.ExactTarget(tmuxSession)+":",
		"#{window_width} #{window_height} #{status}"); err == nil {
		var cols, rows, statusRows int
		var status string
		if n, _ := fmt.Sscan(string(out), &cols, &rows, &status); n == 3 && cols > 0 && rows > 0 {
			if status == "on" {
				statusRows = 1
			} else if status != "off" {
				_, _ = fmt.Sscan(status, &statusRows)
			}
			size = &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows + statusRows)}
		}
	}
	cmd := clcommon.TmuxCommand("attach-session", "-f", "ignore-size,read-only", "-t", clcommon.ExactTarget(tmuxSession))
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "TMUX=") && !strings.HasPrefix(v, "TERM=") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "TERM=xterm-256color")
	f, tty, err := pty.Open()
	if err != nil {
		return err
	}
	defer func() { _ = tty.Close() }()
	if err := pty.Setsize(f, size); err != nil {
		_ = f.Close()
		return err
	}
	// Named before it attaches, so no one ever takes it for a viewer. Cleared
	// at the end, since a later terminal can get the same tty.
	target := clcommon.ExactTarget(tmuxSession) + ":"
	if err := clcommon.TmuxRun("set-option", "-t", target, clcommon.TmuxImageProbeOption, tty.Name()); err != nil {
		_ = f.Close()
		return err
	}
	defer func() {
		// A restarted agent's own probe may have named itself here since.
		out, err := clcommon.TmuxOutput("display-message", "-p", "-t", target, "#{"+clcommon.TmuxImageProbeOption+"}")
		if err == nil && strings.TrimSpace(string(out)) == tty.Name() {
			_ = clcommon.TmuxRun("set-option", "-u", "-t", target, clcommon.TmuxImageProbeOption)
		}
	}()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		_ = f.Close()
		return err
	}
	go answerTerminalName(f)
	// Not the end of the output: the tty stays open here past the client.
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	waitForImageProbe(exited, func() bool {
		out, err := clcommon.TmuxOutput("display-message", "-p", "-t", clcommon.ExactTarget(tmuxSession)+":", "#{alternate_on}")
		return err == nil && strings.TrimSpace(string(out)) == "1"
	}, time.After(imageProbeMax), time.After)
	// Hanging up detaches just this client.
	_ = cmd.Process.Signal(syscall.SIGHUP)
	_ = f.Close()
	<-exited
	return nil
}

// waitForImageProbe returns once the client is gone, limit has fired, or
// imageProbeSettle after drawn first reports the harness's screen.
func waitForImageProbe(exited <-chan struct{}, drawn func() bool, limit <-chan time.Time, after func(time.Duration) <-chan time.Time) {
	for !drawn() {
		select {
		case <-exited:
			return
		case <-limit:
			return
		case <-after(imageProbePoll):
		}
	}
	select {
	case <-exited:
	case <-limit:
	case <-after(imageProbeSettle):
	}
}

// TerminalNameAnswer watches a tmux client's output for its one XTVERSION query
// (CSI > q, or CSI > 0 q) and gives the reply that names a kitty terminal.
type TerminalNameAnswer struct {
	tail []byte
	done bool
}

// Feed returns the reply to write to the client when output completes the
// query, nil otherwise.
func (a *TerminalNameAnswer) Feed(output []byte) []byte {
	if a.done {
		return nil
	}
	seen := append(a.tail, output...)
	if bytes.Contains(seen, []byte("\x1b[>q")) || bytes.Contains(seen, []byte("\x1b[>0q")) {
		a.done, a.tail = true, nil
		return []byte("\x1bP>|" + imageProbeTerminal + "\x1b\\")
	}
	// A query split across reads: keep one byte less than the longest.
	a.tail = append([]byte(nil), seen[max(0, len(seen)-4):]...)
	return nil
}

// answerTerminalName discards the client's output until it ends, answering its
// terminal name query.
func answerTerminalName(rw interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
}) {
	buf := make([]byte, 32*1024)
	var name TerminalNameAnswer
	for {
		n, err := rw.Read(buf)
		if reply := name.Feed(buf[:max(n, 0)]); reply != nil {
			_, _ = rw.Write(reply)
		}
		if err != nil {
			return
		}
	}
}
