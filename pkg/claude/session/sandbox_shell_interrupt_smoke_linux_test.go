package session

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/require"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// smokePane is one tmux-like pane: bash as the pty's session leader running
// the built tclaude's winch relay around real bubblewrap.
type smokePane struct {
	t      *testing.T
	ptmx   *os.File
	cmd    *exec.Cmd
	mu     sync.Mutex
	out    bytes.Buffer
	exited chan error
}

func startSmokePane(t *testing.T, root string, relayFlags, bwrapFlags []string, inner string) *smokePane {
	t.Helper()
	tclaudeBinary := strings.TrimSpace(os.Getenv(smokeTclaudeBinaryEnv))
	require.NotEmpty(t, tclaudeBinary, "set TCLAUDE_SANDBOX_V2_TCLAUDE_BINARY to the current built tclaude binary")
	tclaudeBinary, err := filepath.Abs(tclaudeBinary)
	require.NoError(t, err)
	bwrap, err := exec.LookPath("bwrap")
	require.NoError(t, err)
	q := clcommon.ShellQuoteArg
	parts := []string{q(tclaudeBinary), "session", tclaudeLayerWinchRelayCommand}
	parts = append(parts, relayFlags...)
	parts = append(parts, "--", q(bwrap), "--die-with-parent", "--new-session")
	parts = append(parts, bwrapFlags...)
	parts = append(parts, "--ro-bind", "/", "/",
		"--dev", "/dev", "--proc", "/proc", "--bind", q(root), q(root), "--",
		"/bin/sh", "-c", q(inner))
	p := &smokePane{t: t, exited: make(chan error, 1)}
	p.cmd = exec.Command("/bin/bash", "-c", strings.Join(parts, " ")+`; echo "PANE-EXIT rc=$?"; sleep 0.2`)
	p.ptmx, err = pty.StartWithSize(p.cmd, &pty.Winsize{Rows: 30, Cols: 120})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.ptmx.Close() })
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := p.ptmx.Read(buf)
			p.mu.Lock()
			p.out.Write(buf[:n])
			p.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	var reaped atomic.Bool
	go func() {
		err := p.cmd.Wait()
		reaped.Store(true)
		p.exited <- err
	}()
	t.Cleanup(func() {
		if !reaped.Load() {
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		}
	})
	return p
}

func (p *smokePane) output() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.out.String()
}

func (p *smokePane) write(s string) {
	p.t.Helper()
	_, err := io.WriteString(p.ptmx, s)
	require.NoError(p.t, err)
}

// smokePrompt is what the shell shows for the prompt smokeSetPrompt, which
// the echo of the typed line doesn't contain.
const (
	smokeSetPrompt = "PS1='PROMPT-$((6*7))> '\r"
	smokePrompt    = "PROMPT-42> "
)

// waitPrompt waits for the nth prompt: the shell is done with all before it.
func (p *smokePane) waitPrompt(nth int) {
	p.t.Helper()
	require.Eventually(p.t, func() bool { return strings.Count(p.output(), smokePrompt) >= nth },
		15*time.Second, 20*time.Millisecond, "waiting for prompt #%d; pane output:\n%s", nth, p.output())
}

func (p *smokePane) waitOutput(what string) {
	p.t.Helper()
	require.Eventually(p.t, func() bool { return strings.Contains(p.output(), what) },
		15*time.Second, 20*time.Millisecond, "waiting for %q; pane output:\n%s", what, p.output())
}

func (p *smokePane) waitExit(within time.Duration) {
	p.t.Helper()
	select {
	case <-p.exited:
	case <-time.After(within):
		p.t.Fatalf("pane did not exit within %s; output:\n%s", within, p.output())
	}
}

