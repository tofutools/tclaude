package session

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/harness"
)

const terminalInterruptsHelperEnv = "TCLAUDE_TEST_TERMINAL_INTERRUPTS_HELPER"

// A pane wrapper must outlive a terminal ^C or ^\ (they belong to the
// harness), yet hand its own child the default dispositions: SIG_IGN would be
// inherited by the harness and every tool it runs.
func TestSurvivePaneTerminalInterrupts(t *testing.T) {
	if os.Getenv(terminalInterruptsHelperEnv) == "1" {
		runTerminalInterruptsHelper()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSurvivePaneTerminalInterrupts$")
	cmd.Env = append(os.Environ(), terminalInterruptsHelperEnv+"=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "the wrapper died of its own terminal interrupt: %s", out)
	assert.Contains(t, string(out), "child-killed-by-SIGINT")
	assert.Contains(t, string(out), "wrapper-survived")
}

func runTerminalInterruptsHelper() {
	undo := survivePaneTerminalInterrupts()
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGQUIT} {
		_ = syscall.Kill(os.Getpid(), sig)
	}
	child := exec.Command("/bin/sh", "-c", `kill -INT $$; sleep 5`)
	err := child.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if st, ok := exitErr.Sys().(syscall.WaitStatus); ok && st.Signaled() && st.Signal() == syscall.SIGINT {
			_, _ = os.Stdout.WriteString("child-killed-by-SIGINT\n")
		}
	}
	// Signal delivery is asynchronous; give a pending one time to land
	// before declaring survival. Surviving is the assertion: a delivered
	// default SIGINT/SIGQUIT would end this process with no output.
	time.Sleep(100 * time.Millisecond)
	undo()
	_, _ = os.Stdout.WriteString("wrapper-survived\n")
	os.Exit(0)
}

// Bubblewrap catches no signals itself, so in the pane's foreground group a
// terminal ^C would kill it and --die-with-parent would SIGKILL the harness.
// The relay starts it in a process group of its own.
func TestTclaudeLayerWinchRelayStartsBwrapOutsideThePaneGroup(t *testing.T) {
	root := t.TempDir()
	report := root + "/pgid"
	fakeBwrap := root + "/fake-bwrap"
	require.NoError(t, os.WriteFile(fakeBwrap, []byte(
		"#!/bin/sh\necho \"$$ $(cut -d' ' -f5 /proc/$$/stat)\" > '"+report+"'\nexit 0\n"), 0o700))

	code, err := runTclaudeLayerWinchRelay([]string{fakeBwrap}, make(chan os.Signal), tclaudeLayerRelayOptions{})
	require.NoError(t, err)
	require.Zero(t, code)
	raw, err := os.ReadFile(report)
	require.NoError(t, err)
	fields := strings.Fields(string(raw))
	require.Len(t, fields, 2, "fake bwrap report %q", raw)
	pid, _ := strconv.Atoi(fields[0])
	pgid, _ := strconv.Atoi(fields[1])
	assert.Equal(t, pid, pgid, "bubblewrap leads its own process group")
	assert.NotEqual(t, syscall.Getpgrp(), pgid, "and is not in the relay's (the pane's) group")
}

// The filtered-network gateway runs in the foreground beside the relay. It
// must die with the relay, and stay out of the pane's foreground group, where
// the soft exit's extra ^C would kill it and take the sandbox down fail-closed.
func TestFilteredNetworkPastaLeavesThePaneGroup(t *testing.T) {
	attr := filteredNetworkPastaProcAttr()
	assert.True(t, attr.Setpgid, "pasta must not share the pane's foreground process group")
	assert.Equal(t, syscall.SIGKILL, attr.Pdeathsig, "and must still die with the relay")
}

// Only a harness whose descriptor asks for it gets terminal interrupts
// forwarded into the sandbox. For a TUI harness that would bring back the bug
// the wrappers' survival fixes: tclaude's soft exit killing it mid-shutdown.
func TestTclaudeLayerForwardsTerminalInterruptsOnlyForTheShell(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := filepath.Join(home, "work")
	require.NoError(t, os.MkdirAll(cwd, 0o700))
	for _, name := range harness.Names() {
		spec, err := BuildTclaudeLayerLaunchSpec(TclaudeLayerLaunchInput{HarnessName: name, Cwd: cwd})
		if err != nil {
			t.Logf("%s: no tclaude-layer launch spec here (%v)", name, err)
			continue
		}
		got, err := WrapTclaudeLayerSpec("/usr/bin/bwrap", spec, "exec harness")
		require.NoError(t, err, name)
		h, _ := harness.Get(name)
		if name == harness.ShellName {
			assert.Contains(t, got, tclaudeLayerForwardInterruptsFlag, "the shell's one-shot command has nothing else reading ^C")
			continue
		}
		assert.False(t, h.ForwardTerminalInterruptsInSandbox, name)
		assert.NotContains(t, got, tclaudeLayerForwardInterruptsFlag, "%s reads ^C itself", name)
	}
}
