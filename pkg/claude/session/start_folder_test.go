package session

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestStartFolderNow(t *testing.T) {
	root := testutil.CanonicalTempDir(t)
	at := func(name string) string { return filepath.Join(root, name) }
	require.NoError(t, os.MkdirAll(at("a/x"), 0o755))
	require.NoError(t, os.MkdirAll(at("b/x"), 0o755))
	check := func(want string, elsewhere bool) {
		t.Helper()
		now, moved := StartFolderNow(at("a/x"))
		assert.Equal(t, at(want), now)
		assert.Equal(t, elsewhere, moved)
	}
	check("a/x", false)
	require.NoError(t, os.Rename(at("a"), at("a-before")))
	check("a/x", false) // gone
	require.NoError(t, os.Symlink(at("b"), at("a")))
	check("b/x", true) // a folder further up
	require.NoError(t, os.Remove(at("a")))
	require.NoError(t, os.MkdirAll(at("a/x"), 0o755))
	check("a/x", false) // a new folder
}

func TestSandboxHolds(t *testing.T) {
	claude, _ := harness.Get(harness.DefaultName)
	codex, _ := harness.Get(harness.CodexName)
	cwd := t.TempDir()
	for _, tc := range []struct {
		h              *harness.Harness
		mode           string
		implementation sandboxpolicy.Implementation
		want           bool
	}{
		{claude, harness.ClaudeSandboxOff, sandboxpolicy.ImplementationTclaudeLayer, true},
		{claude, harness.ClaudeSandboxOn, "", true},
		{claude, harness.ClaudeSandboxOff, "", false},
		{claude, harness.ClaudeSandboxOn, sandboxpolicy.ImplementationOff, false},
		{codex, harness.SandboxManagedProfile, "", true},
		{codex, "workspace-write", "", true},
		{codex, "danger-full-access", "", false},
	} {
		assert.Equal(t, tc.want, SandboxHolds(tc.h, tc.mode, tc.implementation, cwd), "%s %s %s", tc.h.Name, tc.mode, tc.implementation)
	}
}

func TestStartFolderQuestion(t *testing.T) {
	question := StartFolderQuestion{Who: "worker", Was: "/a/x", Now: "/b/it's", Again: "tclaude agent resume worker"}
	for answer, want := range map[string]bool{"y\n": true, "YES\n": true, "\n": false, "n\n": false, "": false} {
		var out bytes.Buffer
		assert.Equal(t, want, question.Ask(strings.NewReader(answer), true, &out), "%q", answer)
		assert.Contains(t, out.String(), "was           /a/x\n  now leads to  /b/it's\n")
	}
	var out bytes.Buffer
	assert.False(t, question.Ask(strings.NewReader("y\n"), false, &out), "only a terminal can be asked")
	assert.Contains(t, out.String(), `tclaude agent resume worker --start-folder '/b/it'\''s'`)
}
