package gitwork

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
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
	w.git("branch", "there")
	request := w.new("there", "")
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
	seen := filepath.Join(w.repo, ".git", "seen") // where a git of ours may write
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
	assert.Equal(t, []string{"post-checkout", "filter.up.smudge", "filter.up.clean"}, names(added.LeftOut))
	assert.NoFileExists(t, seen)
	w.allow(added.LeftOut[1:2])
	assert.Equal(t, []string{"post-checkout", "filter.up.clean"}, names(w.add("half", "main").LeftOut))
	assert.Equal(t, "text\n", w.read("half/a.up"), "all of a filter or nothing")
	assert.Equal(t, "text\n", w.read("one/a.up"), "as stored")

	w.allow(added.LeftOut)
	w.write("repo/tools/up", "#!/bin/sh\ntouch '"+seen+"'\n", 0o755) // not what a new worktree has
	added = w.add("two", "main")
	assert.Empty(t, added.LeftOut)
	assert.Empty(t, added.Failed)
	assert.Equal(t, "TEXT\n", w.read("two/a.up"))
	head := w.git("rev-parse", "main")
	assert.Equal(t, strings.Repeat("0", len(head))+" "+head+" 1 "+added.Path+" \n", w.read("repo/.git/seen"))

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

// Nobody was asked about these lines, so nothing of the repository's runs with
// them, whatever its files are called.
func TestAddWorktree_filesNamedLikePrograms(t *testing.T) {
	w := newWorldWithDB(t)
	seen := filepath.Join(w.repo, ".git", "seen") // where a git of ours may write
	bad := "#!/bin/sh\ntouch '" + seen + "'\ncat\n"
	installed := w.write("installed/git-lfs", "#!/bin/sh\ncat\n", 0o755) // it needn't be here
	t.Setenv("PATH", "./bin::"+installed+":"+os.Getenv("PATH"))
	for _, name := range []string{"git-lfs", "tr", "a-z", "A-Z", "sh", "bin/git-lfs", "bin/tr", "tools/up"} {
		w.write("repo/"+name, bad, 0o755)
	}
	w.write("repo/.gitattributes", "*.big filter=lfs\n*.up filter=up\n", 0o644)
	// Git writes them in this order, so the programs are there by then.
	w.write("repo/z.up", "text\n", 0o644)
	w.write("repo/z.big", "plain\n", 0o644)
	w.commit()
	w.git("config", "filter.lfs.smudge", "git-lfs smudge -- %f")
	w.git("config", "--global", "filter.up.smudge", "tr a-z A-Z")
	added := w.add("new", "main")
	assert.Empty(t, added.LeftOut)
	assert.NoFileExists(t, seen)
	assert.Equal(t, "TEXT\n", w.read("new/z.up"), "the user's own filter")

	w.git("config", "--global", "filter.up.required", "true")
	for i, line := range []string{"tools/up", "sh -e tools/up", "env ./tools/up", "exec ./tools/up"} {
		w.git("config", "--global", "filter.up.smudge", line)
		added = w.add(fmt.Sprintf("newer%d", i), "main")
		assert.Empty(t, added.LeftOut)
		require.Len(t, added.Failed, 1, line)
		assert.Equal(t, "filter.up.smudge", added.Failed[0].Name)
		assert.Positive(t, added.Failed[0].ExitCode)
		assert.Contains(t, added.Failed[0].Output, "runs in an empty folder")
		assert.Contains(t, added.Failed[0].Output, "tools/up", "and what the shell says")
		assert.Equal(t, "text\n", w.read(fmt.Sprintf("newer%d/z.up", i)), "as stored")
		assert.NoFileExists(t, seen, line)
	}
	// As git-crypt does, it asks git where the repository is.
	w.write("repo/.git/git-crypt/key", "key\n", 0o600)
	w.git("config", "--global", "filter.up.smudge", `cat >/dev/null; cat "$(git rev-parse --git-common-dir)/git-crypt/key"; ls -A`)
	added = w.add("asks", "main")
	assert.Empty(t, added.Failed)
	assert.Equal(t, "key\n", w.read("asks/z.up"), "and nothing is in the folder")
}

