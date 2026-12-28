package gitwork

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// pulls makes a server of the repository and a clone of it, which is w.repo then.
// The first world has the repository that is pushed from.
func pulls(t *testing.T) (from, w world) {
	from = newWorldWithDB(t)
	from.write("repo/f", "one\n", 0o644)
	from.commit()
	w = from
	server := from.server()
	from.git("remote", "add", "origin", server)
	w.repo = filepath.Join(w.root, "clone")
	from.git("clone", "-q", server, w.repo)
	return from, w
}

func (w world) pull(u Update) (Updated, error) {
	w.t.Helper()
	_, err := Fetch(context.Background(), w.repo, "origin", false)
	require.NoError(w.t, err)
	if u.Root == "" {
		u.Root = w.repo
	}
	if u.Branch == "" {
		u.Branch = "main"
	}
	u.Upstream = "refs/remotes/origin/main"
	done, err := u.Do(context.Background())
	left, globErr := filepath.Glob(filepath.Join(w.root, ".tclaude", "data", "git-own", "*"))
	require.NoError(w.t, globErr)
	assert.Empty(w.t, left)
	return done, err
}

func (w world) pushes(content string) {
	w.t.Helper()
	w.write("repo/f", content, 0o644)
	w.commit()
	w.git("push", "-q", "origin", "HEAD:main")
}

func fetchErr(ctx context.Context, repo string, prune bool) error {
	_, err := Fetch(ctx, repo, "origin", prune)
	return err
}

func TestUpdate(t *testing.T) {
	from, w := pulls(t)
	from.pushes("two\n")
	before := w.git("rev-parse", "HEAD")
	done, err := w.pull(Update{})
	require.NoError(t, err)
	assert.True(t, done.Begun)
	assert.Empty(t, done.LeftOut)
	assert.Empty(t, done.Failed)
	assert.Equal(t, "two\n", w.read("clone/f"))
	w.clean(w.repo)
	assert.Equal(t, before, w.git("rev-parse", "ORIG_HEAD"), "git reset --hard ORIG_HEAD goes back")
	assert.Equal(t, before, w.git("rev-parse", "HEAD@{1}"))
	assert.Equal(t, from.git("rev-parse", "HEAD"), w.git("rev-parse", "HEAD"))

	w.git("switch", "-q", "-c", "other")
	w.git("branch", "-q", "-D", "main")
	from.pushes("three\n")
	w.write("clone/f", "edited\n", 0o644)
	w.write("clone/untracked", "", 0o644)
	_, err = w.pull(Update{Switch: true, Create: true})
	require.ErrorContains(t, err, "would be overwritten")
	assert.Equal(t, "edited\n", w.read("clone/f"))
	done, err = w.pull(Update{Switch: true, Create: true, Discard: true})
	require.NoError(t, err)
	assert.NoError(t, done.NoUpstream)
	assert.Equal(t, "three\n", w.read("clone/f"))
	assert.NoFileExists(t, filepath.Join(w.repo, "untracked"))
	assert.Equal(t, "main", w.git("symbolic-ref", "--short", "HEAD"))
	assert.Equal(t, "refs/heads/main", w.git("config", "branch.main.merge"))
	w.clean(w.repo)
	w.git("fsck")
}

func TestUpdate_inALinkedOne(t *testing.T) {
	from, w := pulls(t)
	w.git("switch", "-q", "-c", "other")
	linked := filepath.Join(w.root, "linked")
	w.git("worktree", "add", "-q", linked, "main")
	from.pushes("two\n")
	_, err := w.pull(Update{Root: linked})
	require.NoError(t, err)
	assert.Equal(t, "two\n", w.read("linked/f"))
	assert.Equal(t, "one\n", w.read("clone/f"))
	w.clean(linked)
	w.clean(w.repo)
	assert.Equal(t, "other", w.git("symbolic-ref", "--short", "HEAD"))
}

func TestUpdate_withoutACommit(t *testing.T) {
	from, w := pulls(t)
	from.pushes("two\n")
	w.repo = filepath.Join(w.root, "empty")
	from.git("init", "-q", w.repo)
	w.git("remote", "add", "origin", filepath.Join(w.root, "server.git"))
	_, err := w.pull(Update{})
	require.NoError(t, err)
	assert.Equal(t, "two\n", w.read("empty/f"))
	w.clean(w.repo)
}

