package agentd_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/filelink"
	tclcommon "github.com/tofutools/tclaude/pkg/common"
)

// Scenario: an agent names tclaude's own database. Opening and closing it would
// drop the locks the daemon holds on it, so the daemon must not open it at all.
func TestFileLinks_OwnStateIsNeverOpened(t *testing.T) {
	l := newFileLinkFlow(t)
	state := filepath.Join(tclcommon.TclaudeDataDir(), "some", "state")
	require.NoError(t, os.MkdirAll(filepath.Dir(state), 0o700))
	require.NoError(t, os.WriteFile(state, []byte("content"), 0o600))
	linked := filepath.Join(l.dir, "linked.sqlite")
	require.NoError(t, os.Link(db.DBPath(), linked))

	for _, path := range []string{db.DBPath(), linked, state} {
		held, err := os.OpenFile(path, os.O_RDWR, 0)
		require.NoError(t, err)
		defer func() { _ = held.Close() }()
		// A byte SQLite does not use. An open-file lock sees this process's
		// ordinary lock as another process would.
		lock := unix.Flock_t{Type: unix.F_WRLCK, Whence: io.SeekStart, Start: 1 << 40, Len: 1}
		require.NoError(t, unix.FcntlFlock(held.Fd(), unix.F_SETLK, &lock))

		sent := l.send("See " + path)
		require.NotNil(t, sent.FileLinks)
		l.post(fileLinkConv, sent.ID, sent.FileLinks.Nonce, map[string]filelink.Proof{path: {Path: path, MAC: "x"}})
		assert.Empty(t, l.shown(sent.ID), path)

		seen := unix.Flock_t{Type: unix.F_WRLCK, Whence: io.SeekStart, Start: 1 << 40, Len: 1}
		require.NoError(t, unix.FcntlFlock(held.Fd(), unix.F_OFD_GETLK, &seen))
		assert.EqualValues(t, unix.F_WRLCK, seen.Type, "the lock on %s is gone", path)
	}
}
