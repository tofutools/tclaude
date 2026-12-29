package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func repositoryGit(t *testing.T, args ...string) {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...).CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

// What a start opens for its repository is no more than its profile's rules allow.
func TestRepositoryDirs_keepToTheProfile(t *testing.T) {
	root := testutil.CanonicalTempDir(t)
	at := func(name string) string { return filepath.Join(root, name) }
	repositoryGit(t, "init", "-q", at("git/main"))
	repositoryGit(t, "-C", at("git/main"), "commit", "-q", "--allow-empty", "-m", "c")
	repositoryGit(t, "-C", at("git/main"), "worktree", "add", "-q", "-b", "b", at("work/tree"))
	entry := "git/main/.git/worktrees/tree"
	both := []string{at("git/main"), at(entry)}

	const read, write, deny = sandboxpolicy.AccessRead, sandboxpolicy.AccessWrite, sandboxpolicy.AccessDeny
	type rules map[string]sandboxpolicy.Access
	for name, tc := range map[string]struct {
		rules  rules
		want   []string
		denied bool
	}{
		"no rules":                               {nil, both, false},
		"deny on it, write on its git directory": {rules{"git/main": deny, "git/main/.git": write}, []string{at(entry)}, false},
		"read around it":                         {rules{"git": read}, both, false},
		"deny on it":                             {rules{"git/main": deny}, nil, true},
		"deny around it":                         {rules{"git": deny}, nil, true},
		"deny around it and the start":           {rules{".": deny}, both, false},
		"closer deny":                            {rules{".": deny, "git": deny}, nil, true},
		"deny on the git directory":              {rules{"git/main/.git": deny}, []string{at("git/main")}, true},
		"write below a deny":                     {rules{"git": deny, "git/main": write}, both, false},
		"write on the git directory":             {rules{"git/main/.git": write}, []string{at(entry)}, false},
		"write on the entries":                   {rules{"git/main/.git/worktrees": write}, []string{at(entry)}, true},
		"write on another folder in it":          {rules{"git/main/docs": write}, both, false},
		"write around it":                        {rules{"git": write}, both, false},
		"write around it, read on it":            {rules{"git": write, "git/main": read}, both, false},
		"write inside, read on the main":         {rules{"git/main": read, "git/main/.git": write}, []string{at(entry)}, false},
	} {
		t.Run(name, func(t *testing.T) {
			var grants []sandboxpolicy.FilesystemGrant
			for path, access := range tc.rules {
				grants = append(grants, sandboxpolicy.FilesystemGrant{Path: at(path), Access: access})
			}
			assert.Equal(t, tc.want, RepositoryDirs(grants, at("work/tree"), both))

			snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{Filesystem: grants}}
			spec, err := BuildTclaudeLayerLaunchSpec(TclaudeLayerLaunchInput{
				HarnessName: harness.DefaultName, StateRoot: at("state"), Cwd: at("work/tree"), GitWriteDirs: both, Snapshot: snapshot,
			})
			require.NoError(t, err)
			for _, dir := range both {
				assert.Equal(t, contains(tc.want, dir), contains(spec.Contract.WriteDirs, dir), "%s in the launch", dir)
			}
			if tc.denied {
				notice := RepositoryNotice(snapshot, at("work/tree"))
				require.NotNil(t, notice)
				if name == "write on the entries" {
					assert.Contains(t, notice.Detail, "the sandbox profile opens only a part of its git directory")
				} else {
					assert.Contains(t, notice.Detail, "the sandbox profile denies "+at("git"))
				}
				assert.Contains(t, notice.Detail, "allow writing "+at("git/main/.git"))
			} else {
				assert.Nil(t, RepositoryNotice(snapshot, at("work/tree")))
			}
		})
	}
	t.Run("deny around it and the start, in the launch's plan", func(t *testing.T) {
		want := []string{at("work/tree"), at("git/main/.git"), at(entry)}
		assert.Equal(t, want, denyNarrowedGitWriteDirs(at("work/tree"), "", both))
		assert.Equal(t, want, RepositoryDirs([]sandboxpolicy.FilesystemGrant{{Path: root, Access: deny}}, at("work/tree"), want))
	})
	t.Run("start in the main folder", func(t *testing.T) {
		dirs := []string{at("git/main"), at("git/main/.git")}
		require.NoError(t, os.MkdirAll(at("git/main/docs"), 0o755))
		assert.Equal(t, dirs, RepositoryDirs([]sandboxpolicy.FilesystemGrant{{Path: at("git/main/.git"), Access: write}}, at("git/main/docs"), dirs))
	})
}

