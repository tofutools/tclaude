package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// An absolute link on PATH, as Homebrew's casks install them, named the
// mountpoint of its own file and ended the launch.
func TestBwrapArgsMountsALinkedFileAtItsRealPath(t *testing.T) {
	dir := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", filepath.Join(dir, "home"))
	app := filepath.Join(dir, "app", "copilot")
	link := filepath.Join(dir, "bin", "copilot")
	require.NoError(t, os.MkdirAll(filepath.Dir(app), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
	require.NoError(t, os.WriteFile(app, []byte("#!/bin/sh\n"), 0o755))
	require.NoError(t, os.Symlink(app, link))
	file := sandboxpolicy.MountEntry{Path: link, Mode: sandboxpolicy.MountRO}
	hide := sandboxpolicy.MountEntry{Path: filepath.Dir(link), Mode: sandboxpolicy.MountHide}
	plan := func(entries ...sandboxpolicy.MountEntry) sandboxpolicy.MountPlan {
		return sandboxpolicy.MountPlan{Entries: entries}
	}

	args, err := bwrapArgs(nil, plan(file))
	require.NoError(t, err)
	assert.Contains(t, strings.Join(args, " "), "--ro-bind "+app+" "+app)
	assert.NotContains(t, args, link)

	args, err = bwrapArgs(nil, plan(hide, file))
	require.NoError(t, err)
	assert.Contains(t, strings.Join(args, " "), "--ro-bind "+link+" "+link,
		"a hidden link has to be made, or PATH no longer finds it")

	protected := []string{filepath.Dir(app)}
	_, ok := visibleLinkedFile(plan(file), 0, protected)
	assert.False(t, ok, "a link must not name a file in a protected folder")
	_, ok = visibleLinkedFile(plan(sandboxpolicy.MountEntry{Path: link, Mode: sandboxpolicy.MountRW}), 0, nil)
	assert.False(t, ok)
	_, ok = visibleLinkedFile(plan(sandboxpolicy.MountEntry{Path: app, Mode: sandboxpolicy.MountRO}), 0, nil)
	assert.False(t, ok, "a real path stays as it is")

	// A second link on the way, in a folder of its own.
	hop := filepath.Join(dir, "opt", "copilot")
	require.NoError(t, os.MkdirAll(filepath.Dir(hop), 0o755))
	require.NoError(t, os.Symlink("../app/copilot", hop))
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(hop, link))
	real, ok := visibleLinkedFile(plan(file), 0, nil)
	require.True(t, ok)
	assert.Equal(t, app, real)
	elsewhere := filepath.Join(dir, "elsewhere")
	for _, covered := range []string{filepath.Dir(link), filepath.Dir(hop), filepath.Dir(app)} {
		for name, over := range map[string]sandboxpolicy.MountEntry{
			"hidden":   {Path: covered, Mode: sandboxpolicy.MountHide},
			"scratch":  {Path: covered, Mode: sandboxpolicy.MountTmpfs},
			"remapped": {Path: covered, Source: elsewhere, Mode: sandboxpolicy.MountRO},
		} {
			_, ok = visibleLinkedFile(plan(over, file), 1, nil)
			assert.False(t, ok, "%s: %s", covered, name)
		}
		_, ok = visibleLinkedFile(plan(sandboxpolicy.MountEntry{Path: dir, Mode: sandboxpolicy.MountHide},
			sandboxpolicy.MountEntry{Path: covered, Mode: sandboxpolicy.MountRO}, file), 2, nil)
		assert.False(t, ok, "only %s is reopened", covered)
	}
	_, ok = visibleLinkedFile(plan(sandboxpolicy.MountEntry{Path: dir, Mode: sandboxpolicy.MountRO}, file), 1, nil)
	assert.True(t, ok, "an ordinary folder above changes nothing")

	// A folder that is a link.
	require.NoError(t, os.Symlink(filepath.Dir(app), filepath.Join(dir, "current")))
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(filepath.Join(dir, "current", "copilot"), link))
	_, ok = visibleLinkedFile(plan(file), 0, nil)
	assert.False(t, ok)

	// ".." after a linked folder leads out of the folder it points to.
	other := filepath.Join(dir, "other")
	require.NoError(t, os.MkdirAll(filepath.Join(other, "v1"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(other, "app"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(other, "app", "copilot"), nil, 0o755))
	require.NoError(t, os.Symlink(filepath.Join(other, "v1"), filepath.Join(dir, "linked")))
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(dir+"/linked/../app/copilot", link))
	_, ok = visibleLinkedFile(plan(file), 0, nil)
	assert.False(t, ok, "the link leads to other/app, not to app")
}
