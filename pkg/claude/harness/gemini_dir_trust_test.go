package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readGeminiTrustForTest(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var out map[string]string
	require.NoError(t, json.Unmarshal(data, &out))
	return out
}

func TestGeminiDirTrustSeedsTheLaunchStore(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(t.TempDir(), "proj")
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }

	require.NoError(t, EnsureGeminiDirTrustedForLaunch(getenv, home, project))
	path := filepath.Join(home, ".gemini", "trustedFolders.json")
	assert.Equal(t, map[string]string{project: "TRUST_FOLDER"}, readGeminiTrustForTest(t, path))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// Idempotent, and other rules survive.
	require.NoError(t, os.WriteFile(path, []byte(`{"/elsewhere":"DO_NOT_TRUST","`+project+`":"TRUST_FOLDER"}`), 0o600))
	require.NoError(t, EnsureGeminiDirTrustedForLaunch(getenv, home, project))
	assert.Equal(t, map[string]string{"/elsewhere": "DO_NOT_TRUST", project: "TRUST_FOLDER"},
		readGeminiTrustForTest(t, path))

	// GEMINI_CLI_HOME moves the store; an explicit path override wins.
	alt := t.TempDir()
	env[GeminiHomeEnvVar] = alt
	require.NoError(t, EnsureGeminiDirTrustedForLaunch(getenv, home, project))
	assert.FileExists(t, filepath.Join(alt, ".gemini", "trustedFolders.json"))
	explicit := filepath.Join(t.TempDir(), "trust.json")
	env[GeminiTrustedFoldersPathEnvVar] = explicit
	require.NoError(t, EnsureGeminiDirTrustedForLaunch(getenv, home, project))
	assert.FileExists(t, explicit)

	env[GeminiTrustedFoldersPathEnvVar] = "relative.json"
	assert.Error(t, EnsureGeminiDirTrustedForLaunch(getenv, home, project))
	assert.Error(t, EnsureGeminiDirTrustedForLaunch(nil, home, "relative/dir"))
}

func TestGeminiDirTrustRefusesWhatItCannotSafelyEdit(t *testing.T) {
	const dir = "/work/proj"
	for name, body := range map[string]string{
		"comments":       "{\n // mine\n \"/a\": \"TRUST_FOLDER\"\n}",
		"bad level":      `{"/a":"MAYBE"}`,
		"not an object":  `["/a"]`,
		"explicit block": `{"/work/proj":"DO_NOT_TRUST"}`,
	} {
		_, _, err := planGeminiDirTrust([]byte(body), dir)
		assert.Error(t, err, name)
	}
	changed, _, err := planGeminiDirTrust([]byte(`{"/work/proj/":"TRUST_PARENT"}`), dir)
	require.NoError(t, err)
	assert.False(t, changed, "an existing trusting rule for the same path is a no-op")

	changed, out, err := planGeminiDirTrust(nil, dir)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.JSONEq(t, `{"/work/proj":"TRUST_FOLDER"}`, string(out))
}

func TestGeminiDirTrustIsWiredThroughTheSeam(t *testing.T) {
	h, ok := Get(GeminiName)
	require.True(t, ok)
	trust, err := ResolveTrustDir(h, true)
	require.NoError(t, err)
	assert.True(t, trust)
	assert.Equal(t, "~/.gemini/trustedFolders.json", DirTrustStore(h))

	home := t.TempDir()
	project := t.TempDir()
	require.NoError(t, EnsureDirTrustedForLaunch(h, project, func(string) string { return "" }, home))
	assert.FileExists(t, filepath.Join(home, ".gemini", "trustedFolders.json"))
}

func TestGeminiOpensFolderUnasked(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "uploads", "one")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	store := filepath.Join(home, "store.json")
	getenv := func(name string) string {
		return map[string]string{"HOME": home, GeminiTrustedFoldersPathEnvVar: store,
			geminiSystemSettingsEnvVar: filepath.Join(home, "none.json")}[name]
	}
	uploads := filepath.Dir(dir)
	link := filepath.Join(home, "a-much-longer-name-for-the-uploads")
	require.NoError(t, os.Symlink(uploads, link))
	for _, tc := range []struct {
		name  string
		rules map[string]string
		want  bool
	}{
		{"no rule", nil, false},
		{"the folder", map[string]string{dir: geminiTrustFolder}, true},
		{"above it", map[string]string{uploads: geminiTrustFolder}, true},
		{"parent rule", map[string]string{dir: geminiTrustParent}, true},
		{"a name that only starts alike", map[string]string{dir[:len(dir)-1]: geminiTrustFolder}, false},
		{"nearer distrust", map[string]string{uploads: geminiTrustFolder, dir: geminiDoNotTrust}, false},
		{"a longer rule through a link", map[string]string{dir: geminiTrustFolder, link: geminiDoNotTrust}, false},
		{"trust through a link", map[string]string{link: geminiTrustFolder}, true},
		{"nearer trust", map[string]string{uploads: geminiDoNotTrust, dir: geminiTrustFolder}, true},
	} {
		raw, err := json.Marshal(tc.rules)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(store, raw, 0o600))
		assert.Equal(t, tc.want, GeminiOpensFolderUnasked(getenv, dir), tc.name)
	}
	require.NoError(t, os.WriteFile(store, []byte("broken"), 0o600))
	assert.False(t, GeminiOpensFolderUnasked(getenv, dir))
}
