package repogit

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/testutil"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	// Without the first two, a commit can leave a git behind that tidies up in
	// .git while the test's folder is being removed.
	cmd := exec.Command("git", append([]string{"-c", "maintenance.auto=false", "-c", "gc.auto=0", "-c", "protocol.file.allow=always", "-c", "user.name=a", "-c", "user.email=a@b"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(Env(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
}

// repo has a file, a script, a link and a submodule, all committed.
func repo(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	base := testutil.CanonicalTempDir(t)
	part, dir := filepath.Join(base, "part"), filepath.Join(base, "repo")
	for _, d := range []string{part, dir} {
		require.NoError(t, os.Mkdir(d, 0o755))
		git(t, d, "init", "-q")
	}
	write(t, filepath.Join(part, "p"), "p1\n")
	git(t, part, "add", ".")
	git(t, part, "commit", "-qm", "part")
	write(t, filepath.Join(dir, "in", "f ü"), "f1\n")
	write(t, filepath.Join(dir, "run"), "r1\n")
	write(t, filepath.Join(dir, ".gitignore"), "*.log\n")
	require.NoError(t, os.Chmod(filepath.Join(dir, "run"), 0o755))
	require.NoError(t, os.Symlink("run", filepath.Join(dir, "link")))
	git(t, dir, "add", ".")
	git(t, dir, "submodule", "--quiet", "add", part, "sub")
	git(t, dir, "commit", "-qm", "all")
	return dir
}

func changes(t *testing.T, dir string) bool {
	t.Helper()
	changed, err := HasChanges(context.Background(), dir)
	require.NoError(t, err)
	return changed
}

func TestHasChanges(t *testing.T) {
	for name, tc := range map[string]struct {
		do   func(t *testing.T, dir string)
		want bool
	}{
		"nothing": {func(*testing.T, string) {}, false},
		"ignored": {func(t *testing.T, d string) { write(t, filepath.Join(d, "a.log"), "x") }, false},
		"touched": {func(t *testing.T, d string) {
			require.NoError(t, os.Chtimes(filepath.Join(d, "run"), time.Now(), time.Now().Add(time.Hour)))
		}, false},
		"changed":           {func(t *testing.T, d string) { write(t, filepath.Join(d, "in", "f ü"), "f1\nmore") }, true},
		"same size":         {func(t *testing.T, d string) { write(t, filepath.Join(d, "in", "f ü"), "f2\n") }, true},
		"untracked":         {func(t *testing.T, d string) { write(t, filepath.Join(d, "new", "x"), "x") }, true},
		"gone":              {func(t *testing.T, d string) { require.NoError(t, os.Remove(filepath.Join(d, "run"))) }, true},
		"not runnable":      {func(t *testing.T, d string) { require.NoError(t, os.Chmod(filepath.Join(d, "run"), 0o644)) }, true},
		"added with -N":     {func(t *testing.T, d string) { write(t, filepath.Join(d, "n"), ""); git(t, d, "add", "-N", "n") }, true},
		"staged":            {func(t *testing.T, d string) { write(t, filepath.Join(d, "run"), "r2\n"); git(t, d, "add", "run") }, true},
		"no longer tracked": {func(t *testing.T, d string) { git(t, d, "rm", "-q", "--cached", "run") }, true},
		"staged, then back": {func(t *testing.T, d string) {
			write(t, filepath.Join(d, "run"), "r2\n")
			git(t, d, "add", "run")
			write(t, filepath.Join(d, "run"), "r1\n")
		}, true},
		"another link": {func(t *testing.T, d string) {
			require.NoError(t, os.Remove(filepath.Join(d, "link")))
			require.NoError(t, os.Symlink("ruN", filepath.Join(d, "link")))
		}, true},
		"in the submodule":     {func(t *testing.T, d string) { write(t, filepath.Join(d, "sub", "p"), "p2\n") }, true},
		"new in the submodule": {func(t *testing.T, d string) { write(t, filepath.Join(d, "sub", "q"), "q") }, true},
		"a commit in the submodule": {func(t *testing.T, d string) {
			git(t, filepath.Join(d, "sub"), "commit", "-q", "--allow-empty", "-m", "x")
		}, true},
		"a submodule staged": {func(t *testing.T, d string) {
			git(t, filepath.Join(d, "sub"), "commit", "-q", "--allow-empty", "-m", "x")
			git(t, d, "add", "sub")
		}, true},
		"a submodule not checked out": {func(t *testing.T, d string) { git(t, d, "submodule", "--quiet", "deinit", "-f", "sub") }, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repo(t)
			tc.do(t, dir)
			assert.Equal(t, tc.want, changes(t, dir))
			assert.Equal(t, tc.want, changes(t, filepath.Join(dir, "in")), "asked from a folder in it")
		})
	}
}

func TestChanges(t *testing.T) {
	dir := repo(t)
	files, err := Changes(context.Background(), dir)
	require.NoError(t, err)
	assert.Empty(t, files)

	write(t, filepath.Join(dir, "a.log"), "ignored")
	write(t, filepath.Join(dir, "new", "x"), "x")
	write(t, filepath.Join(dir, "new", "y"), "y")
	write(t, filepath.Join(dir, "in", "f ü"), "f2\n")
	write(t, filepath.Join(dir, "sub", "p"), "p2\n")
	write(t, filepath.Join(dir, "sub", "q"), "q")
	write(t, filepath.Join(dir, "run"), "r2\n")
	git(t, dir, "add", "run")
	files, err = Changes(context.Background(), dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"in/f ü", "new/x", "new/y", "run", "sub/p", "sub/q"}, files)

	// Also what is in a submodule at another commit, and in a repository that
	// git only names.
	git(t, filepath.Join(dir, "sub"), "commit", "-q", "--allow-empty", "-m", "x")
	git(t, dir, "init", "-q", "nest")
	write(t, filepath.Join(dir, "nest", "n"), "n")
	files, err = Changes(context.Background(), dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"in/f ü", "nest/", "nest/n", "new/x", "new/y", "run", "sub", "sub/p", "sub/q"}, files)
}

// Of files that Git LFS keeps too, also beside one that was stored whole.
func TestChanges_ofFilesInLFS(t *testing.T) {
	dir := repo(t)
	content := func(name string) string { return "content of " + name + "\n" }
	for _, name := range []string{"a.x", "c.x", "d.x"} {
		write(t, filepath.Join(dir, name), fmt.Sprintf("version https://git-lfs.github.com/spec/v1\noid sha256:%x\nsize %d\n",
			sha256.Sum256([]byte(content(name))), len(content(name))))
	}
	write(t, filepath.Join(dir, "b.x"), strings.Repeat("whole\n", maxNote))
	git(t, dir, "add", ".")
	write(t, filepath.Join(dir, ".gitattributes"), "*.x filter=lfs -text\n")
	git(t, dir, "add", ".gitattributes")
	git(t, dir, "commit", "-qm", "x")
	write(t, filepath.Join(dir, "a.x"), content("a.x"))
	write(t, filepath.Join(dir, "b.x"), "other\n")
	write(t, filepath.Join(dir, "c.x"), "other\n")
	write(t, filepath.Join(dir, "d.x"), content("d.x"))
	files, err := Changes(context.Background(), dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"b.x", "c.x"}, files)
}

