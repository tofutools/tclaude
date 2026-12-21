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

const relayHardStopHelperEnv = "TCLAUDE_TEST_RELAY_HARD_STOP_HELPER"

// A pane hard stop (tmux's SIGHUP) must end the relay promptly whatever it is
// doing: while it is still starting the sandbox (it used to sit buffered until
// the main loop, so a blocked start-up ignored tmux's kill-session), and once
// the sandbox runs, when it must also kill the sandbox itself rather than
// trust --die-with-parent (bubblewrap 0.11 leaves the command running).
func TestTclaudeLayerWinchRelayHardStop(t *testing.T) {
	if os.Getenv(relayHardStopHelperEnv) == "1" {
		cmd := tclaudeLayerWinchRelayCmd()
		cmd.SetArgs(append([]string{"--"}, strings.Fields(os.Getenv(relayHardStopHelperEnv+"_ARGV"))...))
		_ = cmd.Execute()
		os.Exit(99) // Run always exits itself
	}

	for _, tc := range []struct {
		name string
		// The fake bubblewrap. It records the pid the test checks in $PIDFILE.
		script string
		// Whether the recorded process must be killed by the relay.
		mustKill bool
	}{
		{
			// Never reports its child: the relay is blocked in start-up.
			name:   "during start-up",
			script: "echo $$ > \"$PIDFILE\"\nexec sleep 30\n",
		},
		{
			// Reports a child in its own session and sets no parent-death
			// signal on it, like bubblewrap 0.11.
			name:     "while running",
			script:   "setsid sleep 30 &\nchild=$!\nprintf '{\"child-pid\":%d}\\n' \"$child\" >&3\nexec 3>&-\necho \"$child\" > \"$PIDFILE\"\nwait\n",
			mustKill: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			pidFile := filepath.Join(root, "pid")
			fakeBwrap := filepath.Join(root, "fake-bwrap")
			require.NoError(t, os.WriteFile(fakeBwrap, []byte("#!/bin/sh\n"+tc.script), 0o700))

			relay := exec.Command(os.Args[0], "-test.run=^TestTclaudeLayerWinchRelayHardStop$")
			relay.Env = append(os.Environ(),
				relayHardStopHelperEnv+"=1",
				relayHardStopHelperEnv+"_ARGV="+fakeBwrap,
				"PIDFILE="+pidFile)
			relay.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			require.NoError(t, relay.Start())
			exited := make(chan error, 1)
			go func() { exited <- relay.Wait() }()

			var pid int
			require.Eventually(t, func() bool {
				raw, err := os.ReadFile(pidFile)
				pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
				return err == nil && pid > 0
			}, 10*time.Second, 10*time.Millisecond, "the fake bubblewrap did not start")
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

			require.NoError(t, relay.Process.Signal(syscall.SIGHUP))
			select {
			case err := <-exited:
				var exitErr *exec.ExitError
				require.ErrorAs(t, err, &exitErr, "a hard-stopped relay does not exit cleanly")
			case <-time.After(10 * time.Second):
				_ = syscall.Kill(-relay.Process.Pid, syscall.SIGKILL)
				t.Fatal("the relay ignored the pane's SIGHUP")
			}
			if tc.mustKill {
				require.Eventually(t, func() bool { return smokeProcessDead(pid) }, 5*time.Second, 10*time.Millisecond,
					"the relay must kill the sandbox on a hard stop; still running:\n%s", smokeProcessReport(pid))
			}
		})
	}
}
