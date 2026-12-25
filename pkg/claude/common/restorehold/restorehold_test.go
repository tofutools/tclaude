package restorehold

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/agentipc/agentipctest"
)

func TestOnlyAMissingHoldIsNoHold(t *testing.T) {
	agentipctest.IsolateManagedAgentEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	data := filepath.Join(home, ".tclaude", "data")
	assert.False(t, Held(), "no data directory")
	require.NoError(t, os.MkdirAll(data, 0o700))
	assert.False(t, Held())

	require.NoError(t, Write(data, Info{Host: "old"}))
	require.ErrorIs(t, Check(), ErrHeld)
	info, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "old", info.Host)

	for name, damage := range map[string]func() error{
		"not JSON":    func() error { return os.WriteFile(Path(), []byte("{"), 0o600) },
		"empty":       func() error { return os.Truncate(Path(), 0) },
		"unreadable":  func() error { return os.Chmod(Path(), 0) },
		"a folder":    func() error { return os.Mkdir(Path(), 0o700) },
		"a dead link": func() error { return os.Symlink("/nowhere", Path()) },
	} {
		require.NoError(t, os.RemoveAll(Path()))
		if name != "a folder" && name != "a dead link" {
			require.NoError(t, Write(data, Info{Host: "old"}))
		}
		require.NoError(t, damage())
		assert.True(t, Held(), name)
		_, err := Load()
		if os.Getuid() != 0 {
			assert.Error(t, err, name)
		}
	}

	if os.Getuid() != 0 {
		require.NoError(t, os.Chmod(data, 0))
		t.Cleanup(func() { _ = os.Chmod(data, 0o700) })
		assert.True(t, Held(), "a data directory that cannot be read")
		t.Setenv("TCLAUDE_AGENT_HINT", "1")
		assert.False(t, Held(), "a sandboxed agent may not look")
		require.NoError(t, os.Chmod(data, 0o700))
	}
	assert.True(t, Held())
	require.NoError(t, Release())
	assert.False(t, Held())
}