// Of files that git converts, only those that changed.
func TestChanges_ofConvertedFiles(t *testing.T) {
	dir := repo(t)
	write(t, filepath.Join(dir, ".gitattributes"), "*.txt text eol=crlf\n")
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		write(t, filepath.Join(dir, name), "one\r\ntwo\r\n")
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "converted")
	write(t, filepath.Join(dir, "b.txt"), "other\r\n")
	files, err := Changes(context.Background(), dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"b.txt"}, files)
}

func TestHasChanges_ofAFreshAndACopiedWorktree(t *testing.T) {
	dir := repo(t)
	fresh := filepath.Join(filepath.Dir(dir), "fresh")
	git(t, dir, "worktree", "add", "-q", fresh)
	assert.False(t, changes(t, fresh))
	copied := filepath.Join(filepath.Dir(dir), "copied")
	require.NoError(t, exec.Command("cp", "-R", fresh, copied).Run())
	assert.False(t, changes(t, copied))
}

func TestHasChanges_beforeTheFirstCommit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := testutil.CanonicalTempDir(t)
	git(t, dir, "init", "-q")
	assert.False(t, changes(t, dir))
	write(t, filepath.Join(dir, "a"), "a")
	git(t, dir, "add", "a")
	assert.True(t, changes(t, dir))
}

