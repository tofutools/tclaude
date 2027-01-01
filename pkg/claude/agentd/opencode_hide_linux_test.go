package agentd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

func TestOpenCodeFirstRunHideMountpoints(t *testing.T) {
	setupTestDB(t)
	home := os.Getenv("HOME")
	for _, key := range []string{"XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(key, "")
	}
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "custom-cache"))
	spec := &session.TclaudeLayerLaunchSpec{}
	spec.Contract.HarnessName = harness.OpenCodeName
	paths := []string{filepath.Join(home, ".local/share/opencode"), filepath.Join(home, "custom-cache/opencode"), filepath.Join(home, ".local/state/opencode")}
	for _, path := range paths {
		require.NoDirExists(t, path)
	}
	foreign := filepath.Join(home, "other", "opencode")
	spec.Contract.FinalHideDirs = []string{foreign, paths[1], paths[2]}
	require.NoError(t, prepareOpenCodeReadOnlyConfigForPlatform(spec))
	require.NoDirExists(t, foreign)
	require.NoDirExists(t, paths[0])
	spec.Contract.FinalHideDirs = paths
	require.NoError(t, prepareOpenCodeReadOnlyConfigForPlatform(spec))
	for _, path := range paths {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o700), info.Mode().Perm())
		entries, err := os.ReadDir(path)
		require.NoError(t, err)
		require.Empty(t, entries)
	}
	marker := filepath.Join(paths[0], "keep")
	require.NoError(t, os.WriteFile(marker, []byte("existing"), 0o600))
	require.NoError(t, prepareOpenCodeReadOnlyConfigForPlatform(spec))
	require.FileExists(t, marker)
}
