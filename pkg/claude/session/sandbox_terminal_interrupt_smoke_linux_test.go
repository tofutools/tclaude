package session

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/require"
	"golang.org/x/term"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
)

const (
	terminalInterruptSmokeHarnessEnv = "TCLAUDE_TEST_TERMINAL_INTERRUPT_SMOKE_HARNESS"
	terminalInterruptSmokeLogEnv     = "TCLAUDE_TEST_TERMINAL_INTERRUPT_SMOKE_LOG"
)

// TestTclaudeLayerTerminalInterruptSmoke runs the real pane chain under real
// bubblewrap: bash (the pane's session leader, as tmux starts it) -> the built
// tclaude's winch relay -> bwrap --die-with-parent --new-session -> a fake TUI
// harness that quits on a double ^C, as Claude Code does.
//
// tclaude's soft exit sends a harness more ^C presses than it needs. The ones
// after the harness has restored cooked mode used to become a terminal SIGINT
// to the pane's foreground group (every wrapper, never the harness, which has
// its own session): the wrappers died, the pane closed, and --die-with-parent
// SIGKILLed the harness while it was still running its SessionEnd hooks. Here
// the harness must instead finish its shutdown and exit by itself, and only
// then the pane command. The same run checks that an interactive ^C still
// reaches the harness and that a resize still crosses the relay.
func TestTclaudeLayerTerminalInterruptSmoke(t *testing.T) {
	if os.Getenv(terminalInterruptSmokeHarnessEnv) == "1" {
		runTerminalInterruptSmokeHarness()
		return
	}
	if os.Getenv("TCLAUDE_SANDBOX_V2_SMOKE") != "1" {
		t.Skip("set TCLAUDE_SANDBOX_V2_SMOKE=1 on an unsandboxed Linux host with bubblewrap")
	}
	tclaudeBinary := strings.TrimSpace(os.Getenv(smokeTclaudeBinaryEnv))
	require.NotEmpty(t, tclaudeBinary, "set TCLAUDE_SANDBOX_V2_TCLAUDE_BINARY to the current built tclaude binary")
	tclaudeBinary, err := filepath.Abs(tclaudeBinary)
	require.NoError(t, err)
	bwrap, err := exec.LookPath("bwrap")
	require.NoError(t, err)
	testBinary, err := filepath.Abs(os.Args[0])
	require.NoError(t, err)

	root := t.TempDir()
	logPath := filepath.Join(root, "timeline.log")
	require.NoError(t, os.WriteFile(logPath, nil, 0o600))
	t.Setenv("HOME", root)

	q := clcommon.ShellQuoteArg
	harness := strings.Join([]string{
		"env", q(terminalInterruptSmokeHarnessEnv + "=1"), q(terminalInterruptSmokeLogEnv + "=" + logPath),
		q(testBinary), q("-test.run=^TestTclaudeLayerTerminalInterruptSmoke$"),
	}, " ")
	pane := strings.Join([]string{
		q(tclaudeBinary), "session", tclaudeLayerWinchRelayCommand, "--",
		q(bwrap), "--die-with-parent", "--new-session", "--ro-bind", "/", "/",
		"--dev", "/dev", "--proc", "/proc", "--bind", q(root), q(root), "--",
		harness,
	}, " ")
	// Not exec: like a tmux pane's launch script, bash stays the session
	// leader and waits on the wrapper chain.
	cmd := exec.Command("/bin/bash", "-c", pane+"; echo \"pane-command-exited rc=$?\" >> "+q(logPath))
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 30, Cols: 120})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ptmx.Close() })
	go func() { _, _ = io.Copy(io.Discard, ptmx) }()
	exited := make(chan error, 1)
	var reaped atomic.Bool
	go func() {
		err := cmd.Wait()
		reaped.Store(true)
		exited <- err
	}()
	t.Cleanup(func() {
		if !reaped.Load() {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	})

	timeline := func() string {
		raw, _ := os.ReadFile(logPath)
		return string(raw)
	}
	waitFor := func(what string) {
		t.Helper()
		require.Eventually(t, func() bool { return strings.Contains(timeline(), what) },
			15*time.Second, 20*time.Millisecond, "waiting for %q; timeline:\n%s", what, timeline())
	}
	ctrlC := func() {
		t.Helper()
		_, err := ptmx.Write([]byte{0x03})
		require.NoError(t, err)
	}

	waitFor("harness ready 120x30")

	ctrlC()
	waitFor("harness got ctrl-c 1")

	require.NoError(t, pty.Setsize(ptmx, &pty.Winsize{Rows: 40, Cols: 100}))
	waitFor("harness resized 100x40")

	// The soft-exit ladder's cadence: the second press quits the harness,
	// the rest land on a terminal it has already restored to cooked mode.
	const gap = 330 * time.Millisecond
	time.Sleep(gap)
	ctrlC()
	waitFor("harness quitting")
	for range 2 {
		time.Sleep(gap)
		ctrlC()
	}

	select {
	case err := <-exited:
		require.NoError(t, err, "the pane command must exit cleanly; timeline:\n%s", timeline())
	case <-time.After(20 * time.Second):
		t.Fatalf("the pane command did not exit; timeline:\n%s", timeline())
	}
	got := timeline()
	require.Contains(t, got, "harness finished its shutdown", "the harness was killed mid-shutdown:\n%s", got)
	require.Contains(t, got, "pane-command-exited rc=0", "timeline:\n%s", got)
	require.Less(t, strings.Index(got, "harness finished its shutdown"), strings.Index(got, "pane-command-exited"),
		"the pane must outlive the harness's shutdown:\n%s", got)
}

// runTerminalInterruptSmokeHarness is the fake TUI inside bubblewrap. It only
// ever leaves by finishing its own shutdown, so a timeline without the
// "finished" line means something killed it.
func runTerminalInterruptSmokeHarness() {
	logf := func(format string, args ...any) {
		f, err := os.OpenFile(os.Getenv(terminalInterruptSmokeLogEnv), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			os.Exit(3)
		}
		_, _ = fmt.Fprintf(f, format+"\n", args...)
		_ = f.Close()
	}
	fd := int(os.Stdin.Fd())
	saved, err := term.MakeRaw(fd)
	if err != nil {
		logf("harness raw mode: %v", err)
		os.Exit(3)
	}
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	go func() {
		for range winch {
			if w, h, err := term.GetSize(fd); err == nil {
				logf("harness resized %dx%d", w, h)
			}
		}
	}()
	w, h, _ := term.GetSize(fd)
	logf("harness ready %dx%d", w, h)

	presses := 0
	buf := make([]byte, 1)
	for presses < 2 {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			logf("harness stdin: %v", err)
			os.Exit(3)
		}
		if n == 1 && buf[0] == 0x03 {
			presses++
			logf("harness got ctrl-c %d", presses)
		}
	}
	_ = term.Restore(fd, saved)
	logf("harness quitting")
	// Stand-in for SessionEnd hooks: long enough for the remaining presses
	// to land while the harness is still shutting down.
	time.Sleep(1500 * time.Millisecond)
	logf("harness finished its shutdown")
	os.Exit(0)
}