func TestUpdate_programs(t *testing.T) {
	from, w := pulls(t)
	seen := filepath.Join(w.repo, ".git", "seen") // where git may write
	mark := func(what string) string { return "echo " + what + " \"$@\" >> '" + seen + "'\n" }
	for _, hook := range []string{"post-merge", "post-checkout", "reference-transaction", "post-index-change"} {
		w.write("clone/.git/hooks/"+hook, "#!/bin/sh\n"+mark(hook), 0o755)
	}
	filter := w.write("filter/f", "#!/bin/sh\n"+mark("filter")+"tr a-z A-Z\n", 0o755) + "/f"
	w.git("config", "filter.f.smudge", filter)
	w.git("config", "filter.f.clean", "tr A-Z a-z")
	w.git("config", "core.fsmonitor", filter)
	w.git("config", "merge.f.driver", filter)
	from.write("repo/.gitattributes", "f filter=f merge=f\n", 0o644)
	from.pushes("two\n")
	require.NoError(t, os.RemoveAll(seen)) // from the settings above

	done, err := w.pull(Update{})
	require.NoError(t, err)
	assert.Equal(t, []string{"post-merge", "filter.f.smudge", "filter.f.clean"}, names(done.LeftOut))
	assert.NoFileExists(t, seen)
	assert.Equal(t, "two\n", w.read("clone/f"), "as it's stored")
	again, err := w.pull(Update{})
	require.NoError(t, err)
	assert.Empty(t, again.LeftOut, "there was nothing to do")

	w.allow(done.LeftOut)
	w.git("-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "switch", "-q", "-c", "other", "HEAD~1")
	require.NoError(t, os.RemoveAll(seen))
	old := w.git("rev-parse", "main")
	from.pushes("three\n")
	done, err = w.pull(Update{Switch: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"post-checkout"}, names(done.LeftOut))
	assert.Empty(t, done.Failed)
	assert.Equal(t, "THREE\n", w.read("clone/f"))
	said := w.read("clone/.git/seen")
	assert.Contains(t, said, "filter")
	assert.Contains(t, said, "post-merge 0\n")
	assert.NotContains(t, said, "post-checkout")

	w.allow(done.LeftOut)
	w.git("-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "switch", "-q", "other")
	from1 := w.git("rev-parse", "HEAD")
	require.NoError(t, os.RemoveAll(seen))
	done, err = w.pull(Update{Switch: true})
	require.NoError(t, err)
	assert.Empty(t, done.LeftOut)
	said = w.read("clone/.git/seen")
	assert.Contains(t, said, "post-checkout "+from1+" "+w.git("rev-parse", "main")+" 1\n")
	assert.NotContains(t, said, "post-merge", "there was nothing new")
	assert.NotEqual(t, old, w.git("rev-parse", "main"))

	from.pushes("four\n")
	w.write("clone/f", "edited\n", 0o644)
	done, err = w.pull(Update{Discard: true})
	require.NoError(t, err)
	assert.Empty(t, done.Failed)
	assert.Equal(t, "FOUR\n", w.read("clone/f"))
	changed, err := repogit.HasChanges(context.Background(), w.repo)
	require.NoError(t, err)
	assert.False(t, changed, "the next one can follow at once")

	programs, err := ForPull(context.Background(), w.repo)
	require.NoError(t, err)
	var all []string
	for _, p := range programs {
		all = append(all, p.Name)
	}
	assert.Equal(t, []string{"post-merge", "post-checkout", "filter.f.smudge", "filter.f.clean"}, all)
}

func TestUpdate_withoutAsking(t *testing.T) {
	from, w := pulls(t)
	seen := filepath.Join(w.repo, ".git", "seen")
	w.write("clone/.git/hooks/post-merge", "#!/bin/sh\necho \"$0\" > '"+seen+"'\n", 0o755)
	from.pushes("two\n")
	require.NoError(t, db.SetGitProgramsWithoutAsking(true, time.Now()))
	branch, _, err := DefaultBranch(context.Background(), w.repo, "origin")
	require.NoError(t, err)
	assert.Equal(t, "main", branch)
	done, err := w.pull(Update{})
	require.NoError(t, err)
	assert.True(t, done.Begun)
	assert.Empty(t, done.LeftOut)
	assert.Equal(t, "two\n", w.read("clone/f"))
	assert.Equal(t, ".git/hooks/post-merge\n", w.read("clone/.git/seen"), "from its own place")

	w.git("switch", "-q", "-c", "other")
	w.write("clone/.git/hooks/post-checkout", "#!/bin/sh\necho secret\nexit 4\n", 0o755)
	from.pushes("three\n")
	done, err = w.pull(Update{Switch: true})
	require.NoError(t, err, "only its hook failed")
	require.Len(t, done.Failed, 1)
	assert.Equal(t, 1, done.Failed[0].ExitCode)
	assert.Contains(t, done.Failed[0].Output, "secret")
	assert.Equal(t, "three\n", w.read("clone/f"))
	w.write("clone/f", "edited\n", 0o644)
	from.pushes("four\n")
	_, err = w.pull(Update{})
	require.ErrorContains(t, err, "Your local changes")
	assert.Equal(t, "edited\n", w.read("clone/f"))
}

func TestUpdate_LFS(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("Git LFS isn't installed")
	}
	from, w := pulls(t)
	from.git("lfs", "install", "--skip-repo")
	from.write("repo/.gitattributes", "*.big filter=lfs diff=lfs merge=lfs -text\n", 0o644)
	big := func(what string) string { return strings.Repeat(what, 1000) }
	push := func(what string) {
		from.write("repo/a.big", big(what), 0o644)
		from.commit()
		from.git("lfs", "push", "--all", "file://"+filepath.Join(w.root, "server.git"))
		from.git("push", "-q", "origin", "HEAD:main")
	}
	w.git("remote", "set-url", "origin", "file://"+filepath.Join(w.root, "server.git"))
	for _, what := range []string{"one ", "two ", "three "} { // each touches a file as new as the index
		push(what)
		done, err := w.pull(Update{})
		require.NoError(t, err)
		assert.NoError(t, done.NotFetched)
		assert.Empty(t, done.LeftOut)
		assert.Equal(t, big(what), w.read("clone/a.big"))
		w.clean(w.repo)
	}

	// Two commits are written then, with a.big in both.
	w.git("switch", "-q", "-c", "other", "HEAD~1")
	from.write("repo/b.big", big("new "), 0o644)
	from.write("repo/f", "with b\n", 0o644)
	from.commit()
	from.git("lfs", "push", "--all", "file://"+filepath.Join(w.root, "server.git"))
	from.git("push", "-q", "origin", "HEAD:main")
	done, err := w.pull(Update{Switch: true, Discard: true})
	require.NoError(t, err)
	assert.NoError(t, done.NotFetched)
	assert.Equal(t, big("three "), w.read("clone/a.big"))
	assert.Equal(t, big("new "), w.read("clone/b.big"))
	w.clean(w.repo)
}

func TestUpdate_stoppedByAFilter(t *testing.T) {
	from, w := pulls(t)
	w.write("clone/.git/hooks/post-merge", "#!/bin/sh\ntouch .git/seen\n", 0o755)
	w.git("config", "filter.f.smudge", "echo why >&2; false")
	w.git("config", "filter.f.required", "true")
	from.write("repo/.gitattributes", "z filter=f\n", 0o644)
	from.write("repo/z", "z\n", 0o644)
	from.pushes("two\n")
	w.allow(func() []gitallow.Note { done, _ := w.pull(Update{}); return done.LeftOut }())
	w.git("reset", "-q", "--hard", "HEAD~1")
	done, err := w.pull(Update{})
	require.Error(t, err)
	assert.True(t, done.Begun, "some files are there already")
	require.Len(t, done.Failed, 1)
	assert.Contains(t, done.Failed[0].Output, "why")
	assert.ErrorContains(t, err, "filter.f.smudge failed")
	assert.NotContains(t, err.Error(), "git-own")
	assert.NotContains(t, err.Error(), "why")
	assert.NoFileExists(t, filepath.Join(w.repo, ".git", "seen"), "it's for a merge that is done")
}

func TestUpdate_elsewhereMeanwhile(t *testing.T) {
	from, w := pulls(t)
	linked := filepath.Join(w.root, "linked")
	w.git("worktree", "add", "-q", "-b", "other", linked)
	from.pushes("two\n")
	w.write("private/f", "mine\n", 0o644)
	beforeTarget = func() {
		assert.NoError(t, os.Rename(linked, linked+".away"))
		assert.NoError(t, os.Symlink(filepath.Join(w.root, "private"), linked))
	}
	defer func() { beforeTarget = nil }()
	_, err := w.pull(Update{Root: linked, Branch: "other", Discard: true})
	require.ErrorContains(t, err, "isn't a work tree of the repository any more")
	assert.Equal(t, "mine\n", w.read("private/f"))
}

func TestFetch(t *testing.T) {
	from, w := pulls(t)
	ctx := context.Background()
	from.git("tag", "v1")
	from.git("push", "-q", "origin", "HEAD:refs/heads/a", "v1")
	require.NoError(t, fetchErr(ctx, w.repo, false))
	assert.Equal(t, from.git("rev-parse", "HEAD"), w.git("rev-parse", "refs/remotes/origin/a"))
	assert.Equal(t, w.git("rev-parse", "HEAD"), w.git("rev-parse", "v1"))
	from.git("push", "-q", "origin", ":refs/heads/a", "HEAD:refs/heads/a/b") // its name is a folder now
	require.Error(t, fetchErr(ctx, w.repo, false))
	assert.Contains(t, w.git("branch", "-r"), "origin/a\n")
	require.NoError(t, fetchErr(ctx, w.repo, true))
	assert.Contains(t, w.git("branch", "-r"), "origin/a/b")
	assert.NotEmpty(t, w.git("rev-parse", "main"), "the repository's own are none of a remote's")

	from.git("switch", "-q", "-c", "next")
	from.git("push", "-q", "origin", "next")
	from.git("-C", filepath.Join(w.root, "server.git"), "symbolic-ref", "HEAD", "refs/heads/next")
	branch, _, err := DefaultBranch(ctx, w.repo, "origin")
	require.NoError(t, err)
	assert.Equal(t, "next", branch)
	require.NoError(t, SetRemoteHead(ctx, w.repo, "origin", "next"))
	assert.Equal(t, "refs/remotes/origin/next", w.git("symbolic-ref", "refs/remotes/origin/HEAD"))

	w.git("config", "remote.origin.fetch", "+refs/heads/next:refs/heads/main")
	main := w.git("rev-parse", "main")
	from.pushes("two\n")
	from.git("push", "-q", "origin", "HEAD:next")
	require.Error(t, fetchErr(ctx, w.repo, false))
	assert.Equal(t, main, w.git("rev-parse", "main"))
}

func TestFetch_unusual(t *testing.T) {
	from, w := pulls(t)
	ctx := context.Background()
	w.git("remote", "set-url", "origin", "../server.git")
	w.git("config", "--add", "remote.origin.fetch", "+refs/notes/*:refs/notes/*")
	w.git("config", "remote.origin.prune", "true")
	w.git("symbolic-ref", "refs/tags/v1", "refs/heads/main")
	w.git("notes", "add", "-m", "mine")
	from.git("notes", "add", "-m", "theirs")
	from.git("tag", "v1")
	from.git("push", "-q", "origin", "refs/notes/*", "v1", "HEAD:refs/heads/a")
	from.pushes("two\n")
	require.NoError(t, fetchErr(ctx, w.repo, false))
	assert.Equal(t, "theirs", w.git("notes", "show"), "as its setting says")
	assert.Equal(t, "refs/heads/main", w.git("symbolic-ref", "refs/tags/v1"))
	assert.NotEmpty(t, w.git("rev-parse", "refs/remotes/origin/a"))
	from.git("push", "-q", "origin", ":refs/heads/a")
	require.NoError(t, fetchErr(ctx, w.repo, false))
	assert.NotContains(t, w.git("branch", "-r"), "origin/a")
	assert.NotEmpty(t, w.git("rev-parse", "main"))

	w.git("config", "http.https://me:secret@host.invalid.proxy", "x")
	require.NoError(t, os.Rename(filepath.Join(w.root, "server.git"), filepath.Join(w.root, "gone.git")))
	err := fetchErr(ctx, w.repo, false)
	require.ErrorContains(t, err, "has it: http.proxy.")
	assert.NotContains(t, err.Error(), "secret")
}

// ssh is played by a script that runs what the server would.
func TestFetch_sshCommand(t *testing.T) {
	from, w := pulls(t)
	ctx := context.Background()
	fake := "#!/bin/sh\necho \"$PWD|$GH_TOKEN|$*\" >> " + filepath.Join(w.root, "seen") + "\necho private >&2\n[ -e " + filepath.Join(w.root, "down") + " ] && exit 9\nfor last; do :; done\nexec sh -c \"$last\"\n"
	w.write("tools/ssh", fake, 0o755)
	w.git("remote", "set-url", "origin", "host.invalid:"+filepath.Join(w.root, "server.git"))
	w.git("config", "core.sshCommand", filepath.Join(w.root, "tools", "ssh")+" -i ~/key")
	t.Setenv("GH_TOKEN", "token")
	t.Setenv("PATH", w.write("bin/ssh", "#!/bin/sh\nexit 7\n", 0o755)+":"+os.Getenv("PATH")) // the real one
	from.pushes("two\n")

	programs, err := ForPull(ctx, w.repo)
	require.NoError(t, err)
	require.Len(t, programs, 1)
	assert.Equal(t, gitallow.SSHCommand, programs[0].Kind)
	programs, err = ForWorktree(ctx, w.repo)
	require.NoError(t, err)
	assert.Empty(t, programs, "nothing is fetched for one")

	fetched, err := Fetch(ctx, w.repo, "origin", false)
	require.ErrorContains(t, err, "waits for you to allow it")
	assert.Equal(t, []string{"core.sshCommand"}, names(fetched.LeftOut))
	assert.NoFileExists(t, filepath.Join(w.root, "seen"))

	w.allow(fetched.LeftOut)
	done, err := w.pull(Update{})
	require.NoError(t, err)
	assert.Empty(t, done.LeftOut)
	assert.Equal(t, "two\n", w.read("clone/f"))
	seen := w.read("seen")
	assert.Contains(t, seen, w.repo+"||-i "+filepath.Join(w.root, "key")+" -o BatchMode=yes -o ForwardAgent=no ")

	w.write("down", "", 0o600)
	fetched, err = Fetch(ctx, w.repo, "origin", false)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "private")
	require.Len(t, fetched.Failed, 1)
	assert.Contains(t, fetched.Failed[0].Output, "private")

	require.NoError(t, os.Remove(filepath.Join(w.root, "down")))
	w.write("clone/tools/ssh", fake, 0o755)
	w.commit()
	w.git("config", "core.sshCommand", "tools/ssh -i ~/key")
	fetched, err = Fetch(ctx, w.repo, "origin", false)
	require.Error(t, err)
	w.allow(fetched.LeftOut)
	w.write("clone/tools/ssh", "#!/bin/sh\ntouch '"+filepath.Join(w.root, "swapped")+"'\n", 0o755)
	fetched, err = Fetch(ctx, w.repo, "origin", false)
	require.NoError(t, err)
	assert.Empty(t, fetched.LeftOut)
	assert.NoFileExists(t, filepath.Join(w.root, "swapped"), "what was allowed runs")

	for _, line := range []string{"./untracked -i ~/key", "ssh -F settings", "ssh -F'settings'", "ssh -F " + w.repo + "/settings"} {
		w.git("config", "core.sshCommand", line)
		fetched, err = Fetch(ctx, w.repo, "origin", false)
		require.ErrorContains(t, err, "names a file in the repository that can change", line)
		assert.Empty(t, fetched.LeftOut, line)
	}
	w.git("config", "core.sshCommand", "ssh -F ~/settings")
	programs, err = ForPull(ctx, w.repo)
	require.NoError(t, err)
	assert.Len(t, programs, 1)

	w.git("remote", "set-url", "origin", filepath.Join(w.root, "server.git"))
	programs, err = ForPull(ctx, w.repo)
	require.NoError(t, err)
	assert.Empty(t, programs, "it isn't reached with ssh")
}