func contains(dirs []string, dir string) bool {
	for _, d := range dirs {
		if d == dir {
			return true
		}
	}
	return false
}

// The notice names the folder and the way to open it, once, and goes when it's
// settled.
func TestNoteRepository(t *testing.T) {
	root := testutil.CanonicalTempDir(t)
	tree, store := filepath.Join(root, "it's a tree"), filepath.Join(root, "store.git")
	repositoryGit(t, "init", "-q", "--separate-git-dir", store, tree)
	claude, _ := harness.Get(harness.DefaultName)
	layer := sandboxpolicy.ImplementationTclaudeLayer
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{AccessNotices: []sandboxpolicy.AccessNotice{{Reason: "other"}}}}

	assert.Empty(t, NoteRepository(claude, harness.ClaudeSandboxOff, sandboxpolicy.ImplementationOff, tree, snapshot), "nothing keeps it out")
	for range 2 {
		note := NoteRepository(claude, harness.ClaudeSandboxOff, layer, tree, snapshot, nil)
		assert.Contains(t, note, store)
		assert.Contains(t, note, `say so once, outside the sandbox, and start the agent again: git -C '`+root+`/it'\''s a tree' config core.worktree '`+root+`/it'\''s a tree'`)
		assert.Len(t, snapshot.Effective.AccessNotices, 2)
	}
	allowed := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		Filesystem: []sandboxpolicy.FilesystemGrant{{Path: store, Access: sandboxpolicy.AccessWrite}}}}
	assert.Empty(t, NoteRepository(claude, harness.ClaudeSandboxOff, layer, tree, allowed), "the profile opens it")

	repositoryGit(t, "-C", tree, "config", "core.worktree", tree)
	assert.Empty(t, NoteRepository(claude, harness.ClaudeSandboxOff, layer, tree, snapshot))
	assert.Len(t, snapshot.Effective.AccessNotices, 1)
}

// A path can hold anything; the notice shows it on one line and gives no command
// with it.
func TestRepositoryNotice_unprintable(t *testing.T) {
	root := testutil.CanonicalTempDir(t)
	tree := filepath.Join(root, "a\nb\x1b[2J")
	repositoryGit(t, "init", "-q", "--separate-git-dir", filepath.Join(root, "store.git"), tree)
	notice := RepositoryNotice(nil, tree)
	require.NotNil(t, notice)
	assert.Equal(t, notice.Detail, printable(notice.Detail))
	assert.NotContains(t, notice.Detail, "git -C")
	assert.Contains(t, notice.Detail, "allow writing "+filepath.Join(root, "store.git"))
}

// Where the .git leads to nothing, no command would help.
func TestRepositoryNotice_noGitDirectoryThere(t *testing.T) {
	root := testutil.CanonicalTempDir(t)
	tree, store := filepath.Join(root, "tree"), filepath.Join(root, "store.git")
	repositoryGit(t, "init", "-q", "--separate-git-dir", store, tree)
	require.NoError(t, os.RemoveAll(store))
	notice := RepositoryNotice(nil, tree)
	require.NotNil(t, notice)
	assert.Contains(t, notice.Detail, "leads to "+store+", and no git directory is there")
	assert.NotContains(t, notice.Detail, "git -C")
}