// TestTclaudeLayerShellInterruptSmoke: under tclaude's sandbox the shell
// harness has no controlling terminal, and the pane wrappers now survive a
// terminal ^C so tclaude's soft exit cannot kill a TUI harness mid-shutdown
// (TestTclaudeLayerTerminalInterruptSmoke). For the shell harness the relay
// forwards the ^C instead, as its descriptor asks: a running command is
// interrupted and the shell, and its pane, stay; exit and a hard stop still
// end it.
func TestTclaudeLayerShellInterruptSmoke(t *testing.T) {
	if os.Getenv("TCLAUDE_SANDBOX_V2_SMOKE") != "1" {
		t.Skip("set TCLAUDE_SANDBOX_V2_SMOKE=1 on an unsandboxed Linux host with bubblewrap")
	}
	shell, ok := harness.Get(harness.ShellName)
	require.True(t, ok)
	require.True(t, shell.ForwardTerminalInterruptsInSandbox, "the shell harness asks for forwarding")
	for _, name := range harness.Names() {
		if h, _ := harness.Get(name); name != harness.ShellName {
			require.False(t, h.ForwardTerminalInterruptsInSandbox,
				"%s must not forward terminal interrupts: a TUI harness reads ^C itself", name)
		}
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/bash")
	flags := []string{tclaudeLayerRelayInterruptFlag(true)}

	t.Run("interactive", func(t *testing.T) {
		inner := shell.Spawn.BuildCommand(harness.SpawnSpec{})
		p := startSmokePane(t, root, flags, nil, inner)
		p.write(smokeSetPrompt)
		p.waitPrompt(1)
		// The child itself says that it runs. Until its exec it still has the
		// shell's own handler for ^C, which is then lost, in any terminal.
		p.write("sh -c 'echo RUNNING-$((1+1)); exec sleep 30'; echo SLEEP-FINISHED\r")
		p.waitOutput("RUNNING-2")
		p.write("\x03")
		// The shell discards what was typed before it got to the ^C.
		p.waitPrompt(2)
		p.write("echo ALIVE-$((40+2))\r")
		p.waitOutput("ALIVE-42")
		// As a line of its own: the shell echoes the typed command line too.
		require.NotContains(t, p.output(), "\nSLEEP-FINISHED", "^C interrupted the command")
		p.waitPrompt(3)
		p.write("\x03") // at an empty prompt: harmless
		p.waitPrompt(4)
		p.write("echo STILL-$((1+1))\r")
		p.waitOutput("STILL-2")
		p.write("exit\r")
		p.waitExit(10 * time.Second)
		require.Contains(t, p.output(), "PANE-EXIT rc=0")
	})

	// Production's network-off and filtered postures add --unshare-pid: the
	// forwarded ^C then also reaches bubblewrap's PID-1 helper, which must
	// survive it (a namespace init ignores unhandled signals from outside).
	for _, posture := range []struct {
		name  string
		flags []string
	}{{"one-shot command", nil}, {"one-shot command, own PID namespace", []string{"--unshare-pid"}}} {
		t.Run(posture.name, func(t *testing.T) {
			inner := shell.Spawn.BuildCommand(harness.SpawnSpec{InitialPrompt: "sh -c 'echo STARTED; exec sleep 30'; echo ONESHOT-DONE"})
			p := startSmokePane(t, root, flags, posture.flags, inner)
			p.waitOutput("STARTED")
			p.write("\x03")
			p.waitExit(10 * time.Second)
			require.NotContains(t, p.output(), "ONESHOT-DONE", "^C interrupted the one-shot command")
			require.Contains(t, p.output(), "PANE-EXIT rc=")
			require.NotContains(t, p.output(), "PANE-EXIT rc=0", "the interrupted command reports it")
		})
	}

	t.Run("hard stop", func(t *testing.T) {
		pidFile := filepath.Join(root, "sleep.pid")
		// No --unshare-pid here: $$ must be a host pid.
		p := startSmokePane(t, root, flags, nil, "echo $$ > "+clcommon.ShellQuoteArg(pidFile)+"; exec sleep 30")
		var pid int
		require.Eventually(t, func() bool {
			raw, err := os.ReadFile(pidFile)
			pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
			return err == nil && pid > 0
		}, 15*time.Second, 20*time.Millisecond)
		// tmux's kill-session hangs the pane up: SIGHUP to its process group.
		require.NoError(t, syscall.Kill(-p.cmd.Process.Pid, syscall.SIGHUP))
		p.waitExit(10 * time.Second)
		// Dead means gone or a zombie: once killed, it waits for whichever
		// ancestor or init adopted it to reap it, and kill(pid, 0) still
		// succeeds on a zombie.
		require.Eventually(t, func() bool { return smokeProcessDead(pid) }, 5*time.Second, 20*time.Millisecond,
			"the sandboxed command must die with its pane (--die-with-parent); still running:\n%s", smokeProcessReport(pid))
	})
}

// smokeProcessDead reports whether pid is gone or a zombie.
func smokeProcessDead(pid int) bool {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	// The state follows the parenthesised command name.
	rest := string(raw[bytes.LastIndexByte(raw, ')')+1:])
	fields := strings.Fields(rest)
	return len(fields) > 0 && (fields[0] == "Z" || fields[0] == "X")
}

// smokeProcessReport describes a process that should have died, and its
// parent, for the failure message.
func smokeProcessReport(pid int) string {
	status, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return "(gone)"
	}
	var b strings.Builder
	for _, line := range strings.Split(string(status), "\n") {
		if strings.HasPrefix(line, "Name:") || strings.HasPrefix(line, "State:") ||
			strings.HasPrefix(line, "PPid:") || strings.HasPrefix(line, "NSpid:") {
			b.WriteString(line + "\n")
			if ppid, ok := strings.CutPrefix(line, "PPid:"); ok {
				comm, _ := os.ReadFile("/proc/" + strings.TrimSpace(ppid) + "/comm")
				b.WriteString("  parent: " + strings.TrimSpace(string(comm)) + "\n")
			}
		}
	}
	return b.String()
}
