package agentd

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	tclcommon "github.com/tofutools/tclaude/pkg/common"
)

// pi and Gemini take pasted files in a folder of the session's own, also
// without tclaude's sandbox. A pane from before that folder existed, and every
// other harness, keeps the shared one.
func TestTerminalUploadsGoToTheSessionsOwnFolder(t *testing.T) {
	isolateSpawnAttachmentsBase(t)
	t.Setenv("HOME", t.TempDir())
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	for _, tc := range []struct {
		harness string
		made    bool
		own     bool
	}{
		{harness.PiName, true, true},
		{harness.GeminiName, true, true},
		{harness.GeminiName, false, false},
		{harness.CodexName, true, false},
	} {
		label := tc.harness + "-terminal"
		if !tc.made {
			label += "-old"
		}
		now := time.Now()
		require.NoError(t, db.SaveSession(&db.SessionRow{ID: label, TmuxSession: "tmux-" + label, Harness: tc.harness,
			SandboxImplementation: string(sandboxpolicy.ImplementationOff), Status: "working", CreatedAt: now, UpdatedAt: now}))
		own := tclcommon.SpawnAttachmentsPrivateDir(label)
		if tc.made {
			_, _, err := tclcommon.PrepareSpawnAttachmentsPrivateDir(label)
			require.NoError(t, err)
		}
		base, create, _, err := terminalAttachmentBase("/api/spawn-focus-ws/"+label, func(string) bool { return true })
		require.NoError(t, err)
		if tc.own {
			assert.Equal(t, own, base, label)
			assert.False(t, create, label)
		} else {
			assert.Equal(t, spawnAttachmentsBaseDir(), base, label)
			assert.True(t, create, label)
		}
	}

	// A link in its place is not followed.
	link := tclcommon.SpawnAttachmentsPrivateDir("gemini-terminal")
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(t.TempDir(), link))
	base, _, _, err := terminalAttachmentBase("/api/spawn-focus-ws/gemini-terminal", func(string) bool { return true })
	require.NoError(t, err)
	assert.Equal(t, spawnAttachmentsBaseDir(), base)
}
