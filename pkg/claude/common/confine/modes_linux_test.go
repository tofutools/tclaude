package confine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestShareLike(t *testing.T) {
	base := testutil.CanonicalTempDir(t)
	tables := filepath.Join(base, "in", "tables")
	require.NoError(t, os.MkdirAll(tables, 0o755))
	outside := filepath.Join(base, "outside")
	for path, mode := range map[string]os.FileMode{
		filepath.Join(tables, "list"): 0o666, filepath.Join(tables, "new.ref"): 0o600,
		filepath.Join(tables, "old.ref"): 0o640, filepath.Join(tables, "new.lock"): 0o600, outside: 0o600,
	} {
		require.NoError(t, os.WriteFile(path, nil, 0o600))
		require.NoError(t, os.Chmod(path, mode))
	}
	require.NoError(t, os.Symlink(outside, filepath.Join(tables, "link.ref")))
	require.NoError(t, os.Link(outside, filepath.Join(tables, "second.ref")))
	assert.Error(t, folder(t, filepath.Join(base, "in")).ShareLike("tables", "list", ".ref"), "it names what it leaves")
	for path, want := range map[string]os.FileMode{
		filepath.Join(tables, "new.ref"): 0o664, filepath.Join(tables, "old.ref"): 0o640,
		filepath.Join(tables, "new.lock"): 0o600, outside: 0o600,
	} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, want, info.Mode().Perm(), path)
	}
}
