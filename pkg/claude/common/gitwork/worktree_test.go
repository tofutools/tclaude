package gitwork

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
)

func (w world) read(name string) string {
	w.t.Helper()
	content, err := os.ReadFile(filepath.Join(w.root, name))
	require.NoError(w.t, err)
	return string(content)
}

func (w world) add(branch, base string) Added {
	w.t.Helper()
	added, err := AddWorktree(context.Background(), w.new(branch, base))
	require.NoError(w.t, err)
	assert.Equal(w.t, branch, w.git("-C", added.Path, "symbolic-ref", "--short", "HEAD"))
	left, err := filepath.Glob(filepath.Join(w.root, ".tclaude", "data", "git-own", "*"))
	require.NoError(w.t, err)
	assert.Empty(w.t, left)
	return added
}

func (w world) new(branch, base string) Worktree {
	return Worktree{Root: w.repo, Path: filepath.Join(w.root, branch), Branch: branch, New: true, Base: base}
}

func (w world) clean(path string) {
	w.t.Helper()
	assert.Empty(w.t, w.git("-C", path, "status", "--porcelain"))
}

func (w world) allow(notes []gitallow.Note) {
	w.t.Helper()
	for _, note := range notes {
		id, err := strconv.ParseInt(note.ID, 10, 64)
		require.NoError(w.t, err)
		p, _, err := db.GetGitProgram(id)
		require.NoError(w.t, err)
		_, err = db.AllowGitProgram(id, p.Fingerprint, time.Now())
		require.NoError(w.t, err)
	}
}

func names(notes []gitallow.Note) (out []string) {
	for _, note := range notes {
		out = append(out, note.Name)
	}
	return out
}

func newWorldWithDB(t *testing.T) world {
	w := newWorld(t)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	return w
}

func TestAddWorktree(t *testing.T) {
	w := newWorldWithDB(t)
	added := w.add("first", "")
	w.write("first/f", "one\n", 0o644)
	w.git("-C", added.Path, "add", ".")
	w.git("-C", added.Path, "commit", "-q", "-m", "one")

	w.write("repo/f", "f\n", 0o644)
	w.write("repo/run", "#!/bin/sh\n", 0o755)
	w.write("repo/d/g", "g\n", 0o644)
	w.commit()
	w.git("remote", "add", "origin", "nowhere")
	w.git("update-ref", "refs/remotes/origin/main", "HEAD")
	config := filepath.Join(w.repo, ".git", "config")
	require.NoError(t, os.Chmod(config, 0o600))

	added = w.add("tracks", "origin/main")
	assert.Empty(t, added.LeftOut)
	assert.Empty(t, added.Failed)
	w.clean(added.Path)
	assert.Equal(t, "g\n", w.read("tracks/d/g"))
	info, err := os.Stat(filepath.Join(added.Path, "run"))
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&0o100)
	assert.Equal(t, "origin", w.git("config", "branch.tracks.remote"))
	assert.Equal(t, "refs/heads/main", w.git("config", "branch.tracks.merge"))
	info, err = os.Stat(config)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.Contains(t, w.git("worktree", "list"), added.Path)
	assert.Equal(t, "gitdir: "+filepath.Join(w.repo, ".git", "worktrees", "tracks")+"\n", w.read("tracks/.git"))

	w.add("local", "main")
	assert.NotContains(t, w.git("config", "--list"), "branch.local.")
	request := w.new("untracked", "origin/main")
	request.NoTrack = true
	_, err = AddWorktree(context.Background(), request)
	require.NoError(t, err)
	assert.NotContains(t, w.git("config", "--list"), "branch.untracked.")

	w.git("branch", "there")
	request = w.new("there", "")
	request.New = false
	added, err = AddWorktree(context.Background(), request)
	require.NoError(t, err)
	w.clean(added.Path)

	w.git("update-ref", "refs/remotes/origin/theirs", "HEAD")
	guessed := w.new("theirs", "")
	guessed.New = false
	added, err = AddWorktree(context.Background(), guessed)
	require.NoError(t, err)
	assert.NoError(t, added.NoUpstream)
	w.clean(added.Path)
	assert.Equal(t, "refs/heads/theirs", w.git("config", "branch.theirs.merge"))

	request.Path = filepath.Join(w.root, "again")
	_, err = AddWorktree(context.Background(), request)
	require.Error(t, err, "it's checked out already")
	assert.NoDirExists(t, request.Path)
	request = w.new("onto", "main")
	request.Path = filepath.Join(w.root, "local")
	_, err = AddWorktree(context.Background(), request)
	require.Error(t, err, "something is there")
	assert.Equal(t, "f\n", w.read("local/f"))
	assert.Empty(t, w.git("fsck"))
}