func TestHasChanges_saysWhenItCannotTell(t *testing.T) {
	dir := repo(t)
	_, err := HasChanges(context.Background(), t.TempDir())
	assert.Error(t, err, "no repository")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = HasChanges(ctx, dir)
	assert.ErrorIs(t, err, context.Canceled)
	write(t, filepath.Join(dir, ".git", "index"), "broken")
	_, err = HasChanges(context.Background(), dir)
	assert.Error(t, err, "a broken index")
}

// Whatever the repository names as a program leaves a file behind if it runs.
func TestHasChanges_startsNoProgram(t *testing.T) {
	for _, where := range []string{".", "sub"} {
		for name, set := range map[string]func(program string) [][]string{
			"fsmonitor": func(p string) [][]string { return [][]string{{"core.fsmonitor", p}} },
			"clean":     func(p string) [][]string { return [][]string{{"filter.x.clean", p}} },
			"process": func(p string) [][]string {
				return [][]string{{"filter.x.process", p}, {"filter.x.required", "true"}}
			},
			"others": func(p string) [][]string {
				return [][]string{{"diff.external", p}, {"diff.x.textconv", p}, {"diff.x.command", p}, {"core.pager", p},
					{"pager.ls-files", p}, {"pager.diff-index", p}, {"core.sshCommand", p}, {"core.alternateRefsCommand", p}}
			},
		} {
			t.Run(where+" "+name, func(t *testing.T) {
				dir := repo(t)
				at := filepath.Join(dir, where)
				ran := filepath.Join(filepath.Dir(dir), "ran")
				program := filepath.Join(filepath.Dir(dir), "program")
				require.NoError(t, os.WriteFile(program, fmt.Appendf(nil, "#!/bin/sh\necho ran >> '%s'\nexit 0\n", ran), 0o755))
				attributes := filepath.Join(dir, ".git", "info", "attributes")
				if where == "sub" {
					attributes = filepath.Join(dir, ".git", "modules", "sub", "info", "attributes")
				}
				write(t, attributes, "* filter=x diff=x\n")
				for _, pair := range set(program) {
					git(t, at, "config", pair[0], pair[1])
				}
				// As young as the index, so that times alone don't settle it.
				for _, file := range []string{"run", "p"} {
					if _, err := os.Stat(filepath.Join(at, file)); err == nil {
						require.NoError(t, os.Chtimes(filepath.Join(at, file), time.Now(), time.Now()))
					}
				}
				assert.False(t, changes(t, dir))
				assert.NoFileExists(t, ran)
				trap := []string{"status"} // it works
				if name == "others" {
					trap = []string{"diff"}
					write(t, filepath.Join(at, map[string]string{".": "run", "sub": "p"}[where]), "changed\n")
				}
				cmd := exec.Command("git", trap...)
				cmd.Dir, cmd.Env = at, Env()
				_ = cmd.Run()
				assert.FileExists(t, ran)
			})
		}
	}
}

const known = "100644 78981922613b2afb6025042ff6bd878ac1994e85 0\ta b\x00" +
	"  ctime: 17:20\n  mtime: 18:30\n  dev: 1\tino: 2\n  uid: 3\tgid: 4\n  size: 5\tflags: 20004000\n"

func TestParseIndex(t *testing.T) {
	files, err := parseIndex(known + known)
	require.NoError(t, err)
	require.Len(t, files, 2)
	assert.Equal(t, indexFile{mode: "100644", id: "78981922613b2afb6025042ff6bd878ac1994e85", path: "a b",
		touched: time.Unix(17, 20), modified: time.Unix(18, 30), size: 5, flags: 0x20004000}, files[1])
}