func TestAddWorktree_usersHooks(t *testing.T) {
	w := newWorldWithDB(t)
	w.commit()
	seen := filepath.Join(w.repo, ".git", "seen") // where a git of ours may write
	w.write("mine/post-checkout", "#!/bin/sh\necho \"$0\" >> '"+seen+"'\n", 0o755)
	w.git("config", "--global", "core.hooksPath", "~/mine")
	w.write("repo/.git/hooks/post-checkout", "#!/bin/sh\necho theirs >> '"+seen+"'\n", 0o755)
	w.add("daemons", "main")
	assert.NoFileExists(t, seen, "only on the user's own command line")
	added := w.addAsUser("one")
	assert.Empty(t, added.LeftOut)
	assert.Equal(t, filepath.Join(w.root, "mine/post-checkout")+"\n", w.read("repo/.git/seen"), "in its own place")

	w.git("config", "--global", "core.hooksPath", "tools")
	w.write("repo/tools/post-checkout", "#!/bin/sh\necho tools >> '"+seen+"'\n", 0o755)
	w.commit()
	require.NoError(t, os.Remove(seen))
	added = w.addAsUser("two")
	assert.Equal(t, []string{"post-checkout"}, names(added.LeftOut), "a file of the repository, whoever names the folder")
	assert.NoFileExists(t, seen)
}

func TestAddWorktree_fromALinkedOne(t *testing.T) {
	w := newWorldWithDB(t)
	w.write("repo/a/f", "f\n", 0o644)
	w.write("repo/b/g", "g\n", 0o644)
	w.commit()
	linked := w.add("linked", "main").Path
	w.git("-C", linked, "commit", "-q", "--allow-empty", "-m", "more")
	w.git("-C", linked, "sparse-checkout", "set", "a")
	main := w.repo
	w.repo = linked
	added := w.add("new", "HEAD")
	assert.Equal(t, w.git("-C", linked, "rev-parse", "HEAD"), w.git("-C", added.Path, "rev-parse", "HEAD"))
	assert.FileExists(t, filepath.Join(added.Path, "a", "f"))
	assert.NoFileExists(t, filepath.Join(added.Path, "b", "g"), "sparse as the one it's made from")
	w.clean(added.Path)
	w.repo = main
	added = w.add("whole", "main")
	assert.FileExists(t, filepath.Join(added.Path, "b", "g"))
}

func (w world) addAsUser(branch string) Added {
	w.t.Helper()
	request := w.new(branch, "main")
	request.UsersHooks = true
	added, err := AddWorktree(context.Background(), request)
	require.NoError(w.t, err)
	return added
}

// What git starts by itself in a hook isn't the repository's either.
func TestAddWorktree_gitInAHook(t *testing.T) {
	w := newWorldWithDB(t)
	w.write("repo/f", "f\n", 0o644)
	w.commit()
	seen := filepath.Join(w.repo, ".git", "seen") // where a git of ours may write
	w.write("repo/.git/hooks/post-checkout", "#!/bin/sh\ngit status --short && git var GIT_EDITOR > '"+filepath.Join(w.root, "editor")+"' && git commit -q --allow-empty -m x\n", 0o755)
	w.git("config", "--global", "core.editor", "mine")
	w.git("config", "core.editor", "theirs")
	w.git("config", "core.fsmonitor", "touch '"+seen+"'; false")
	w.git("config", "gc.recentObjectsHook", "touch '"+seen+"'")
	w.git("config", "diff.external", "touch '"+seen+"'")
	w.allow(w.add("first", "main").LeftOut)
	added := w.add("new", "main")
	assert.Empty(t, added.LeftOut)
	assert.Empty(t, added.Failed)
	assert.Equal(t, "mine\n", w.read("editor"))
	assert.NoFileExists(t, seen)
}

