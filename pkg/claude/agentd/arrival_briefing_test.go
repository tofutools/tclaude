package agentd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestArrivalGitProbeKeepsFailedFactsUnknown(t *testing.T) {
	cwd := testutil.CanonicalTempDir(t)
	require.NoError(t, exec.Command("git", "init", cwd).Run())
	_, ok, absent := arrivalGitProbe(context.Background(), cwd, "show-ref", "--quiet", "--verify", "--", "refs/heads/missing")
	require.False(t, ok)
	require.True(t, absent, "Git confirmed an absent ref")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, ok, absent = arrivalGitProbe(ctx, cwd, "show-ref", "--quiet", "--verify", "--", "refs/heads/missing")
	require.False(t, ok)
	require.False(t, absent, "an expired probe cannot establish absence")
	_, ok, absent = arrivalGitProbe(context.Background(), cwd+"/missing-dir", "show-ref", "--quiet", "--verify", "--", "refs/heads/missing")
	require.False(t, ok)
	require.False(t, absent, "an execution failure cannot establish absence")
}

func TestArrivalBriefingMarksUntrustedHistory(t *testing.T) {
	cwd := testutil.CanonicalTempDir(t)
	a := arrivalContext{Operation: "board snapshot import"}
	require.NotContains(t, buildArrivalBriefing(a, "agt_x", cwd, "g", "claude", ""), "Untrusted history")
	a.UntrustedHistory = true
	require.Contains(t, buildArrivalBriefing(a, "agt_x", cwd, "g", "claude", ""), "Untrusted history: the earlier conversation was received from another node")
}

// The export and the briefing say of a folder's repository only what is its own.
func TestArrivalNamesItsOwnRepository(t *testing.T) {
	parent := testutil.CanonicalTempDir(t)
	cwd := filepath.Join(parent, "repo")
	for _, args := range [][]string{{"init", "-q", "-b", "trunk", cwd}, {"-C", cwd, "remote", "add", "origin", "https://example.test/repo.git"},
		{"-C", cwd, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "one"}} {
		out, err := exec.Command("git", args...).CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	brief := buildArrivalBriefing(arrivalContext{Operation: "import"}, "agt_x", cwd, "g", "claude", "")
	require.Contains(t, brief, `remote "https://example.test/repo.git"; branch "trunk"; clean`)

	// This work tree isn't registered there.
	other := filepath.Join(parent, "other")
	require.NoError(t, os.Mkdir(other, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(other, ".git"), []byte("gitdir: "+filepath.Join(cwd, ".git")+"\n"), 0o600))
	none := func(dir string) {
		t.Helper()
		brief := buildArrivalBriefing(arrivalContext{Operation: "import"}, "agt_x", dir, "g", "claude", "")
		require.Contains(t, brief, "Git: no repository verified")
		require.NotContains(t, brief, "example.test")
		require.Empty(t, originHint(t.Context(), dir))
		require.Empty(t, arrivalOrigin("conv", dir, "").Commit)
	}
	none(other)

	// Git takes the folder itself for a git directory, and not its .git.
	require.NoError(t, exec.Command("git", "-C", cwd, "worktree", "add", "-q", filepath.Join(parent, "linked")).Run())
	require.NotEmpty(t, arrivalOrigin("conv", filepath.Join(parent, "linked"), "").Commit)
	both := filepath.Join(parent, "both")
	for _, dir := range []string{"objects", "refs"} {
		require.NoError(t, os.MkdirAll(filepath.Join(both, ".git", dir), 0o755))
	}
	for name, content := range map[string]string{".git/HEAD": "none", "HEAD": "ref: refs/heads/trunk", "commondir": filepath.Join(cwd, ".git")} {
		require.NoError(t, os.WriteFile(filepath.Join(both, name), []byte(content+"\n"), 0o600))
	}
	none(both)

	// Its refs are kept in another folder.
	require.NotEmpty(t, arrivalOrigin("conv", cwd, "").Commit)
	require.NoError(t, os.Rename(filepath.Join(cwd, ".git", "refs"), filepath.Join(parent, "refs")))
	require.NoError(t, os.Symlink(filepath.Join(parent, "refs"), filepath.Join(cwd, ".git", "refs")))
	none(cwd)
}
