package harness

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestVibeDirTrust(t *testing.T) {
	root := testutil.CanonicalTempDir(t)
	home, project, link := filepath.Join(root, "vibe"), filepath.Join(root, "project"), filepath.Join(root, "link")
	require.NoError(t, os.MkdirAll(project, 0o700))
	require.NoError(t, os.Symlink(project, link))
	getenv := func(key string) string { return map[string]string{"VIBE_HOME": home}[key] }
	store := filepath.Join(home, "trusted_folders.toml")
	h := MustGet(VibeName)
	trust := func(dir string) error { return EnsureDirTrustedForLaunch(h, dir, getenv, "") }
	stored := func() string {
		data, err := os.ReadFile(store)
		require.NoError(t, err)
		return string(data)
	}

	want := "trusted = [\n    \"" + project + "\",\n]\nuntrusted = []\n"
	require.NoError(t, trust(link), "into a home that does not exist yet")
	assert.Equal(t, want, stored(), "Vibe looks up the resolved folder")
	require.NoError(t, trust(project))
	assert.Equal(t, want, stored())
	info, err := os.Stat(store)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	sub := filepath.Join(project, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o700))
	require.NoError(t, trust(sub))
	assert.Equal(t, want, stored(), "a trusted folder above covers it")

	for _, denied := range []string{sub, project, root} {
		content := "trusted = [\"/other\"]\nuntrusted = [\"" + denied + "\"]\n"
		require.NoError(t, os.WriteFile(store, []byte(content), 0o600))
		require.ErrorContains(t, trust(sub), "not trusted", denied)
		assert.Equal(t, content, stored())
	}
	for _, content := range []string{"trusted = 1\n", "trusted = [", "trusted = []\nlater = true\n"} {
		require.NoError(t, os.WriteFile(store, []byte(content), 0o600))
		require.Error(t, trust(project), content)
		assert.Equal(t, content, stored(), "what it cannot read stays as it is")
	}
	require.Error(t, trust("relative"))

	// A store that is a link, kept with the person's other settings.
	real := filepath.Join(root, "dotfiles.toml")
	require.NoError(t, os.Remove(store))
	require.NoError(t, os.WriteFile(real, []byte("trusted = [\"/other\"]\n"), 0o600))
	require.NoError(t, os.Symlink(real, store))
	require.NoError(t, trust(project))
	target, err := os.Readlink(store)
	require.NoError(t, err)
	assert.Equal(t, real, target)
	assert.Equal(t, "trusted = [\n    \"/other\",\n    \""+project+"\",\n]\nuntrusted = []\n", stored())
}