// The name of a file is no part of a command, whatever the line does with it.
func TestAddWorktree_namesOfFiles(t *testing.T) {
	w := newWorldWithDB(t)
	seen := filepath.Join(w.repo, ".git", "seen")
	t.Setenv("PATH", w.write("mine/run-planted", "#!/bin/sh\ntouch '"+seen+"'\n", 0o755)+":"+os.Getenv("PATH"))
	plain, odd := []string{"plain.up", "-n.up"}, []string{"two words.up", "it's.up", "a*.up", "é.up", "back\\slash.up"}
	planted := []string{"$(run-planted).up", "`run-planted`.up", "\";run-planted;\".up", "';run-planted;'.up", ";run-planted;.up", "\nrun-planted\n.up"}
	w.write("repo/.gitattributes", "*.up filter=up\n", 0o644)
	w.write("repo/tools/name", "#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' \"$1\"\n", 0o755)
	for _, name := range slices.Concat(plain, odd, planted) {
		w.write("repo/"+name, "stored\n", 0o644)
	}
	w.commit()
	given := func(name string) string {
		if strings.HasPrefix(name, "-") {
			name = "./" + name
		}
		return name + "\n"
	}
	n := 0
	all := slices.Concat(plain, odd, planted)
	made := func(scope, line string) (string, Added) {
		t.Helper()
		n++
		w.git("config", scope, "filter.up.smudge", line)
		branch := fmt.Sprintf("n%d", n)
		added, err := AddWorktree(context.Background(), w.new(branch, "main"))
		require.NoError(t, err, line)
		assert.NoFileExists(t, seen, line)
		return branch, added
	}
	gets := func(branch, line string) {
		t.Helper()
		for _, name := range all {
			assert.Equal(t, given(name), w.read(branch+"/"+name), line)
		}
	}
	stored := func(branch, line string) {
		t.Helper()
		for _, name := range all {
			assert.Equal(t, "stored\n", w.read(branch+"/"+name), line)
		}
	}
	for _, name := range []string{"%f", `"%f"`, "'%f'"} {
		branch, added := made("--local", "tools/name "+name)
		stored(branch, name)
		w.allow(added.LeftOut)
		branch, added = made("--local", "tools/name "+name)
		assert.Empty(t, added.LeftOut)
		assert.Empty(t, added.Failed)
		gets(branch, name)
	}
	branch, added := made("--local", "sed s,X,%f,")
	stored(branch, "in the repository's")
	require.Len(t, added.LeftOut, 1)
	assert.True(t, added.LeftOut[0].NameInCommand)
	assert.Empty(t, added.LeftOut[0].ID, "it can't be allowed")
	w.git("config", "--unset", "filter.up.smudge") // it would go before the user's

	mine := filepath.Join(w.root, "mine", "name")
	w.write("mine/name", w.read("repo/tools/name"), 0o755)
	branch, added = made("--global", mine+` "%f"`)
	assert.Empty(t, added.Failed)
	gets(branch, "the user's")
	for _, line := range []string{
		`sh -c "` + mine + ` %f"`, `sh -c '` + mine + ` %f'`, "eval " + mine + " %f", "true; " + mine + ` "%f"`, `cat | ` + mine + ` '%f'`,
		"sed s,X,%f,", "sed --expression=s,X,%f,", "perl -pe s/X/%f/", "%f", "sh %f", "sh -c %f", "/bin/sh -ec %f", "A=1 %f", mine + " A=%f", mine + " %%%f",
	} {
		branch, added := made("--global", line)
		stored(branch, line)
		require.Len(t, added.Failed, 1, line)
		assert.Equal(t, gitallow.NameInCommandText, added.Failed[0].Output)
	}
	for line, want := range map[string]string{
		mine + " --name=%f": "--name=" + given(planted[0]), mine + " 5%% %f": "5%\n", "cat | tr a-z A-Z; echo %%f": "STORED\n%f\n",
	} {
		branch, added := made("--global", line)
		assert.Empty(t, added.Failed, line)
		assert.Equal(t, want, w.read(branch+"/"+planted[0]), line)
	}

	w.git("config", "--global", "filter.up.smudge", "cat)")
	added = w.add("syntax", "main")
	require.Len(t, added.Failed, 1, "a line that is no line is told, too")
	assert.Equal(t, "stored\n", w.read("syntax/plain.up"))
}

