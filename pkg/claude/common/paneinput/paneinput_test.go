package paneinput

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestInjectTextAndSubmitSerializesIndependentCallers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var once sync.Once

	firstRun := func(args ...string) error {
		if args[0] == "send-keys" && args[len(args)-1] == "first" {
			once.Do(func() { close(firstStarted) })
			<-releaseFirst
		}
		return nil
	}
	opts := func(run Runner) Options {
		return Options{
			Run: run, SettleDelay: 0, SettleDelaySet: true,
			LockTimeout: time.Second, LockRetry: time.Millisecond,
		}
	}

	firstDone := make(chan error, 1)
	go func() { firstDone <- InjectTextAndSubmit("pane-serialize:0.0", "first", opts(firstRun)) }()
	select {
	case <-firstStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("first caller did not acquire the pane lock")
	}
	// The exact-match prefix is presentation, not identity: callers using the
	// raw and already-exact spellings must still contend for one pane lock.
	secondCalled := false
	secondOpts := opts(func(args ...string) error {
		secondCalled = true
		return nil
	})
	secondOpts.LockTimeout = 10 * time.Millisecond
	err := InjectTextAndSubmit("=pane-serialize:0.0", "second", secondOpts)
	require.ErrorIs(t, err, ErrLockTimeout)
	require.False(t, secondCalled, "second caller wrote while first caller held the pane lock")

	close(releaseFirst)
	require.NoError(t, <-firstDone)
	require.NoError(t, InjectTextAndSubmit("=pane-serialize:0.0", "second", opts(func(args ...string) error {
		secondCalled = true
		return nil
	})))
	require.True(t, secondCalled, "second caller never wrote after the lock was released")
}

func TestInjectTextAndSubmitUsesLiteralModeForSingleLineText(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var commands [][]string
	err := InjectTextAndSubmit("pane-literal:0.0", "Enter", Options{
		Run: func(args ...string) error {
			commands = append(commands, append([]string(nil), args...))
			return nil
		},
		SettleDelay: 0, SettleDelaySet: true,
	})
	require.NoError(t, err)
	require.Equal(t, []string{"send-keys", "-l", "-t", "=pane-literal:0.0", "Enter"}, commands[0])
}

func TestInjectTextAndSubmitCanForceBracketedPasteForSingleLineText(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var commands [][]string
	const text = "[system: new agent message #42; delivery: inline] hello"
	err := InjectTextAndSubmit("pane-paste:0.0", text, Options{
		Run: func(args ...string) error {
			commands = append(commands, append([]string(nil), args...))
			return nil
		},
		SettleDelay: 0, SettleDelaySet: true,
		ForceBracketedPaste: true,
	})
	require.NoError(t, err)
	require.Len(t, commands, 4)
	require.Equal(t, "set-buffer", commands[0][0])
	require.Equal(t, text, commands[0][len(commands[0])-1])
	require.Equal(t, "paste-buffer", commands[1][0])
	require.Contains(t, commands[1], "-p")
}

func TestInjectTextAndSubmitPreservesExactPaneID(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var commands [][]string
	err := InjectTextAndSubmit("%42", "/exit", Options{
		Run: func(args ...string) error {
			commands = append(commands, append([]string(nil), args...))
			return nil
		},
		SettleDelay: 0, SettleDelaySet: true,
	})
	require.NoError(t, err)
	require.Equal(t, []string{"send-keys", "-l", "-t", "%42", "/exit"}, commands[0])
}

func TestPaneLockPathUsesPrivateDataDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path, err := paneLockPath("=pane-private:0.0")
	require.NoError(t, err)
	dir := filepath.Dir(path)
	require.Equal(t, filepath.Join(home, ".tclaude", "data", "pane-input-locks"), dir)
	info, err := os.Stat(dir)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), info.Mode().Perm())

	require.NoError(t, os.RemoveAll(dir))
	require.NoError(t, os.Symlink(t.TempDir(), dir))
	_, err = paneLockPath("=pane-private:0.0")
	require.Error(t, err)
	require.Contains(t, err.Error(), "not a directory")
}