func TestAddWorktree_lockedConfig(t *testing.T) {
	w := newWorldWithDB(t)
	w.commit()
	w.git("remote", "add", "origin", "nowhere")
	w.git("update-ref", "refs/remotes/origin/main", "HEAD")
	w.write("repo/.git/config.lock", "", 0o600)
	request := w.new("new", "origin/main")
	request.NoLockWait = true
	added, err := AddWorktree(context.Background(), request)
	require.NoError(t, err)
	assert.ErrorContains(t, added.NoUpstream, "could not lock config file")
	w.clean(added.Path)
}

func TestAddWorktree_settings(t *testing.T) {
	w := newWorldWithDB(t)
	w.git("config", "--global", "core.autocrlf", "true")
	w.write("repo/f", "f\n", 0o644)
	w.write("repo/d/g", "g\n", 0o644)
	w.commit()
	w.add("global", "main")
	assert.Equal(t, "f\r\n", w.read("global/f"), "the user's own")
	w.git("config", "core.autocrlf", "false")
	w.add("own", "main")
	assert.Equal(t, "f\n", w.read("own/f"), "the repository's goes before it")
	w.write("repo/.git/info/attributes", "f eol=crlf\n", 0o644)
	w.add("attributes", "main")
	assert.Equal(t, "f\r\n", w.read("attributes/f"))

	w.git("sparse-checkout", "set", "--no-cone", "/f")
	added := w.add("sparse", "main")
	assert.NoFileExists(t, filepath.Join(added.Path, "d", "g"))
	w.clean(added.Path)
}

func TestAddWorktree_programs(t *testing.T) {
	w := newWorldWithDB(t)
	seen := filepath.Join(w.root, "seen")
	w.write("repo/.gitattributes", "*.up filter=up\n", 0o644)
	w.write("repo/a.up", "text\n", 0o644)
	w.write("repo/tools/up", "#!/bin/sh\ntr a-z A-Z\n", 0o755)
	w.commit()
	w.git("config", "filter.up.smudge", "tools/up %f")
	w.git("config", "filter.up.clean", "tr A-Z a-z")
	w.git("config", "filter.up.required", "true")
	w.git("config", "core.fsmonitor", "touch '"+seen+"'")
	hook := func(more string) string {
		return fmt.Sprintf("#!/bin/sh\necho \"$@\" \"$(pwd)\" \"$GIT_DIR\" >> '%s'\necho secret\n%s", seen, more)
	}
	w.write("repo/.git/hooks/post-checkout", hook(""), 0o755)
	w.write("repo/.git/hooks/reference-transaction", "#!/bin/sh\ntouch '"+seen+"'\n", 0o755)

	added := w.add("one", "main")
	assert.Equal(t, []string{"post-checkout", "filter.up.smudge"}, names(added.LeftOut))
	assert.NoFileExists(t, seen)
	assert.Equal(t, "text\n", w.read("one/a.up"), "as stored")

	w.allow(added.LeftOut)
	w.write("repo/tools/up", "#!/bin/sh\ntouch '"+seen+"'\n", 0o755) // not what a new worktree has
	added = w.add("two", "main")
	assert.Empty(t, added.LeftOut)
	assert.Empty(t, added.Failed)
	assert.Equal(t, "TEXT\n", w.read("two/a.up"))
	head := w.git("rev-parse", "main")
	assert.Equal(t, strings.Repeat("0", len(head))+" "+head+" 1 "+added.Path+" \n", w.read("seen"))

	require.NoError(t, os.Remove(seen))
	w.write("repo/.git/hooks/post-checkout", hook("exit 3\n"), 0o755)
	added = w.add("three", "main")
	require.Equal(t, []string{"post-checkout"}, names(added.LeftOut), "another content is another program")
	assert.True(t, added.LeftOut[0].Changed)
	assert.NoFileExists(t, seen)
	w.allow(added.LeftOut)
	added = w.add("four", "main")
	require.Len(t, added.Failed, 1)
	assert.Equal(t, 3, added.Failed[0].ExitCode)
	public, err := json.Marshal(added.Failed)
	require.NoError(t, err)
	assert.NotContains(t, string(public), "secret")
	operators, err := json.Marshal(OperatorView(added.Failed))
	require.NoError(t, err)
	assert.JSONEq(t, `[{"kind":"hook","name":"post-checkout","exit_code":3,"output":"secret\n"}]`, string(operators))
}

func TestAddWorktree_stopsAHookThatHangs(t *testing.T) {
	w := newWorldWithDB(t)
	w.commit()
	before := programTime
	programTime = 300 * time.Millisecond
	defer func() { programTime = before }()
	w.write("repo/.git/hooks/post-checkout", "sleep 100 & sleep 100\n", 0o755) // without a #! line
	added := w.add("one", "main")
	w.allow(added.LeftOut)
	added = w.add("two", "main")
	require.Len(t, added.Failed, 1)
	assert.Equal(t, -1, added.Failed[0].ExitCode)
	assert.DirExists(t, added.Path)
}
