package worktree

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/gitwork"
)

// Who calls decides: the operator's command line asks what a repository may run,
// as the daemon does (AddWorktreeIn), and an agent's own is git as it is.
func TestRunAdd_whoCalls(t *testing.T) {
	for name, agent := range map[string]bool{"the operator": false, "an agent": true} {
		t.Run(name, func(t *testing.T) {
			db.ResetForTest()
			t.Cleanup(db.ResetForTest)
			repo, _ := setupTestRepo(t)
			t.Chdir(repo)
			for _, variable := range []string{agentipc.SocketEnv, agentipc.CodexPermissionProfileEnv, agentipc.AgentHintEnvVar} {
				t.Setenv(variable, "")
			}
			if agent {
				t.Setenv(agentipc.AgentHintEnvVar, "1")
				// Nothing of tclaude's own can be written there.
				home := t.TempDir()
				t.Setenv("HOME", home)
				require.NoError(t, os.WriteFile(filepath.Join(home, ".tclaude"), nil, 0o600))
			}
			ran := filepath.Join(t.TempDir(), "ran")
			hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
			require.NoError(t, os.MkdirAll(filepath.Dir(hook), 0o755))
			require.NoError(t, os.WriteFile(hook, fmt.Appendf(nil, "#!/bin/sh\ntouch '%s'\n", ran), 0o755))
			path := filepath.Join(t.TempDir(), "new")
			require.NoError(t, RunAdd("new", "main", "", path, false, true))
			assert.FileExists(t, filepath.Join(path, ".git"))
			_, err := os.Stat(ran)
			assert.Equal(t, agent, err == nil, "the hook ran")
		})
	}
}

func TestTellAdded(t *testing.T) {
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	repo, _ := setupTestRepo(t)
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	require.NoError(t, os.MkdirAll(filepath.Dir(hook), 0o755))
	require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\n"), 0o755))
	added, err := AddWorktreeIn(repo, "new", "main", "")
	require.NoError(t, err)
	var out bytes.Buffer
	tellAdded(&out, added)
	assert.Contains(t, out.String(), "hook post-checkout")
	assert.Contains(t, out.String(), "Git & forges")
	out.Reset()
	tellAdded(&out, Added{LeftOut: []gitallow.Note{{Kind: gitallow.Filter, Name: "filter.x.smudge", NameInCommand: true}}})
	assert.Contains(t, out.String(), "filter filter.x.smudge didn't run")
	assert.Contains(t, out.String(), "Put it into a script")
	assert.NotContains(t, out.String(), "Git & forges", "nothing is to be allowed")
	out.Reset()
	tellAdded(&out, Added{Path: added.Path})
	assert.Empty(t, out.String())
	failed := gitwork.ProgramFailed{Kind: gitallow.Hook, Name: "post-checkout", ExitCode: 1, Output: "said"}
	tellAdded(&out, Added{Failed: []gitwork.ProgramFailed{failed}})
	assert.Contains(t, out.String(), "said")
	out.Reset()
	failed.Shown = true
	tellAdded(&out, Added{Failed: []gitwork.ProgramFailed{failed}})
	assert.Contains(t, out.String(), "hook post-checkout failed")
	assert.NotContains(t, out.String(), "said", "not twice")
}