// A lifecycle send types into the exact pane ID while message/nudge sends
// type into the same pane's session-shaped target. Those spellings hash
// to different advisory lock files, so the streams would interleave
// mid-sequence; a caller that knows the pane's session passes it as
// LockID and must contend for the SAME lock as the session-shaped stream.
func TestInjectTextAndSubmitLockIDSerializesPaneIDWithSessionStream(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var once sync.Once

	firstRun := func(args ...string) error {
		if args[0] == "send-keys" && args[len(args)-1] == "first" {
			once.Do(func() { close(firstStarted) })
			<-releaseFirst
		}
		return nil
	}
	opts := func(run Runner) Options {
		return Options{
			Run: run, SettleDelay: 0, SettleDelaySet: true,
			LockTimeout: time.Second, LockRetry: time.Millisecond,
		}
	}

	firstDone := make(chan error, 1)
	go func() { firstDone <- InjectTextAndSubmit("lockid-sess:0.0", "first", opts(firstRun)) }()
	select {
	case <-firstStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("first caller did not acquire the pane lock")
	}

	secondCalled := false
	secondOpts := opts(func(args ...string) error {
		secondCalled = true
		return nil
	})
	secondOpts.LockTimeout = 10 * time.Millisecond
	secondOpts.LockID = "lockid-sess:0.0"
	err := InjectTextAndSubmit("%41", "second", secondOpts)
	require.ErrorIs(t, err, ErrLockTimeout,
		"a pane-ID send declaring the session lock identity must contend with the session-shaped stream")
	require.False(t, secondCalled, "second caller wrote while first caller held the pane lock")

	close(releaseFirst)
	require.NoError(t, <-firstDone)
	released := opts(func(args ...string) error {
		if args[0] == "send-keys" || args[0] == "paste-buffer" {
			require.Equal(t, "%41", args[len(args)-2],
				"LockID changes only the serialization identity, never the send target")
		}
		secondCalled = true
		return nil
	})
	released.LockID = "lockid-sess:0.0"
	require.NoError(t, InjectTextAndSubmit("%41", "second", released))
	require.True(t, secondCalled, "second caller never wrote after the lock was released")
}

// ExactInputTarget is the single canonical identity BOTH serialization
// layers key on — this package's advisory file lock and agentd's
// in-process pane-inject mutexes (via injectLockKey). Pin its mapping so
// an edit that changes it shows up here as the cross-layer contract it is.
func TestExactInputTargetCanonicalMapping(t *testing.T) {
	for input, want := range map[string]string{
		"%5":          "%5",
		"=%5":         "%5",
		"sess:0.0":    "=sess:0.0",
		"=sess:0.0":   "=sess:0.0",
		"sess":        "=sess",
		"tcl-590:0.0": "=tcl-590:0.0",
	} {
		require.Equal(t, want, ExactInputTarget(input), "input %q", input)
	}
}

// A tmux client may send 16 KiB: a long text goes into the buffer in parts, and none splits a
// character or is taken for an option.
func TestInjectTextAndSubmitStagesALongTextInParts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	text := "x" + strings.Repeat("å", 12000) + strings.Repeat("-", 9000) + strings.Repeat(`\;`, 9000)
	var buffer string
	pasted := false
	require.NoError(t, InjectTextAndSubmit("pane-long:0.0", text, Options{
		Run: func(args ...string) error {
			switch args[0] {
			case "set-buffer":
				require.False(t, pasted)
				require.Equal(t, buffer != "", args[1] == "-a")
				require.Equal(t, "--", args[len(args)-2])
				part := args[len(args)-1]
				if text, ok := strings.CutSuffix(part, ";"); ok {
					// tmux takes it for the end of the command, unless it is escaped.
					require.True(t, strings.HasSuffix(text, "\\"))
					part = strings.TrimSuffix(text, "\\") + ";"
				}
				require.True(t, utf8.ValidString(part))
				require.LessOrEqual(t, len(part), 8*1024)
				buffer += part
			case "paste-buffer":
				pasted = true
			}
			return nil
		},
		SettleDelay: 0, SettleDelaySet: true, ForceBracketedPaste: true,
	}))
	require.True(t, pasted)
	require.Equal(t, text, buffer)
}
