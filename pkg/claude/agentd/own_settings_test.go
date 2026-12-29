package agentd

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
)

func TestRequireOwnSettings(t *testing.T) {
	setupTestDB(t)
	w := newRealGitFetchWorld(t)
	linked := filepath.Join(w.root, "linked")
	w.mustGit(w.agent, "worktree", "add", "-q", "-b", "other", linked)
	// Known before: git itself stops at some of the settings below.
	gitDirs := map[string]string{w.agent: filepath.Join(w.agent, ".git"), linked: filepath.Join(w.agent, ".git", "worktrees", "linked")}
	check := func(convID, root string) *proxyFault {
		return requireOwnSettings(context.Background(), convID, root, gitDirs[root], filepath.Join(w.agent, ".git"))
	}
	w.mustGit(w.agent, "config", "extensions.worktreeConfig", "true")
	write := func(name, content string) string {
		path := filepath.Join(w.root, name)
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		return path
	}
	outside := write("outside", "[some]\n\tthing = x\n")
	write("agent/.gitconfig", "[some]\n\tthing = x\n")
	write("agent/.git/more", "[include]\n\tpath = most\n")
	write("agent/.git/most", "[some]\n\tthing = x\n")
	write("agent/.git/leads", "[include]\n\tpath = "+outside+"\n")
	require.NoError(t, os.Symlink(outside, filepath.Join(w.agent, ".git", "link")))
	require.NoError(t, os.Mkdir(filepath.Join(w.root, "folder"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(w.root, "folder"), filepath.Join(w.agent, ".git", "folder")))

	// folder/../between is beside the folder that the link leads to.
	write("between", "[include]\n\tpath = outside\n")
	require.NoError(t, os.MkdirAll(filepath.Join(w.agent, ".git", "a", "b"), 0o755))
	require.NoError(t, os.Symlink("a/b", filepath.Join(w.agent, ".git", "within")))
	write("agent/.git/a/next", "[include]\n\tpath = there\n")
	require.NoError(t, os.Symlink(outside, filepath.Join(w.agent, ".git", "a", "there")))

	for _, tc := range []struct {
		key, value string
		refused    bool
	}{
		{"include.path", "../.gitconfig", false},
		{"include.path", filepath.Join(w.agent, ".gitconfig"), false},
		{"include.path", "more", false},
		{"include.path", "not-there", false},
		{"include.path", outside, true},
		{"include.path", "../../outside", true},
		{"include.path", "../../not-there", true},
		{"include.path", "~/outside", true},
		{"include.path", "~root/x", true},
		{"include.path", "%(prefix)/etc/x", true},
		{"include.path", ":(optional)" + outside, true},
		{"include.path", "link", true},
		{"include.path", "folder/../outside", true},
		{"include.path", "leads", true},
		{"include.path", "folder/../between", true},
		{"include.path", "within/../next", true},
		{"Include.Path", outside, true},
		{"includeIf.gitdir:/nowhere/.path", outside, true},
		{"includeIf.onbranch:a.b.path", outside, true},
	} {
		for _, file := range []string{"config", "config.worktree"} {
			w.mustGit(w.root, "config", "--file", filepath.Join(w.agent, ".git", file), "--add", tc.key, tc.value)
			for _, root := range []string{w.agent, linked} {
				fault := check("sandboxed", root)
				if !tc.refused {
					assert.Nil(t, fault, "%s = %s: %+v", tc.key, tc.value, fault)
					continue
				}
				if assert.NotNil(t, fault, "%s = %s in %s", tc.key, tc.value, file) {
					assert.Equal(t, "config_include_refused", fault.Code)
					assert.NotContains(t, fault.Msg, w.root)
				}
			}
			w.mustGit(w.root, "config", "--file", filepath.Join(w.agent, ".git", file), "--unset-all", tc.key)
		}
	}

	require.NoError(t, db.SaveSession(&db.SessionRow{ID: "sandboxed", ConvID: "sandboxed", Harness: harness.DefaultName, Cwd: linked}))
	root, fault := resolveProxyRepo(context.Background(), w.session.gitPath, "sandboxed")
	require.Nil(t, fault, "%+v", fault)
	assert.Equal(t, linked, root)
	w.mustGit(linked, "config", "--worktree", "include.path", outside)
	_, fault = resolveProxyRepo(context.Background(), w.session.gitPath, "sandboxed")
	require.NotNil(t, fault)
	assert.Equal(t, "config_include_refused", fault.Code)
	assert.NotNil(t, check("sandboxed", linked))
	assert.Nil(t, check("sandboxed", w.agent), "it's the other work tree's")
	require.NoError(t, db.SaveSession(&db.SessionRow{ID: "open", ConvID: "open", Harness: harness.DefaultName, HarnessBuiltinMode: harness.ClaudeSandboxOff}))
	assert.Nil(t, check("open", linked), "an agent without a sandbox")
	w.mustGit(linked, "config", "--worktree", "--unset-all", "include.path")

	for _, name := range []string{"remotes", "branches"} {
		folder := filepath.Join(w.agent, ".git", name)
		require.NoError(t, os.MkdirAll(folder, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(folder, "own"), []byte("URL: x\n"), 0o600))
		assert.Nil(t, check("sandboxed", w.agent))
		require.NoError(t, os.Symlink(outside, filepath.Join(folder, "x")))
		for _, root := range []string{w.agent, linked} {
			if fault := check("sandboxed", root); assert.NotNil(t, fault, name) {
				assert.Equal(t, "git_dir_redirected", fault.Code)
			}
		}
		require.NoError(t, os.RemoveAll(folder))
	}

	info := filepath.Join(w.agent, ".git", "info")
	require.NoError(t, os.Symlink(outside, filepath.Join(info, "grafts")))
	assert.NotNil(t, check("sandboxed", linked))
	require.NoError(t, os.Remove(filepath.Join(info, "grafts")))
	assert.Nil(t, check("sandboxed", linked))
	require.NoError(t, os.Rename(info, filepath.Join(w.root, "info")))
	require.NoError(t, os.Symlink(filepath.Join(w.root, "info"), info))
	assert.NotNil(t, check("sandboxed", linked))
	require.NoError(t, os.Remove(info))

	// The common directory's settings count, wherever the work tree's own folder is.
	admin, moved := filepath.Join(w.agent, ".git", "worktrees", "linked"), filepath.Join(w.root, "e", "w", "linked")
	require.NoError(t, os.MkdirAll(filepath.Dir(moved), 0o755))
	require.NoError(t, os.Rename(admin, moved))
	require.NoError(t, os.Symlink(moved, admin))
	require.NoError(t, os.WriteFile(filepath.Join(moved, "commondir"), []byte(filepath.Join(w.agent, ".git")+"\n"), 0o600))
	_, fault = resolveProxyRepo(context.Background(), w.session.gitPath, "sandboxed")
	assert.Nil(t, fault, "%+v", fault)
	write("e/config", "")
	w.mustGit(w.agent, "config", "include.path", outside)
	_, fault = resolveProxyRepo(context.Background(), w.session.gitPath, "sandboxed")
	require.NotNil(t, fault)
	assert.Equal(t, "config_include_refused", fault.Code)
	w.mustGit(w.agent, "config", "--unset-all", "include.path")

	require.NoError(t, os.Rename(filepath.Join(w.agent, ".git", "config"), filepath.Join(w.root, "config")))
	require.NoError(t, os.Symlink(filepath.Join(w.root, "config"), filepath.Join(w.agent, ".git", "config")))
	assert.NotNil(t, check("sandboxed", linked))
}

func TestRequireOwnRepository(t *testing.T) {
	setupTestDB(t)
	w := newRealGitFetchWorld(t)
	common := filepath.Join(w.agent, ".git")
	check := func(convID string) *proxyFault { return requireOwnRepository(context.Background(), convID, w.agent) }
	assert.Nil(t, check("sandboxed"), "there are none")
	w.mustGit(w.agent, "worktree", "add", "-q", "-b", "other", filepath.Join(w.root, "linked"))
	require.NoError(t, os.WriteFile(filepath.Join(common, "worktrees", ".DS_Store"), nil, 0o600))
	assert.Nil(t, check("sandboxed"))
	require.NoError(t, db.SaveSession(&db.SessionRow{ID: "open", ConvID: "open", Harness: harness.DefaultName, HarnessBuiltinMode: harness.ClaudeSandboxOff}))

	own := filepath.Join(common, "worktrees", "linked")
	for _, path := range []string{filepath.Join(own, "gitdir"), filepath.Join(own, "locked"), filepath.Join(own, "HEAD"), filepath.Join(own, "commondir"), own, filepath.Dir(own)} {
		aside := filepath.Join(w.root, "aside")
		if _, err := os.Lstat(path); err != nil {
			require.NoError(t, os.WriteFile(path, nil, 0o600))
		}
		require.NoError(t, os.Rename(path, aside))
		require.NoError(t, os.Symlink(aside, path))
		if fault := check("sandboxed"); assert.NotNil(t, fault, path) {
			assert.Equal(t, "git_dir_redirected", fault.Code)
		}
		assert.Nil(t, check("open"), "an agent without a sandbox")
		require.NoError(t, os.Remove(path))
		require.NoError(t, os.Rename(aside, path))
		assert.Nil(t, check("sandboxed"))
	}

	// The common directory's files and settings too.
	aside := filepath.Join(w.root, "aside")
	require.NoError(t, os.WriteFile(aside, nil, 0o600))
	require.NoError(t, os.RemoveAll(filepath.Join(common, "packed-refs")))
	require.NoError(t, os.Symlink(aside, filepath.Join(common, "packed-refs")))
	assert.NotNil(t, check("sandboxed"))
	require.NoError(t, os.Remove(filepath.Join(common, "packed-refs")))
	w.mustGit(w.agent, "config", "include.path", aside)
	assert.NotNil(t, check("sandboxed"))
	w.mustGit(w.agent, "config", "--unset", "include.path")
	assert.Nil(t, check("sandboxed"))
}

// An agent's worktree is what tclaude started it in or made for it, and that's
// what is removed.
func TestAgentsOwnWorktree(t *testing.T) {
	setupTestDB(t)
	w := newRealGitFetchWorld(t)
	add := func(name string) string {
		at := filepath.Join(w.root, name)
		w.mustGit(w.agent, "worktree", "add", "-q", "-b", name, at)
		return at
	}
	agent := func(id, mode, cwd string) string {
		agentID, err := db.AllocateAgent(id, "spawn")
		require.NoError(t, err)
		require.NoError(t, db.SaveSession(&db.SessionRow{ID: id, ConvID: id, Harness: harness.DefaultName, HarnessBuiltinMode: mode, Cwd: cwd}))
		return agentID
	}
	paths := func(others []agentWorktreeView) (out []string) {
		for _, wt := range others {
			out = append(out, wt.Why+" "+wt.Path)
		}
		return out
	}
	others := func(id string) []string { return paths(otherAgentWorktrees(id, inspectAgentWorktree(id))) }

	// Made for it, by whoever spawned it, and it's the first one there.
	linked := add("linked")
	recordWorktreeMade(w.agent, "linked", linked, "")
	second := agent("second", "", linked)
	bindWorktreeMade(second, "agt_somebody", linked)
	assert.Equal(t, "none", inspectAgentWorktree("second").Kind, "somebody else had it made")
	bindWorktreeMade(agent("sandboxed", "", linked), "", "", linked)
	bindWorktreeMade(second, "", linked)
	assert.Equal(t, "none", inspectAgentWorktree("second").Kind)
	assert.Equal(t, []string{"started " + linked}, others("second"))
	wt := inspectAgentWorktree("sandboxed")
	assert.Equal(t, linked, wt.Path)
	assert.Equal(t, "linked", wt.Kind)
	assert.True(t, wt.Sandboxed)
	assert.Empty(t, worktreeNotAsSeen(wt))
	assert.Empty(t, others("sandboxed"))

	// Where it edited last stays its own choice; one of another repository isn't
	// offered for an agent in a sandbox.
	other := add("other")
	theirs := filepath.Join(w.root, "theirs")
	w.mustGit(w.root, "init", "-q", filepath.Join(w.root, "their-repo"))
	w.mustGit(filepath.Join(w.root, "their-repo"), "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "one")
	w.mustGit(filepath.Join(w.root, "their-repo"), "worktree", "add", "-q", "-b", "theirs", theirs)
	agent("open", harness.ClaudeSandboxOff, w.agent)
	for id, want := range map[string][]string{"sandboxed": nil, "open": {"edited " + theirs}} {
		require.NoError(t, db.UpsertAgentWorkdir(id, other, other, "other"))
		assert.Equal(t, []string{"edited " + other}, others(id), id)
		require.NoError(t, db.UpsertAgentWorkdir(id, theirs, theirs, "theirs"))
		assert.Equal(t, want, others(id), id)
	}
	assert.Equal(t, linked, inspectAgentWorktree("sandboxed").Path)
	assert.Equal(t, "none", inspectAgentWorktree("open").Kind)

	// What was shown is what is removed: not with changes that came since.
	require.NoError(t, db.UpsertAgentWorkdir("sandboxed", other, other, "other"))
	shown := func() []agentWorktreeView {
		return agentWorktreeClaimSnapshot{complete: true}.resolveOthers("sandboxed", wt, nil)
	}
	clean := shown()[0]
	assert.False(t, clean.Unsaved)
	unsaved := filepath.Join(other, "unsaved")
	require.NoError(t, os.WriteFile(unsaved, nil, 0o600))
	_, ok := chosenOthers("sandboxed", nil, agentWorktreeClaimSnapshot{complete: true}, []string{clean.id()})
	assert.False(t, ok)
	chosen, ok := chosenOthers("sandboxed", nil, agentWorktreeClaimSnapshot{complete: true}, []string{shown()[0].id()})
	require.True(t, ok)
	require.Len(t, chosen, 1)
	assert.True(t, chosen[0].Unsaved)
	require.NoError(t, db.UpsertAgentWorkdir("sandboxed", linked, linked, "linked")) // else it's in use
	assert.Contains(t, applyOneWorktreeCleanup(clean), "has unsaved changes")
	assert.FileExists(t, unsaved)
	assert.Equal(t, "worktree removed", applyOneWorktreeCleanup(chosen[0]))
	assert.NoDirExists(t, other)

	// A link where it was started leads to what isn't its own, and neither is offered.
	within := add("within")
	recordWorktreeMade(w.agent, "within", within, "")
	bindWorktreeMade(agent("within", "", within), "", within)
	require.Equal(t, within, inspectAgentWorktree("within").Path)
	require.NoError(t, os.Rename(within, within+"-aside"))
	require.NoError(t, os.Symlink(theirs, within))
	assert.Equal(t, "none", inspectAgentWorktree("within").Kind)
	assert.Empty(t, others("within"))
	require.NoError(t, os.Remove(within))

	// One that was made again at the same path is another one, also with the same
	// inode, which it can get.
	w.mustGit(w.agent, "worktree", "prune")
	require.NoError(t, os.RemoveAll(within+"-aside"))
	w.mustGit(w.agent, "worktree", "add", "-q", within, "-b", "again")
	made, err := db.WorktreeMadeAt(within)
	require.NoError(t, err)
	made.Inode = worktree.IdentityOf(within).Inode()
	require.NoError(t, db.RecordWorktreeMade(*made))
	later := time.Now().Add(time.Minute)
	require.NoError(t, os.Chtimes(filepath.Join(within, ".git"), later, later))
	assert.Equal(t, "none", inspectAgentWorktree("within").Kind)
	assert.Equal(t, []string{"started " + within}, others("within"))

	// Its folder is gone, its registration isn't; then neither is there.
	gone := add("gone")
	recordWorktreeMade(w.agent, "gone", gone, "")
	bindWorktreeMade(agent("gone", "", gone), "", gone)
	require.NoError(t, os.RemoveAll(gone))
	forgetWorktreesGone()
	assert.Equal(t, w.agent, inspectAgentWorktree("gone").RepoRoot)
	w.mustGit(w.agent, "worktree", "prune")
	away := w.agent + "-away" // the disk with the repository isn't there
	require.NoError(t, os.Rename(w.agent, away))
	forgetWorktreesGone()
	made, err = db.WorktreeMadeAt(gone)
	require.NoError(t, err)
	assert.NotNil(t, made)
	require.NoError(t, os.Rename(away, w.agent))
	forgetWorktreesGone()
	made, err = db.WorktreeMadeAt(gone)
	require.NoError(t, err)
	assert.Nil(t, made)

	// One whose agent is enrolled later than it started.
	late := add("late")
	recordWorktreeMade(w.agent, "late", late, "")
	agent("late", "", late)
	bindPendingWorktree("late", &db.PendingSpawn{}, late)
	is := inspectAgentWorktree("late")
	assert.Equal(t, late, is.Path)

	// It was shown without unsaved changes, and some came before its removal.
	is, changed, ask := is.askedUnsaved("late", url.Values{"expected_unsaved": {"0"}})
	require.False(t, changed)
	require.Nil(t, ask)
	require.NoError(t, os.WriteFile(filepath.Join(late, "unsaved"), nil, 0o600))
	assert.Contains(t, keptForUnsaved(is), "has unsaved changes")
	_, changed, _ = is.askedUnsaved("late", url.Values{"expected_unsaved": {"0"}})
	assert.True(t, changed)
	_, changed, ask = is.askedUnsaved("late", nil)
	assert.False(t, changed)
	require.NotNil(t, ask, "who doesn't say it is asked")
	assert.Equal(t, []string{"unsaved"}, ask.Worktrees[0].Files)

	// Those that were known may go; one that came later keeps the worktree.
	is, _, ask = is.askedUnsaved("late", url.Values{"discard_changes": {"1"}})
	require.Nil(t, ask)
	assert.Empty(t, keptForUnsaved(is))
	require.NoError(t, os.WriteFile(filepath.Join(late, "later"), nil, 0o600))
	assert.Contains(t, keptForUnsaved(is), "that weren't there when it was asked: 1 file (later)")

	// Not to be able to tell counts as changes, also when it's only so at the end.
	restore := worktreeChangesFn
	worktreeChangesFn = func(string) ([]string, error) { return nil, errors.New("can't tell") }
	assert.Contains(t, keptForUnsaved(is), "can't be told")
	_, _, ask = is.askedUnsaved("late", nil)
	require.NotNil(t, ask)
	assert.True(t, ask.Worktrees[0].Unknown)
	assert.Empty(t, keptForUnsaved(func() agentWorktreeView { is := is; is.Discard, is.Unknown = true, true; return is }()), "that was said, and accepted")
	worktreeChangesFn = restore

	// Consent is for what was shown, not for what came until it was given.
	saw := is.withUnsaved().id()
	allowed, changed, _ := is.askedUnsaved("late", url.Values{"expected_unsaved": {saw}})
	assert.True(t, allowed.Discard && !changed)
	require.NoError(t, os.WriteFile(filepath.Join(late, "latest"), nil, 0o600))
	_, changed, _ = is.askedUnsaved("late", url.Values{"expected_unsaved": {saw}})
	assert.True(t, changed)

	// Where the agent couldn't write it stays anyway, so nobody is asked.
	is.OutOfReach = true
	_, changed, ask = is.askedUnsaved("late", nil)
	assert.True(t, !changed && ask == nil)

	// Picking up an AWB issue has it made in the daemon itself.
	var picked agentwire.WorktreePrepareResponse
	require.NoError(t, internalHumanJSON(handleWorktreePrepare, worktreePreparePath, agentwire.WorktreePrepareRequest{Repo: w.agent, Branch: "issue", Base: "linked"}, &picked))
	bindWorktreeMade(agent("worker", "", picked.Path), "", picked.Path, picked.Path)
	assert.Equal(t, picked.Path, inspectAgentWorktree("worker").Path)

	// One for a whole group is made for none of them.
	shared := add("shared")
	recordWorktreeMade(w.agent, "shared", shared, "")
	worktreeOfTheGroup("", shared)
	bindWorktreeMade(agent("member", "", shared), "", shared)
	assert.Equal(t, "none", inspectAgentWorktree("member").Kind)

	// A folder that git doesn't know is kept, and that's what is said.
	unknown := agentWorktreeView{Path: t.TempDir(), Kind: "linked"}
	assert.Contains(t, worktreeNotRemoved(unknown), "worktree kept")
	unknown.Path = filepath.Join(unknown.Path, "gone")
	assert.Equal(t, worktreeGone, worktreeNotRemoved(unknown))

	// Another folder at the same path isn't the one that was seen.
	moved := filepath.Join(w.root, "moved")
	require.NoError(t, os.Rename(linked, moved))
	require.NoError(t, os.Mkdir(linked, 0o755))
	content, err := os.ReadFile(filepath.Join(moved, ".git"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(linked, ".git"), content, 0o600))
	assert.Contains(t, worktreeNotAsSeen(wt), "another folder")
	require.NoError(t, os.RemoveAll(linked))
	require.NoError(t, os.Rename(moved, linked))
	assert.Empty(t, worktreeNotAsSeen(wt))

	// The files of its repository have to be the repository's own, not what its
	// settings include.
	w.mustGit(w.agent, "config", "include.path", filepath.Join(w.root, "elsewhere"))
	assert.Empty(t, worktreeNotAsSeen(wt))
	aside, refs := filepath.Join(w.root, "aside"), filepath.Join(w.agent, ".git", "packed-refs")
	w.mustGit(w.agent, "pack-refs", "--all")
	require.NoError(t, os.Rename(refs, aside))
	require.NoError(t, os.Symlink(aside, refs))
	assert.Contains(t, worktreeNotAsSeen(wt), "worktree kept, remove "+linked+" by hand")
	wt.Sandboxed = false
	assert.Empty(t, worktreeNotAsSeen(wt), "an agent without a sandbox")
	require.NoError(t, os.Remove(refs))
}

func TestWithoutGitsWords(t *testing.T) {
	err := errors.New("fatal: unexpected line: some words")
	assert.NotContains(t, withoutGitsWords("agent", "list worktrees", err), "some words")
	assert.Contains(t, withoutGitsWords("", "list worktrees", err), "some words", "the operator")
}

// What isn't an address isn't repeated.
func TestDescribeProxyRemote_onlyAddresses(t *testing.T) {
	w := newRealGitFetchWorld(t)
	for _, line := range []string{"some plain text", "plaintext", "plain:text", "plaintext:x/../y", "https://plaintext:99/a/b", "https://a:plaintext@host/a/b",
		"ssh://plain!text/a/b", "https://host/plaintext/%2e%2e/b", "https://%zzplaintext/a/b", "ext::plaintext", "/plaintext"} {
		w.mustGit(w.agent, "config", "remote.origin.url", line)
		view := describeProxyRemote(context.Background(), w.session, "origin", "", nil)
		assert.False(t, view.Allowed)
		assert.Empty(t, view.FetchURL+view.PushURL)
		assert.Contains(t, view.RefusedFor, "not an address that the proxy can use")
		assert.NotContains(t, view.RefusedFor, "plain!text")
		assert.NotContains(t, view.RefusedFor, "plaintext")
		assert.NotContains(t, view.RefusedFor, "plain text")
		_, fault := resolveProxyRemote(context.Background(), w.session, "origin")
		if assert.NotNil(t, fault, line) {
			assert.NotContains(t, fault.Msg, "plaintext")
			assert.NotContains(t, fault.Msg, "plain!text")
			assert.NotContains(t, fault.Msg, "plain text")
		}
	}
	w.mustGit(w.agent, "config", "remote.origin.url", "https://word@github.com/a/b.git")
	assert.Equal(t, "https://github.com/a/b.git", describeProxyRemote(context.Background(), w.session, "origin", "", nil).FetchURL)
}

func TestWithoutLogin(t *testing.T) {
	for address, want := range map[string]string{
		"https://github.com/a/b":           "https://github.com/a/b",
		"https://name:word@github.com/a/b": "https://github.com/a/b",
		"https://word@github.com/a/b":      "https://github.com/a/b",
		"https://a@b:c@github.com":         "https://github.com",
		"HTTP://name:word@host:80/a@b":     "HTTP://host:80/a@b",
		"ssh://git@github.com/a/b":         "ssh://git@github.com/a/b",
		"ssh://git:word@github.com/a/b":    "ssh://github.com/a/b",
		"git@github.com:a/b":               "git@github.com:a/b",
		"name:word@github.com:a/b":         "github.com:a/b",
		"/some/folder@2x":                  "/some/folder@2x",
	} {
		assert.Equal(t, want, withoutLogin(address))
	}
}
