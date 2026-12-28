//go:build !windows

package executil

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lateWriter's reader gets its first turn long after the command has ended, as on a
// stalled machine: io.Copy leaves the reading to ReadFrom.
type lateWriter struct {
	bytes.Buffer
	ended string // a file that the command makes as the last thing it does
}

const testLeftover = 50 * time.Millisecond

func (w *lateWriter) ReadFrom(r io.Reader) (int64, error) {
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(w.ended); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return 0, errors.New("the command did not end within a minute")
		}
	}
	time.Sleep(10 * testLeftover)
	return io.Copy(struct{ io.Writer }{&w.Buffer}, r)
}

// ownGroup ends at last what a test's command left behind.
func ownGroup(t *testing.T, cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	})
}

func TestRunDrained_ReadsAllOfAFinishedCommandHoweverLate(t *testing.T) {
	for name, run := range map[string]func(cmd *Cmd) error{
		"exec.Cmd": func(cmd *Cmd) error { return RunDrained(cmd.Cmd, testLeftover) },
		"Cmd":      func(cmd *Cmd) error { return cmd.RunDrained(testLeftover) },
	} {
		t.Run(name, func(t *testing.T) {
			ended := filepath.Join(t.TempDir(), "ended")
			stdout, stderr := &lateWriter{ended: ended}, &lateWriter{ended: ended}
			// Less than the smallest pipe holds, since nobody reads before the end.
			cmd := CommandContext(context.Background(), "/bin/sh", "-c", `head -c 4000 /dev/zero; printf problem >&2; : > "$0"`, ended)
			cmd.Stdout, cmd.Stderr = stdout, stderr
			require.NoError(t, run(cmd))
			assert.Equal(t, 4000, stdout.Len())
			assert.Equal(t, "problem", stderr.String())
		})
	}
}

func TestRunDrained_ALeftoverChildDoesNotHoldIt(t *testing.T) {
	for name, script := range map[string]string{
		"silent":              "printf line; sleep 60 &",
		"writing without end": "printf line; yes &",
	} {
		t.Run(name, func(t *testing.T) {
			var stdout strings.Builder
			cmd := exec.Command("/bin/sh", "-c", script)
			ownGroup(t, cmd)
			cmd.Stdout = writerFunc(func(p []byte) (int, error) {
				stdout.Write(p[:min(len(p), 100-min(100, stdout.Len()))]) // the start is enough
				return len(p), nil
			})
			started := time.Now()
			require.ErrorIs(t, RunDrained(cmd, testLeftover), exec.ErrWaitDelay)
			assert.Less(t, time.Since(started), 30*time.Second)
			assert.True(t, strings.HasPrefix(stdout.String(), "line"), stdout.String())
		})
	}
}

func TestRunDrained_ResultsAreThoseOfRun(t *testing.T) {
	run := func(stdout, stderr io.Writer, script string) error {
		cmd := exec.Command("/bin/sh", "-c", script)
		cmd.Stdout, cmd.Stderr = stdout, stderr
		return RunDrained(cmd, 30*time.Second)
	}
	var both bytes.Buffer
	require.NoError(t, run(&both, &both, "printf a; printf b >&2; (sleep 0.1; printf c) &"), "a child that ends in time is waited for")
	assert.Equal(t, "abc", both.String())

	var exit *exec.ExitError
	require.ErrorAs(t, run(&both, nil, "exit 3"), &exit)
	assert.Equal(t, 3, exit.ExitCode())

	refused := errors.New("disk full")
	require.ErrorIs(t, run(writerFunc(func([]byte) (int, error) { return 0, refused }), nil, "printf a"), refused)

	require.ErrorIs(t, RunDrained(exec.Command(filepath.Join(t.TempDir(), "none")), 0), os.ErrNotExist)
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
