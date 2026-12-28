package agentd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/federation/jobstream"
)

type liveOutputFile struct {
	bytes.Buffer
	onWrite func([]byte) error
}

func (f *liveOutputFile) Write(p []byte) (int, error) {
	if err := f.onWrite(p); err != nil {
		return 0, err
	}
	return f.Buffer.Write(p)
}
func (f *liveOutputFile) Close() error { return nil }

func useLiveOutputFile(t *testing.T, onWrite func([]byte) error) *liveOutputFile {
	t.Helper()
	file := &liveOutputFile{onWrite: onWrite}
	previous := openJobLiveOutput
	openJobLiveOutput = func(string) (io.WriteCloser, error) { return file, nil }
	t.Cleanup(func() { openJobLiveOutput = previous })
	return file
}

func readLiveOutput(t *testing.T, file io.Reader) (string, string) {
	t.Helper()
	var cursor jobstream.Cursor
	var stdout, stderr bytes.Buffer
	for {
		frame, err := jobstream.Read(file)
		if err == io.EOF {
			return stdout.String(), stderr.String()
		}
		require.NoError(t, err)
		require.NoError(t, cursor.Apply(frame, &stdout, &stderr))
	}
}

// A disk that stalls while the last output is written used to run out the time
// allowed for leftover processes to let go of the pipes, so a command that had
// succeeded was reported as exit 125.
func TestJobLiveOutputStallDoesNotFailTheCommand(t *testing.T) {
	file := useLiveOutputFile(t, func(p []byte) error {
		if string(p) == "late" {
			// Only has to outlast the runner's nonInteractiveLeftoverTime for the old fault
			// to show. The run waits for the write, however long it takes.
			time.Sleep(2500 * time.Millisecond)
		}
		return nil
	})
	out, fail := executeNonInteractiveCommand(context.Background(), nonInteractiveCommand{
		Argv: []string{"/bin/sh", "-c", "printf early; printf late >&2"}, Cwd: t.TempDir(), JobLiveOutput: "live",
	})
	require.Nil(t, fail)
	require.Equal(t, 0, out.ExitCode, out.Stderr)
	require.Equal(t, "early", out.Stdout)
	require.Equal(t, "late", out.Stderr)

	stdout, stderr := readLiveOutput(t, file)
	require.Equal(t, "early", stdout, "the live file is complete when the run returns")
	require.Equal(t, "late", stderr)
}

func TestJobLiveOutputWriteErrorFailsTheRun(t *testing.T) {
	useLiveOutputFile(t, func([]byte) error { return errors.New("disk full") })
	_, fail := executeNonInteractiveCommand(context.Background(), nonInteractiveCommand{
		Argv: []string{"/bin/sh", "-c", "printf early"}, Cwd: t.TempDir(), JobLiveOutput: "live",
	})
	require.NotNil(t, fail)
	require.Equal(t, "run_failed", fail.Kind)
	require.Contains(t, fail.Msg, "disk full")
}

// The deadline ends the command, not the writing of what it already printed.
func TestJobLiveOutputIsCompleteAfterATimeout(t *testing.T) {
	deadline, stop := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer stop()
	file := useLiveOutputFile(t, func([]byte) error {
		<-deadline.Done() // everything is still queued when the run is stopped
		// Only makes a run that does not wait for the file reliably visible.
		time.Sleep(100 * time.Millisecond)
		return nil
	})
	out, fail := executeNonInteractiveCommand(deadline, nonInteractiveCommand{
		Argv: []string{"/bin/sh", "-c", "printf early; printf late >&2; sleep 60"}, Cwd: t.TempDir(), JobLiveOutput: "live",
	})
	require.Nil(t, fail)
	require.Equal(t, 124, out.ExitCode)
	stdout, stderr := readLiveOutput(t, file)
	require.Equal(t, out.Stdout, stdout)
	require.True(t, strings.HasPrefix(out.Stderr, stderr+"run timed out"), "live %q, captured %q", stderr, out.Stderr)
}
