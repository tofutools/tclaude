package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	relayHardStopHelperEnv = "TCLAUDE_TEST_RELAY_HARD_STOP_HELPER"
	relayHardStopArmedEnv  = "TCLAUDE_TEST_RELAY_HARD_STOP_ARMED"
)

// A pane hard stop (tmux's SIGHUP) must end the relay promptly whatever it is
// doing: while it is still starting the sandbox (it used to sit buffered until
// the main loop, so a blocked start-up ignored tmux's kill-session), and once
// the sandbox is pinned, when the relay must also kill it itself rather than
// trust --die-with-parent (bubblewrap 0.11 leaves the command running) — both
// before the sandbox's setsid (no process group of its own yet) and after it.
func TestTclaudeLayerWinchRelayHardStop(t *testing.T) {
	if os.Getenv(relayHardStopHelperEnv) == "1" {
		armed := os.Getenv(relayHardStopArmedEnv)
		sandboxTeardownArmedForTest = func() { _ = os.WriteFile(armed, nil, 0o600) }
		cmd := tclaudeLayerWinchRelayCmd()
		cmd.SetArgs([]string{"--", os.Getenv(relayHardStopHelperEnv + "_BWRAP")})
		_ = cmd.Execute()
		os.Exit(99) // Run always exits itself
	}

	// A fake bubblewrap reports its child (fd 3) like the real one, and
	// sets no parent-death signal on it, like bubblewrap 0.11. It records the
	// pid it reported; `exec setsid` keeps that pid (a background job is not
	// a group leader, so setsid(1) does not fork).
	reportChild := func(beforeSetsid string) string {
		return "(" + beforeSetsid + "exec setsid sleep 30) &\n" +
			"printf '{\"child-pid\":%d}\\n' $! >&3\nexec 3>&-\necho $! > \"$PIDFILE\"\nwait\n"
	}
	for _, tc := range []struct {
		name   string
		script string
		// waitArmed: signal once the relay has pinned the child and armed its
		// teardown; otherwise as soon as the fake bubblewrap runs.
		waitArmed bool
		// waitSetsid: and once the child leads its own session and group.
		waitSetsid bool
	}{{
		// Never reports its child: the relay is blocked in start-up and
		// has caught nothing yet, so the signal must still kill it.
		name:   "during start-up",
		script: "echo $$ > \"$PIDFILE\"\nexec sleep 30\n",
	}, {
		// Pinned, but bubblewrap's --new-session has not run setsid yet:
		// the child has no process group of its own to signal.
		name:      "before the sandbox's setsid",
		script:    reportChild("sleep 2; "),
		waitArmed: true,
	}, {
		name:       "while running",
		script:     reportChild(""),
		waitArmed:  true,
		waitSetsid: true,
	}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			pidFile := filepath.Join(root, "pid")
			armedFile := filepath.Join(root, "armed")
			fakeBwrap := filepath.Join(root, "fake-bwrap")
			require.NoError(t, os.WriteFile(fakeBwrap, []byte("#!/bin/sh\n"+tc.script), 0o700))

			relay := exec.Command(os.Args[0], "-test.run=^TestTclaudeLayerWinchRelayHardStop$")
			relay.Env = append(os.Environ(),
				relayHardStopHelperEnv+"=1",
				relayHardStopHelperEnv+"_BWRAP="+fakeBwrap,
				relayHardStopArmedEnv+"="+armedFile,
				"PIDFILE="+pidFile)
			relay.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			require.NoError(t, relay.Start())
			exited := make(chan error, 1)
			go func() { exited <- relay.Wait() }()

			// The process the sandbox command stands for: the fake
			// bubblewrap itself in start-up, its reported child otherwise.
			var pid int
			require.Eventually(t, func() bool {
				raw, err := os.ReadFile(pidFile)
				pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
				return err == nil && pid > 0
			}, 10*time.Second, 10*time.Millisecond, "the fake bubblewrap did not start")
			if tc.waitArmed {
				require.Eventually(t, func() bool { _, err := os.Stat(armedFile); return err == nil },
					10*time.Second, 10*time.Millisecond, "the relay never armed its hard-stop teardown")
			}
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
			if tc.waitSetsid {
				require.Eventually(t, func() bool { return smokeProcessLeadsSession(pid) },
					10*time.Second, 10*time.Millisecond, "the sandbox child never ran setsid")
			}

			require.NoError(t, relay.Process.Signal(syscall.SIGHUP))
			select {
			case err := <-exited:
				var exitErr *exec.ExitError
				require.ErrorAs(t, err, &exitErr, "a hard-stopped relay does not exit cleanly")
			case <-time.After(10 * time.Second):
				_ = syscall.Kill(-relay.Process.Pid, syscall.SIGKILL)
				t.Fatal("the relay ignored the pane's SIGHUP")
			}
			if tc.waitArmed {
				require.Eventually(t, func() bool { return smokeProcessDead(pid) }, 5*time.Second, 10*time.Millisecond,
					"the relay must kill the sandbox on a hard stop; still running:\n%s", smokeProcessReport(pid))
			}
		})
	}
}

// smokeProcessStatField returns field n (0-based) of /proc/<pid>/stat after
// the command name: 0 is the state, 1 the ppid, 2 the pgrp, 3 the session.
func smokeProcessStatField(pid, n int) (string, bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", false
	}
	s := string(raw)
	fields := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	if n >= len(fields) {
		return "", false
	}
	return fields[n], true
}

// smokeProcessLeadsSession reports whether pid has called setsid.
func smokeProcessLeadsSession(pid int) bool {
	sid, ok := smokeProcessStatField(pid, 3)
	return ok && sid == strconv.Itoa(pid)
}
