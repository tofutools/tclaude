package harness

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInstalled_IsWhatAStartFinds(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	assert.Nil(t, FirstInstalled(Installed))

	own := filepath.Join(home, ".opencode", "bin")
	require.NoError(t, os.MkdirAll(own, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(own, "opencode"), nil, 0o755))
	assert.Equal(t, OpenCodeName, FirstInstalled(Installed).Name, "its installer's folder counts, off the PATH")

	for _, name := range []string{CodexName, DefaultName} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), nil, 0o755))
		assert.Equal(t, name, FirstInstalled(Installed).Name)
	}
}