func TestParseIndex_refusesAnotherForm(t *testing.T) {
	for _, change := range [][2]string{
		{"  ctime: 17:20\n", ""}, {"  uid: 3\tgid: 4\n", ""}, {"  size: 5\tflags: 20004000\n", ""},
		{"\tflags: 20004000", ""}, {"mtime: 18:30", "mtime: 18"}, {"mtime:", "modified:"}, {"size: 5", "size: big"},
		{"ctime: 17:20\n", "ctime: 17:20\n  btime: 1:2\n"}, {" 0\ta b", "\ta b"}, {"\x00", "\n"}, {"flags: 2", "flags: x"},
	} {
		text := strings.Replace(known, change[0], change[1], 1)
		require.NotEqual(t, known, text)
		_, err := parseIndex(text)
		assert.Error(t, err, "%q for %q", change[1], change[0])
		if change[0] == "\x00" {
			continue // with one more, a name that has all the lines in it: no such file
		}
		_, err = parseIndex(text + known)
		assert.Error(t, err, "%q for %q, and one more", change[1], change[0])
	}
}

// Only the content tells: size and times are those that the index has.
func TestHasChanges_ofAFileAsNewAsTheIndex(t *testing.T) {
	dir := repo(t)
	index := filepath.Join(dir, ".git", "index")
	same := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(filepath.Join(dir, "run"), same, same))
	git(t, dir, "update-index", "--refresh")
	write(t, filepath.Join(dir, "run"), "r2\n")
	require.NoError(t, os.Chtimes(filepath.Join(dir, "run"), same, same))
	require.NoError(t, os.Chtimes(index, same, same))
	assert.True(t, changes(t, dir))
}

func TestHasChanges_readsOnlyTheFileItLookedAt(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "r")
	write(t, outside, "r1\n")
	for name, put := range map[string]func(path string) error{
		"a pipe":           func(p string) error { return syscall.Mkfifo(p, 0o755) },
		"a link out of it": func(p string) error { return os.Symlink(outside, p) },
		"a link to another one": func(p string) error {
			return errors.Join(os.WriteFile(p+".log", []byte("r1\n"), 0o755), os.Symlink("run.log", p))
		},
		"another file": func(p string) error { return os.WriteFile(p, []byte("r1\n"), 0o755) },
	} {
		swap := func(t *testing.T, dir string) {
			path := filepath.Join(dir, "run")
			require.NoError(t, os.Rename(path, filepath.Join(dir, "copy.log")))
			require.NoError(t, put(path))
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		t.Cleanup(cancel)
		t.Run(name+" put there meanwhile", func(t *testing.T) {
			dir := repo(t)
			require.NoError(t, os.Chtimes(filepath.Join(dir, "run"), time.Now(), time.Now().Add(time.Hour)))
			beforeOpen = func(path string) {
				if path == "run" {
					swap(t, dir)
				}
			}
			defer func() { beforeOpen = nil }()
			_, err := HasChanges(ctx, dir)
			assert.Error(t, err)
			assert.NoError(t, ctx.Err(), "it didn't wait")
		})
		t.Run(name+" there before", func(t *testing.T) {
			dir := repo(t)
			swap(t, dir)
			changed, err := HasChanges(ctx, dir)
			require.NoError(t, err)
			assert.Equal(t, name != "another file", changed)
		})
	}
	t.Run("a folder that became a link", func(t *testing.T) {
		dir := repo(t)
		require.NoError(t, os.Rename(filepath.Join(dir, "in"), filepath.Join(dir, "in.log")))
		require.NoError(t, os.Symlink("in.log", filepath.Join(dir, "in")))
		write(t, filepath.Join(dir, ".git", "info", "exclude"), "in\n")
		assert.True(t, changes(t, dir))
	})
}

func TestHasChanges_comparesOnlySoMuch(t *testing.T) {
	dir := repo(t)
	require.NoError(t, os.Chtimes(filepath.Join(dir, "run"), time.Now(), time.Now().Add(time.Hour)))
	left := int64(2)
	_, err := hasChanges(context.Background(), dir, 0, &left)
	assert.Error(t, err)
}

