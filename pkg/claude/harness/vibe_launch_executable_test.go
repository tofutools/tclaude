package harness

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/testutil"
)

// vibeInstallFixture lays out an environment as uv does: its Python a link into
// an installation that is itself a link to the exact version.
func vibeInstallFixture(t *testing.T, home string) (env, pythons string) {
	t.Helper()
	env = filepath.Join(home, ".local", "share", "uv", "tools", "mistral-vibe")
	pythons = filepath.Join(home, ".local", "share", "uv", "python")
	exact := filepath.Join(pythons, "cpython-3.12.11")
	for _, dir := range []string{filepath.Join(env, "bin"), filepath.Join(exact, "bin"), filepath.Join(exact, "lib", "python3.12")} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(exact, "bin", "python3.12"), []byte("python"), 0o755))
	require.NoError(t, os.Symlink("cpython-3.12.11", filepath.Join(pythons, "cpython-3.12")))
	require.NoError(t, os.Symlink(filepath.Join(pythons, "cpython-3.12", "bin", "python3.12"), filepath.Join(env, "bin", "python")))
	require.NoError(t, os.WriteFile(filepath.Join(env, "pyvenv.cfg"),
		[]byte("home = "+filepath.Join(pythons, "cpython-3.12", "bin")+"\nuv = 0.9\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(env, "bin", "vibe"), []byte("#!python\n"), 0o755))
	return env, pythons
}

func TestResolveVibeLaunchMountsItsEnvironmentAndEveryNameOfItsPython(t *testing.T) {
	home := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", home)
	env, pythons := vibeInstallFixture(t, home)

	got, err := resolveVibeLaunchFrom(filepath.Join(env, "bin", "vibe"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(env, "bin", "python"), got.Interpreter,
		"the environment's own name: Python finds the environment by it")
	assert.Equal(t, filepath.Join(env, "bin", "vibe"), got.Path)
	assert.Equal(t, []string{env, filepath.Join(pythons, "cpython-3.12"), filepath.Join(pythons, "cpython-3.12.11")}, got.ReadPaths)
}

func TestResolveVibeLaunchNeverMountsTheHomeDirectory(t *testing.T) {
	t.Run("an environment made in the home directory", func(t *testing.T) {
		home := testutil.CanonicalTempDir(t)
		t.Setenv("HOME", home)
		_, pythons := vibeInstallFixture(t, home)
		require.NoError(t, os.MkdirAll(filepath.Join(home, "bin"), 0o755))
		require.NoError(t, os.Symlink(filepath.Join(pythons, "cpython-3.12", "bin", "python3.12"), filepath.Join(home, "bin", "python")))
		require.NoError(t, os.WriteFile(filepath.Join(home, "pyvenv.cfg"), nil, 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(home, "bin", "vibe"), nil, 0o755))
		_, err := resolveVibeLaunchFrom(filepath.Join(home, "bin", "vibe"))
		require.ErrorContains(t, err, "not in a virtual environment of its own")
	})
	t.Run("a Python installed in the home directory", func(t *testing.T) {
		home := testutil.CanonicalTempDir(t)
		t.Setenv("HOME", home)
		env, _ := vibeInstallFixture(t, home)
		require.NoError(t, os.MkdirAll(filepath.Join(home, "bin"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(home, "lib", "python3.12"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(home, "bin", "python3"), nil, 0o755))
		require.NoError(t, os.Remove(filepath.Join(env, "bin", "python")))
		require.NoError(t, os.Symlink(filepath.Join(home, "bin", "python3"), filepath.Join(env, "bin", "python")))
		_, err := resolveVibeLaunchFrom(filepath.Join(env, "bin", "vibe"))
		require.ErrorContains(t, err, "not in an installation of its own")
	})
}

// The home directory under another name is still the home directory.
func TestResolveVibeLaunchSeesTheHomeDirectoryThroughALink(t *testing.T) {
	top := testutil.CanonicalTempDir(t)
	home, alias := filepath.Join(top, "home"), filepath.Join(top, "alias")
	require.NoError(t, os.MkdirAll(filepath.Join(home, "bin"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(home, "lib", "python3.12"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, "bin", "python3"), nil, 0o755))
	require.NoError(t, os.Symlink(home, alias))
	for _, spelled := range []struct{ home, python string }{{home, alias}, {alias, home}} {
		t.Setenv("HOME", spelled.home)
		env := filepath.Join(t.TempDir(), "env")
		require.NoError(t, os.MkdirAll(filepath.Join(env, "bin"), 0o755))
		require.NoError(t, os.Symlink(filepath.Join(spelled.python, "bin", "python3"), filepath.Join(env, "bin", "python")))
		require.NoError(t, os.WriteFile(filepath.Join(env, "pyvenv.cfg"), nil, 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(env, "bin", "vibe"), nil, 0o755))
		_, err := resolveVibeLaunchFrom(filepath.Join(env, "bin", "vibe"))
		require.ErrorContains(t, err, "not in an installation of its own")
	}
	t.Setenv("HOME", filepath.Join(top, "gone"))
	assert.True(t, holdsHome(top), "a home that cannot be resolved")
}

func TestResolveVibeLaunchRefusesAnInstallAmongOthers(t *testing.T) {
	home := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".local", "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "vibe"), nil, 0o755))
	_, err := resolveVibeLaunchFrom(filepath.Join(bin, "vibe"))
	require.ErrorContains(t, err, "uv, pipx or Homebrew")
}
