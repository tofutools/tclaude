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

	_, ok := visibleLinkedFile(plan(file), 0, []string{filepath.Dir(app)})
	assert.False(t, ok, "a link must not name a file in a protected folder")
	_, ok = visibleLinkedFile(plan(sandboxpolicy.MountEntry{Path: link, Mode: sandboxpolicy.MountRW}), 0, nil)
	assert.False(t, ok)
	_, ok = visibleLinkedFile(plan(sandboxpolicy.MountEntry{Path: app, Mode: sandboxpolicy.MountRO}), 0, nil)
	assert.False(t, ok, "a real path stays as it is")
}