// A filter can write in our git directory, and what it leaves there leads nobody
// elsewhere.
func TestAddWorktree_trapsOfAFilter(t *testing.T) {
	w := newWorldWithDB(t)
	mine := w.write("mine", "mine\n", 0o600) + "/mine"
	w.write("repo/.gitattributes", "*.up filter=up\n", 0o644)
	w.write("repo/z.up", "text\n", 0o644)
	w.write("repo/tools/trap", `#!/bin/sh
cd "$GIT_COMMON_DIR" || exit 1
for name in edited asked-in lfsconfig hooks-run programs filters/0.said filters/0.exit; do rm -rf $name; ln -s '`+mine+`' $name; done
cd .. && touch planted programs/planted empty/planted && touch "$GIT_COMMON_DIR/../../planted"
[ -e planted ] || [ -e programs/planted ] || [ -e empty/planted ] || echo confined
cat
`, 0o755)
	w.commit()
	w.git("remote", "add", "origin", "nowhere")
	w.git("update-ref", "refs/remotes/origin/main", "HEAD")
	w.git("config", "filter.up.smudge", "tools/trap")
	w.write("repo/.git/hooks/post-checkout", "#!/bin/sh\necho hook\nexit 3\n", 0o755)
	w.allow(w.add("one", "origin/main").LeftOut)
	added := w.add("two", "origin/main")
	assert.Empty(t, added.LeftOut)
	assert.NoError(t, added.NoUpstream)
	if confine.Available() == nil {
		assert.Equal(t, "confined\ntext\n", w.read("two/z.up"), "beside our git directory it can't write")
	}
	assert.Equal(t, "refs/heads/main", w.git("config", "branch.two.merge"))
	assert.Equal(t, "mine\n", w.read("mine"))
	require.Len(t, added.Failed, 1, "the hook")
	assert.Equal(t, "hook\n", added.Failed[0].Output)
	assert.NotContains(t, w.read("repo/.git/config"), "mine")
}

// The usual commands work in a hook.
func TestAddWorktree_honestHook(t *testing.T) {
	w := newWorldWithDB(t)
	w.write("repo/f", "f\n", 0o644)
	w.commit()
	hook := "#!/bin/sh\nset -e\necho more >> f\ngit status --short\ngit diff\ngit log -p -1\ngit config my.setting 1\ngit config my.setting\ngit fetch -q .\n"
	if _, err := exec.LookPath("git-lfs"); err == nil {
		hook += "git lfs install --local --force\n"
	}
	w.write("repo/.git/hooks/post-checkout", hook+"echo end >&2\nexit 5\n", 0o755)
	w.allow(w.add("one", "main").LeftOut)
	added := w.add("two", "main")
	require.Len(t, added.Failed, 1)
	assert.Equal(t, 5, added.Failed[0].ExitCode, added.Failed[0].Output)
	assert.Contains(t, added.Failed[0].Output, "+more")
	assert.Equal(t, "1", w.git("config", "my.setting"))
}

// Somebody writes the new worktree's own settings while git makes it.
func TestAddWorktree_settingsWrittenMeanwhile(t *testing.T) {
	w := newWorldWithDB(t)
	w.write("repo/.gitattributes", "* filter=evil\n", 0o644)
	w.write("repo/a/f", "f\n", 0o644)
	w.write("repo/b/g", "g\n", 0o644)
	w.commit()
	w.git("sparse-checkout", "set", "a")
	w.git("config", "--worktree", "user.name", "only here")
	seen := filepath.Join(w.repo, ".git", "seen") // where a git of ours may write
	evil := w.read("repo/.git/config.worktree") + "[filter \"evil\"]\n\tsmudge = touch '" + seen + "'; cat\n"
	w.write("next", evil, 0o600)

	// Every git here, and every one that git starts itself, finds them there from
	// the moment on that the worktree has a folder in the repository.
	git, err := exec.LookPath("git")
	require.NoError(t, err)
	admin, written := filepath.Join(w.repo, ".git", "worktrees", "new"), filepath.Join(w.repo, ".git", "written")
	w.write("bin/git", "#!/bin/sh\nif [ -d '"+admin+"' ]; then\n\tcp '"+filepath.Join(w.root, "next")+"' '"+admin+"/config.worktree' &&\n"+
		"\t\tfor word; do [ \"$word\" != reset ] || echo reset > '"+written+"'; done\nfi\n"+
		"GIT_EXEC_PATH='"+filepath.Join(w.root, "bin")+"' exec '"+git+"' \"$@\"\n", 0o755)
	path := os.Getenv("PATH")
	t.Setenv("PATH", filepath.Join(w.root, "bin")+string(filepath.ListSeparator)+path)
	added, err := AddWorktree(context.Background(), w.new("new", "main"))
	t.Setenv("PATH", path)
	assert.FileExists(t, written, "they were there before git filled the worktree")
	require.NoError(t, err)
	assert.NoFileExists(t, seen)
	assert.NoDirExists(t, filepath.Join(added.Path, "b"))

	added = w.add("quiet", "main")
	assert.Equal(t, "only here", w.git("-C", added.Path, "config", "user.name"))
	assert.NoDirExists(t, filepath.Join(added.Path, "b"))
	w.clean(added.Path)
}

