package agentd

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// Each wave of a deployment, also a later one, borrows only what was shown when it
// was asked for.
func TestPlaceWaveAgent_BorrowsWhatWasShown(t *testing.T) {
	root := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", root)
	repo, other := filepath.Join(root, "repo"), filepath.Join(root, "other")
	for _, at := range []string{repo, other} {
		for _, args := range [][]string{{"init", "-q", "-b", "main", at},
			{"-C", at, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "one"}} {
			out, err := exec.Command("git", args...).CombinedOutput()
			require.NoError(t, err, string(out))
		}
	}
	objects := filepath.Join(other, ".git", "objects")
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "objects", "info", "alternates"), []byte(objects+"\n"), 0o600))

	place := func(name string, borrow *[]string) error {
		_, err := placeWaveAgent(waveDeploy{perAgentWorktrees: &db.WavePerAgentWorktrees{
			Repo: repo, BranchPrefix: "wave", FromBranch: "main", Borrow: borrow}}, name, name)
		return err
	}
	require.ErrorContains(t, place("a", &[]string{}), "borrows objects from "+objects)
	require.NoError(t, place("b", &[]string{objects}))
	require.NoError(t, place("c", nil), "the operator's")

	// What became a link since then isn't read for a later one.
	refs, aside := filepath.Join(repo, ".git", "packed-refs"), filepath.Join(root, "aside")
	require.NoError(t, os.WriteFile(aside, nil, 0o600))
	require.NoError(t, os.Symlink(aside, refs))
	require.ErrorContains(t, place("d", &[]string{objects}), "is a link that leads out of the git directory")
	require.NoError(t, place("e", nil), "the operator's")
	require.NoError(t, os.Remove(refs))

	// It's the daemon that says so, not the request.
	request := db.WavePerAgentWorktrees{Repo: " " + repo + " ", FromBranch: " main ", BranchPrefix: " wave ", WorktreeAsCwd: true, Borrow: &[]string{objects}}
	_, asked, ok := resolveTemplateWorktreeInputs(httptest.NewRecorder(), "", &request)
	require.True(t, ok)
	assert.Equal(t, &db.WavePerAgentWorktrees{Repo: repo, FromBranch: "main", BranchPrefix: "wave", WorktreeAsCwd: true}, asked)
	assert.Equal(t, " wave ", request.BranchPrefix, "the request stays as it came")
}

func TestRequestApprovals_NotForever(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/worktrees/prepare", nil)
	c := writeProofApprovalContinuation{perm: "p", path: "/v1/worktrees/prepare"}
	requestApprovals{}.approve(r, c)
	given := approvalsOf(r)
	assert.True(t, given.has(c))
	assert.False(t, given.has(writeProofApprovalContinuation{perm: "p", path: "/v1/templates/x/deploy"}), "another route")
	assert.WithinDuration(t, time.Now().Add(approvalsTime), given.until, time.Minute)

	given.until = time.Now().Add(-time.Second)
	assert.False(t, given.has(c))
	given.approve(r, c)
	assert.Equal(t, given.until, approvalsOf(r).until, "it isn't prolonged")
}