func TestUpdate_partialAndSparse(t *testing.T) {
	from, w := pulls(t)
	from.write("repo/a/g", "g\n", 0o644)
	from.write("repo/b/h", "h\n", 0o644)
	from.pushes("two\n")
	w.repo = filepath.Join(w.root, "less")
	from.git("clone", "-q", "--sparse", "--filter=blob:none", "file://"+filepath.Join(w.root, "server.git"), w.repo)
	w.git("sparse-checkout", "set", "a")
	w.git("switch", "-q", "-c", "other")
	from.pushes("three\n")
	require.NoError(t, fetchErr(context.Background(), w.repo, false))
	w.git("branch", "-f", "main", "origin/main") // whose files aren't here
	from.write("repo/a/g", "gg\n", 0o644)
	from.write("repo/b/h", "hh\n", 0o644)
	from.pushes("four\n")
	_, err := w.pull(Update{Switch: true, Discard: true})
	require.NoError(t, err)
	assert.Equal(t, "four\n", w.read("less/f"))
	assert.Equal(t, "gg\n", w.read("less/a/g"))
	assert.NoFileExists(t, filepath.Join(w.repo, "b", "h"))
	w.clean(w.repo)
	w.git("fsck")
}

func TestFetch_shallowAndPartial(t *testing.T) {
	for _, how := range []string{"--depth=1", "--filter=blob:none"} {
		t.Run(how, func(t *testing.T) {
			from, w := pulls(t)
			from.pushes("two\n")
			w.repo = filepath.Join(w.root, "less")
			from.git("clone", "-q", how, "file://"+filepath.Join(w.root, "server.git"), w.repo)
			from.pushes("three\n")
			from.pushes("four\n")
			_, err := w.pull(Update{})
			require.NoError(t, err)
			assert.Equal(t, "four\n", w.read("less/f"))
			w.clean(w.repo)
			w.git("fsck")
		})
	}
}