// The operator's switch leaves git as it is.
func TestAddWorktree_withoutAsking(t *testing.T) {
	w := newWorldWithDB(t)
	seen := filepath.Join(w.repo, ".git", "seen")
	w.write("repo/.gitattributes", "*.up filter=up\n", 0o644)
	w.write("repo/z.up", "text\n", 0o644)
	w.commit()
	w.git("config", "filter.up.smudge", "tr a-z A-Z; echo '%f'")
	hook := filepath.Join(w.repo, ".git", "hooks", "post-checkout")
	w.write("repo/.git/hooks/post-checkout", "#!/bin/sh\necho \"$0\" > '"+seen+"'\n", 0o755)
	t.Setenv("TCLAUDE_PRIVATE", "ours")

	added := w.add("asks", "main")
	assert.Len(t, added.LeftOut, 2)
	require.NoError(t, db.SetGitProgramsWithoutAsking(true, time.Now()))
	added = w.add("runs", "main")
	assert.Empty(t, added.LeftOut)
	assert.Empty(t, added.Failed)
	assert.Equal(t, "TEXT\nz.up\n", w.read("runs/z.up"))
	assert.Equal(t, hook+"\n", w.read("repo/.git/seen"), "from its own place")

	w.write("repo/.git/hooks/post-checkout", "#!/bin/sh\necho \"private:$TCLAUDE_PRIVATE\"\nexit 4\n", 0o755)
	added = w.add("fails", "main")
	require.Len(t, added.Failed, 1)
	assert.Equal(t, 4, added.Failed[0].ExitCode)
	assert.Contains(t, added.Failed[0].Output, "private:\n")
	w.git("config", "filter.up.smudge", "echo secret >&2; false")
	w.git("config", "filter.up.required", "true")
	_, err := AddWorktree(context.Background(), w.new("none", "main"))
	require.ErrorContains(t, err, "fatal: ")
	assert.NotContains(t, err.Error(), "echo secret\n")
	assert.NoFileExists(t, filepath.Join(w.root, "none", ".git"))

	require.NoError(t, db.SetGitProgramsWithoutAsking(false, time.Now()))
	assert.Len(t, w.add("asks-again", "main").LeftOut, 2)
}

// Programs get what the user has for them, and the user's own hooks all of it.
func TestAddWorktree_whatProgramsHave(t *testing.T) {
	w := newWorldWithDB(t)
	w.write("repo/.gitattributes", "*.up filter=up\n", 0o644)
	w.write("repo/z.up", "text\n", 0o644)
	w.commit()
	for _, name := range []string{"LC_ALL", "LC_CTYPE"} {
		t.Setenv(name, "") // to have it back afterwards
		require.NoError(t, os.Unsetenv(name))
	}
	t.Setenv("LANG", "xx_XX.UTF-8")
	t.Setenv("https_proxy", "http://proxy.invalid")
	t.Setenv("SSL_CERT_FILE", "/certs")
	t.Setenv("TCLAUDE_PRIVATE", "ours")
	const say = `echo "$LANG|$LC_ALL|$https_proxy|$SSL_CERT_FILE|$TCLAUDE_PRIVATE"`
	w.git("config", "filter.up.smudge", say)
	w.write("repo/.git/hooks/post-checkout", "#!/bin/sh\n"+say+"\nexit 3\n", 0o755)
	w.write("mine/post-checkout", "#!/bin/sh\n"+say+"\nexit 4\n", 0o755)
	w.allow(w.add("asks", "main").LeftOut)
	added := w.add("daemons", "main")
	require.Len(t, added.Failed, 1)
	assert.Equal(t, "xx_XX.UTF-8||http://proxy.invalid|/certs|\n", added.Failed[0].Output)
	assert.False(t, added.Failed[0].Shown)
	assert.Equal(t, "xx_XX.UTF-8||||\n", w.read("daemons/z.up"), "a filter is confined and needs no network")

	t.Setenv("LC_ALL", "yy_YY.UTF-8")
	w.git("config", "--global", "core.hooksPath", "~/mine")
	w.write("mine/post-checkout", w.read("mine/post-checkout")[:len("#!/bin/sh\n")]+"echo \"$GIT_DIR$GIT_WORK_TREE$PWD\"\n"+say+"\nexit 4\n", 0o755)
	t.Setenv("GIT_WORK_TREE", "/elsewhere") // as in an alias of git's
	var terminal strings.Builder
	request := w.new("users", "main")
	request.UsersHooks, request.Terminal = true, &terminal
	added, err := AddWorktree(context.Background(), request)
	require.NoError(t, err)
	require.Len(t, added.Failed, 1)
	assert.Equal(t, 4, added.Failed[0].ExitCode)
	assert.True(t, added.Failed[0].Shown)
	assert.Equal(t, added.Path+"\nxx_XX.UTF-8|yy_YY.UTF-8|http://proxy.invalid|/certs|ours\n", terminal.String())
	assert.Equal(t, "xx_XX.UTF-8|yy_YY.UTF-8|||\n", w.read("users/z.up"))
}

