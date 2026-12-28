package agentd

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lateOutputReader holds the readers of a command's output back, as a stalled machine does,
// until the file it names is there and the time for leftover children is long over.
var lateOutputReader atomic.Pointer[string]

// ReadFrom is what io.Copy leaves the reading of the pipe to.
func (b *boundedHeadBuffer) ReadFrom(r io.Reader) (int64, error) {
	if ended := lateOutputReader.Load(); ended != nil {
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Millisecond) {
			if _, err := os.Stat(*ended); err == nil {
				break
			}
			if time.Now().After(deadline) {
				return 0, errors.New("the command did not end within a minute")
			}
		}
		time.Sleep(nonInteractiveLeftoverTime + 500*time.Millisecond)
	}
	return io.Copy(struct{ io.Writer }{b}, r)
}

// A command that is done has all its output, however late the runner gets to read it.
func TestNonInteractiveOutputIsReadHoweverLate(t *testing.T) {
	ended := filepath.Join(t.TempDir(), "ended")
	lateOutputReader.Store(&ended)
	t.Cleanup(func() { lateOutputReader.Store(nil) })
	out, fail := executeNonInteractiveCommand(context.Background(), nonInteractiveCommand{
		Argv: []string{"/bin/sh", "-c", `printf line; printf problem >&2; : > "$0"`, ended}, Cwd: t.TempDir(),
	})
	require.Nil(t, fail)
	assert.Equal(t, nonInteractiveSpawnResult{Stdout: "line", Stderr: "problem"}, out)
}

// stoppedPane takes nothing until the test ends, as after a Ctrl-S.
type stoppedPane struct{ until chan struct{} }

func (p stoppedPane) Write(data []byte) (int, error) { <-p.until; return len(data), nil }

func TestNonInteractiveOutputIsReadBesideAStoppedPane(t *testing.T) {
	pane := stoppedPane{make(chan struct{})}
	previousOut, previousErr := paneStdout, paneStderr
	paneStdout, paneStderr = pane, pane
	t.Cleanup(func() { close(pane.until); paneStdout, paneStderr = previousOut, previousErr })
	// More than a pipe holds: the command itself waits for its output to be read.
	out, fail := executeNonInteractiveCommand(context.Background(), nonInteractiveCommand{
		Argv: []string{"/bin/sh", "-c", "head -c 200000 /dev/zero; printf end"}, Cwd: t.TempDir(), ObservePane: true,
	})
	require.Nil(t, fail)
	assert.Equal(t, 0, out.ExitCode, out.Stderr)
	assert.Len(t, out.Stdout, 200003)
}