func TestHasChanges_ofAWorkingTreeElsewhere(t *testing.T) {
	dir := repo(t)
	above, beside := filepath.Dir(dir), testutil.CanonicalTempDir(t)
	for _, other := range []string{above, beside} { // clean ones, both
		git(t, other, "init", "-q")
		write(t, filepath.Join(other, ".git", "info", "exclude"), "*\n")
		git(t, dir, "config", "core.worktree", other)
		_, err := HasChanges(context.Background(), dir)
		assert.Error(t, err)
	}
}

func TestHasChanges_ofAFolderThatCannotBeRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads all")
	}
	dir := repo(t)
	closed := filepath.Join(dir, "closed")
	write(t, filepath.Join(closed, "x"), "x")
	require.NoError(t, os.Chmod(closed, 0))
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	_, err := HasChanges(context.Background(), dir)
	assert.Error(t, err)
}

// asNewAsTheIndex is what a small checkout is like: written in one tick.
func asNewAsTheIndex(t *testing.T, dir, file string) {
	t.Helper()
	info, err := os.Lstat(filepath.Join(dir, file))
	require.NoError(t, err)
	require.NoError(t, os.Chtimes(filepath.Join(dir, ".git", "index"), info.ModTime(), info.ModTime()))
}

func TestHasChanges_ofConvertedFiles(t *testing.T) {
	const content = "one\r\ntwo\r\n"
	note := fmt.Sprintf("version https://git-lfs.github.com/spec/v1\noid sha256:%x\nsize %d\n", sha256.Sum256([]byte(content)), len(content))
	for name, tc := range map[string]struct {
		attributes, stored string
		config             [2]string
		changed            string
	}{
		"line ends by attribute": {"*.x text eol=crlf\n", "one\ntwo\n", [2]string{"a.b", "c"}, "one\r\ntwO\r\n"},
		"line ends by setting":   {"*.x text\n", "one\ntwo\n", [2]string{"core.autocrlf", "true"}, "one\r\ntwo\r\n\r\n"},
		"Git LFS":                {"*.x filter=lfs -text\n", note, [2]string{"a.b", "c"}, "one\r\ntwO\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repo(t)
			file := filepath.Join(dir, "a.x")
			// Stored as it would be, and then as it stands there.
			write(t, file, tc.stored)
			git(t, dir, "add", "a.x")
			write(t, filepath.Join(dir, ".gitattributes"), tc.attributes)
			git(t, dir, "add", ".gitattributes")
			git(t, dir, "commit", "-qm", "x")
			git(t, dir, "config", tc.config[0], tc.config[1])
			write(t, file, content)
			asNewAsTheIndex(t, dir, "a.x")
			assert.False(t, changes(t, dir))
			write(t, file, tc.changed)
			assert.True(t, changes(t, dir))
		})
	}
	t.Run("line ends that nobody converts", func(t *testing.T) {
		dir := repo(t)
		write(t, filepath.Join(dir, "run"), "r1\r\n")
		assert.True(t, changes(t, dir))
	})
	for name, tc := range map[string][3]string{ // attributes, stored, there
		"binary":                     {"", "a\x00b\n", "a\x00b\r\n"},
		"the older name for -text":   {"*.x -crlf\n", "a\n", "a\r\n"},
		"a return that ends no line": {"*.x text=auto\n", "a\rb\n", "a\rb\r\n"},
	} {
		t.Run("left alone by git: "+name, func(t *testing.T) {
			dir := repo(t)
			write(t, filepath.Join(dir, "a.x"), tc[1])
			write(t, filepath.Join(dir, ".gitattributes"), tc[0])
			git(t, dir, "add", ".")
			git(t, dir, "commit", "-qm", "x")
			git(t, dir, "config", "core.autocrlf", "true")
			write(t, filepath.Join(dir, "a.x"), tc[2])
			assert.True(t, changes(t, dir))
		})
	}
	t.Run("attributes without an end", func(t *testing.T) {
		for _, set := range []func(t *testing.T, dir string){
			func(t *testing.T, dir string) { git(t, dir, "config", "core.attributesFile", "/dev/zero") },
			func(t *testing.T, dir string) {
				path := filepath.Join(dir, ".git", "info", "attributes")
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.Symlink("/dev/zero", path))
			},
		} {
			dir := repo(t)
			set(t, dir)
			write(t, filepath.Join(dir, "run"), "r2\n")
			_, err := HasChanges(context.Background(), dir)
			assert.Error(t, err)
		}
	})
	t.Run("another filter", func(t *testing.T) {
		dir := repo(t)
		write(t, filepath.Join(dir, ".git", "info", "attributes"), "run filter=x eol=crlf\n")
		write(t, filepath.Join(dir, "run"), "r1\r\n")
		assert.True(t, changes(t, dir))
	})
}