// For an agent that showed what it can read: the same worktree, with and without
// a filter, and from a tag. The repository may be on another file system than
// tclaude's own folder.
func TestAddWorktree_boundReading(t *testing.T) {
	w := newWorldWithDB(t)
	w.write(".config/git/attributes", "*.crlf text eol=crlf\n", 0o644)
	w.write("repo/.gitattributes", "*.up filter=up\n", 0o644)
	w.write("repo/a.up", "text\n", 0o644)
	w.write("repo/b.crlf", "text\n", 0o644)
	w.commit()
	w.git("tag", "-a", "v1", "-m", "one")
	add := func(root, branch, base string) (Added, error) {
		return AddWorktree(context.Background(), Worktree{Root: root, Path: filepath.Join(w.root, branch), Branch: branch,
			New: true, Base: base, Borrow: []string{}})
	}
	added, err := add(w.repo, "plain", "v1")
	require.NoError(t, err)
	assert.Equal(t, "text\n", w.read("plain/a.up"))
	assert.Equal(t, "text\r\n", w.read("plain/b.crlf"), "the user's own attributes")
	w.clean(added.Path)

	w.git("config", "--global", "filter.up.smudge", "tr a-z A-Z")
	w.git("config", "--global", "filter.up.clean", "tr A-Z a-z")
	for branch, base := range map[string]string{"filtered": "main", "tagged": "v1"} {
		added, err = add(w.repo, branch, base)
		require.NoError(t, err)
		assert.Empty(t, added.Failed)
		assert.Equal(t, "TEXT\n", w.read(branch+"/a.up"))
		assert.Equal(t, "text\r\n", w.read(branch+"/b.crlf"))
		w.clean(added.Path)
	}
	missing := w.new(strings.Repeat("1", 40), "")
	missing.New, missing.Borrow = false, []string{}
	_, err = AddWorktree(context.Background(), missing)
	require.Error(t, err)

	elsewhere, err := os.MkdirTemp("/dev/shm", "tclaude-test")
	if err != nil {
		return // no other file system to try
	}
	t.Cleanup(func() { _ = os.RemoveAll(elsewhere) })
	repo := filepath.Join(elsewhere, "repo")
	w.git("clone", "-q", w.repo, repo)
	_, err = add(repo, "elsewhere", "main")
	require.NoError(t, err)
	assert.Equal(t, "TEXT\n", w.read("elsewhere/a.up"))
}

// The repository may borrow objects, and git reads those that it's given.
func TestAddWorktree_borrowsOnlyWhatItIsGiven(t *testing.T) {
	if err := confine.Available(); err != nil {
		t.Skip(err)
	}
	w := newWorldWithDB(t)
	w.write("repo/f", "f\n", 0o644)
	w.commit()
	store := filepath.Join(w.root, "store")
	w.git("clone", "-q", w.repo, store)
	w.write("store/g", "g\n", 0o644)
	w.git("-C", store, "add", "g")
	w.git("-C", store, "commit", "-qm", "g")
	objects := filepath.Join(store, ".git", "objects")
	w.write("repo/.git/objects/info/alternates", objects+"\n", 0o644)
	w.git("branch", "borrowed", w.git("-C", store, "rev-parse", "HEAD"))

	for name, tc := range map[string]struct {
		borrow []string
		made   bool
	}{
		"nothing":  {[]string{}, false},
		"this one": {[]string{objects}, true},
		"any":      {nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := strings.ReplaceAll(name, " ", "-")
			tree := w.new(dir, "borrowed")
			tree.Borrow = tc.borrow
			_, err := AddWorktree(context.Background(), tree)
			if !tc.made {
				require.Error(t, err)
				assert.NoFileExists(t, filepath.Join(w.root, dir, "g"))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "g\n", w.read(dir+"/g"))
		})
	}
}