func TestHasChanges_goesOnlySoDeep(t *testing.T) {
	dir := repo(t)
	sub := filepath.Join(dir, "sub")
	require.NoError(t, os.RemoveAll(sub))
	require.NoError(t, os.Symlink(".", sub))
	assert.True(t, changes(t, dir), "a link is no submodule")
	left := int64(maxCompared)
	_, err := hasChanges(context.Background(), dir, maxSubmoduleDepth+1, &left)
	assert.Error(t, err)
}

// git marks with size 0 an entry whose times it doesn't trust.
func TestFileChanged_doesNotTrustSizeZero(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	write(t, path, "")
	info, err := os.Lstat(path)
	require.NoError(t, err)
	touched, _ := statusTime(info)
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { _ = root.Close() }()
	left := int64(maxCompared)
	_, other, err := fileChanged(context.Background(), root, indexFile{mode: "100644", id: "78981922613b2afb6025042ff6bd878ac1994e85",
		path: "f", modified: info.ModTime(), touched: touched}, info.ModTime().Add(time.Hour), true, &left)
	require.NoError(t, err)
	assert.True(t, other)
}

// A partial clone gets what it lacks from its remote; not for this question,
// also when git is too old to be told so outright.
func TestHasChanges_fetchesNothing(t *testing.T) {
	for _, address := range []string{"ext::%s", "none::x", "_::x"} {
		for _, newer := range []string{"GIT_NO_LAZY_FETCH=1", "GIT_NO_LAZY_FETCH=0"} {
			name, _, _ := strings.Cut(address, ":") // git reads a "%" in the folder's name
			t.Run(name+" "+newer, func(t *testing.T) { fetchesNothing(t, address, newer) })
		}
	}
}

func fetchesNothing(t *testing.T, address, newer string) {
	before := newerNoFetch
	newerNoFetch = newer
	defer func() { newerNoFetch = before }()
	dir := repo(t)
	ran := filepath.Join(filepath.Dir(dir), "ran")
	program := filepath.Join(filepath.Dir(dir), "program")
	require.NoError(t, os.WriteFile(program, fmt.Appendf(nil, "#!/bin/sh\necho ran >> '%s'\nexit 1\n", ran), 0o755))
	for _, pair := range [][2]string{
		{"core.repositoryformatversion", "1"}, {"extensions.partialClone", "origin"}, {"remote.origin.promisor", "true"},
		{"remote.origin.url", strings.Replace(address, "%s", program, 1)}, {"alias.remote-none", "!" + program}, {"protocol.ext.allow", "always"}, {"protocol.allow", "always"},
	} {
		git(t, dir, "config", pair[0], pair[1])
	}
	tree, err := local(context.Background(), dir, "rev-parse", "HEAD^{tree}")
	require.NoError(t, err)
	tree = strings.TrimSpace(tree)
	require.NoError(t, os.Remove(filepath.Join(dir, ".git", "objects", tree[:2], tree[2:])))
	_, err = HasChanges(context.Background(), dir)
	assert.Error(t, err)
	assert.NoFileExists(t, ran)
	if address != "_::x" { // the trap itself works
		cmd := exec.Command("git", "ls-tree", "HEAD")
		cmd.Dir, cmd.Env = dir, Env()
		_ = cmd.Run()
		assert.FileExists(t, ran)
	}
}

func TestAtMost(t *testing.T) {
	out := atMost{left: 3}
	_, err := io.Copy(&out, strings.NewReader("abcd"))
	require.NoError(t, err)
	assert.Equal(t, "abc", out.text.String())
	assert.True(t, out.more)
}
