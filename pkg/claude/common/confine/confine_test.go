package confine

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestMain(m *testing.M) {
	Main(os.Args)
	os.Exit(m.Run())
}

func folder(t *testing.T, path string) *Folder {
	t.Helper()
	f, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func shell(t *testing.T, script string, folders ...*Folder) (string, error) {
	t.Helper()
	if err := Available(); err != nil {
		t.Skip(err)
	}
	cmd := exec.Command("/bin/sh", "-c", script)
	require.NoError(t, Command(cmd, folders...))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestCommand_writesOnlyInTheFolders(t *testing.T) {
	t.Run("this kernel", writesOnlyInTheFolders)
	t.Run("without the right to empty files", func(t *testing.T) {
		t.Setenv("TCLAUDE_TEST_LANDLOCK", "2")
		writesOnlyInTheFolders(t)
	})
}

func writesOnlyInTheFolders(t *testing.T) {
	base := testutil.CanonicalTempDir(t)
	in, out := filepath.Join(base, "in"), filepath.Join(base, "out")
	for _, dir := range []string{in, filepath.Join(in, "sub"), out} {
		require.NoError(t, os.Mkdir(dir, 0o755))
	}
	kept := filepath.Join(out, "kept")
	require.NoError(t, os.WriteFile(kept, []byte("theirs"), 0o644))
	require.NoError(t, os.Symlink(out, filepath.Join(in, "away")))
	require.NoError(t, os.Symlink(kept, filepath.Join(in, "file")))
	open := folder(t, in)

	said, err := shell(t, `set -e; cd "$PWD"; cat '`+kept+`'; echo x > '`+in+`/a'; mv '`+in+`/a' '`+in+`/sub/b'
		ln '`+in+`/sub/b' '`+in+`/c'; echo gone > /dev/null; rm '`+in+`/c'; sh -c "echo y >> '`+in+`/sub/b'"`, open)
	require.NoError(t, err, said)
	assert.Equal(t, "theirs", said, "reading is open")
	assert.FileExists(t, filepath.Join(in, "sub", "b"))

	for name, script := range map[string]string{
		"new file":              "echo x > '" + out + "/new'",
		"append":                "echo x >> '" + kept + "'",
		"empty":                 ": > '" + kept + "'",
		"delete":                "rm -f '" + kept + "'",
		"new folder":            "mkdir '" + out + "/d'",
		"through a folder link": "echo x > '" + in + "/away/new'",
		"through a file link":   "echo x > '" + in + "/file'",
		"delete through a link": "rm -f '" + in + "/away/kept'",
		"move over it":          "echo x > '" + in + "/m'; mv -f '" + in + "/m' '" + kept + "'",
		"move out":              "mv -f '" + kept + "' '" + in + "/taken'",
		"a child of a child":    "sh -c \"sh -c 'echo x > " + out + "/new'\"",
	} {
		said, err := shell(t, script, open)
		assert.Error(t, err, name+": "+said)
		content, err := os.ReadFile(kept)
		require.NoError(t, err, name)
		assert.Equal(t, "theirs", string(content), name)
		entries, err := os.ReadDir(out)
		require.NoError(t, err)
		assert.Len(t, entries, 1, name)
	}
}

// The folder that was opened counts, not what its path leads to by then.
func TestCommand_holdsOnToTheFolder(t *testing.T) {
	base := testutil.CanonicalTempDir(t)
	in, out := filepath.Join(base, "in"), filepath.Join(base, "out")
	require.NoError(t, os.Mkdir(in, 0o755))
	require.NoError(t, os.Mkdir(out, 0o755))
	open := folder(t, in)
	require.NoError(t, os.Rename(in, in+"-moved"))
	require.NoError(t, os.Symlink(out, in))
	path, err := open.RealPath()
	require.NoError(t, err)
	assert.Equal(t, in+"-moved", path)
	require.NoError(t, open.Mkdir("made"))
	require.NoError(t, open.Mkdir("made"), "it's there")
	assert.DirExists(t, filepath.Join(in+"-moved", "made"))
	assert.Error(t, open.Mkdir("../made"))
	if err := Available(); err != nil {
		t.Skip(err)
	}
	cmd := exec.Command("/bin/sh", "-c", "echo x > '"+in+"/new'")
	if err := Command(cmd, open); err == nil {
		assert.Error(t, cmd.Run())
	}
	assert.NoFileExists(t, filepath.Join(out, "new"))
}

func TestCommand_keepsTheRest(t *testing.T) {
	if err := Available(); err != nil {
		t.Skip(err)
	}
	dir := testutil.CanonicalTempDir(t)
	leak, err := os.Open(os.DevNull)
	require.NoError(t, err)
	defer func() { _ = leak.Close() }()
	cmd := exec.Command("/bin/sh", "-c", `read -r line; echo "$line|$0|$1|$MINE|$(pwd)"; ls /dev/fd/ | wc -l; exit 7`, "name", "a b")
	cmd.Dir, cmd.Env, cmd.Stdin = dir, []string{"MINE=1", "PATH=/usr/bin:/bin"}, strings.NewReader("in\n")
	require.NoError(t, Command(cmd, folder(t, dir)))
	out, err := cmd.Output()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	assert.Equal(t, 7, exit.ExitCode())
	first, count, _ := strings.Cut(string(out), "\n")
	assert.Equal(t, "in|name|a b|1|"+dir, first)
	most := 4 // the standard ones, and the one ls has open
	if runtime.GOOS != "linux" {
		// What this process itself was started with stays open there.
		plain, err := exec.Command("/bin/sh", "-c", "ls /dev/fd/ | wc -l").Output()
		require.NoError(t, err)
		_, err = fmt.Sscan(string(plain), &most)
		require.NoError(t, err)
	}
	var open int
	_, err = fmt.Sscan(count, &open)
	require.NoError(t, err)
	assert.LessOrEqual(t, open, most, "no other file is open")
}

func TestCommand_leavesModesAndTimes(t *testing.T) {
	if err := AttributesAvailable(); err != nil {
		t.Skip(err)
	}
	base := testutil.CanonicalTempDir(t)
	in, out := filepath.Join(base, "in"), filepath.Join(base, "out")
	require.NoError(t, os.Mkdir(in, 0o755))
	require.NoError(t, os.WriteFile(out, []byte("theirs"), 0o600))
	require.NoError(t, os.Symlink(out, filepath.Join(in, "link")))
	before, err := os.Stat(out)
	require.NoError(t, err)
	for _, path := range []string{out, filepath.Join(in, "link")} {
		_, _ = shell(t, "chmod 666 '"+path+"'; touch -t 200001010000 '"+path+"'; chown \"$(id -u)\" '"+path+"'", folder(t, in))
		after, err := os.Stat(out)
		require.NoError(t, err)
		assert.Equal(t, before.Mode(), after.Mode())
		assert.Equal(t, before.ModTime(), after.ModTime())
	}
	said, err := shell(t, "echo x > '"+in+"/new'; chmod 600 '"+in+"/new'", folder(t, in))
	require.NoError(t, err, "git stops when a mode can't be set: "+said)
}

func TestFolderOpenFile(t *testing.T) {
	base := testutil.CanonicalTempDir(t)
	in := filepath.Join(base, "in")
	require.NoError(t, os.MkdirAll(filepath.Join(in, "a", "b"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(in, "a", "b", "file"), []byte("mine"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(base, "file"), []byte("theirs"), 0o600))
	require.NoError(t, os.Symlink(base, filepath.Join(in, "a", "out")))
	require.NoError(t, os.Symlink("b/file", filepath.Join(in, "a", "link")))
	open := folder(t, in)
	file, err := open.OpenFile("a", "b", "file")
	require.NoError(t, err)
	content, err := io.ReadAll(file)
	require.NoError(t, err)
	assert.Equal(t, "mine", string(content))
	require.NoError(t, file.Close())
	for _, names := range [][]string{nil, {""}, {".."}, {"..", "file"}, {"a/b", "file"}, {"a", "b"},
		{"a", "out", "file"}, {"a", "link"}, {"a", "missing"}} {
		_, err := open.OpenFile(names...)
		assert.Error(t, err, names)
	}
}

func TestCommand_needsAProgramThatAnswers(t *testing.T) {
	if err := Available(); err != nil || runtime.GOOS != "linux" {
		t.Skip("the program doesn't start itself here")
	}
	answers = false
	defer func() { answers = true }()
	assert.ErrorContains(t, Command(exec.Command("/bin/true"), folder(t, t.TempDir())), HelperMode)
}

func TestFolderEdit(t *testing.T) {
	base := testutil.CanonicalTempDir(t)
	in, theirs := filepath.Join(base, "in"), filepath.Join(base, "theirs")
	require.NoError(t, os.Mkdir(in, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(in, "f"), []byte("one"), 0o640))
	require.NoError(t, os.WriteFile(theirs, []byte("theirs"), 0o600))
	open := folder(t, in)
	add := func(old []byte) ([]byte, error) {
		assert.FileExists(t, filepath.Join(in, "f.lock"))
		return append(old, " two"...), nil
	}
	check := func(name, want string, mode os.FileMode) {
		t.Helper()
		content, err := os.ReadFile(filepath.Join(in, name))
		require.NoError(t, err)
		assert.Equal(t, want, string(content))
		info, err := os.Stat(filepath.Join(in, name))
		require.NoError(t, err)
		assert.Equal(t, mode, info.Mode().Perm())
		assert.NoFileExists(t, filepath.Join(in, name+".lock"))
	}
	require.NoError(t, open.Edit("f", 0o600, add))
	check("f", "one two", 0o640)
	require.Error(t, open.Edit("f", 0o600, func([]byte) ([]byte, error) { return nil, io.ErrUnexpectedEOF }))
	check("f", "one two", 0o640)
	require.NoError(t, open.Edit("new", 0o644, func(old []byte) ([]byte, error) { return []byte("n" + string(old)), nil }))
	check("new", "n", 0o644)
	require.NoError(t, open.Edit("f", 0o600, func(old []byte) ([]byte, error) {
		// It becomes a link while it's edited.
		require.NoError(t, os.Remove(filepath.Join(in, "f")))
		require.NoError(t, os.Symlink(theirs, filepath.Join(in, "f")))
		return append(old, " three"...), nil
	}))
	check("f", "one two three", 0o640)
	info, err := os.Lstat(filepath.Join(in, "f"))
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())
	content, err := os.ReadFile(theirs)
	require.NoError(t, err)
	assert.Equal(t, "theirs", string(content))
	require.NoError(t, os.Symlink(theirs, filepath.Join(in, "link")))
	require.Error(t, open.Edit("link", 0o600, func([]byte) ([]byte, error) { t.Error("read"); return nil, nil }))
	assert.NoFileExists(t, filepath.Join(in, "link.lock"))
	require.NoError(t, os.WriteFile(filepath.Join(in, "f.lock"), nil, 0o600))
	require.ErrorIs(t, open.Edit("f", 0o600, add), os.ErrExist)
	assert.FileExists(t, filepath.Join(in, "f.lock"), "somebody else's")
	require.Error(t, open.Edit("../theirs", 0o600, add))
}

func TestMakeFolderAndLinkFile(t *testing.T) {
	base := testutil.CanonicalTempDir(t)
	require.NoError(t, os.MkdirAll(filepath.Join(base, "in", "a"), 0o755))
	require.NoError(t, os.Mkdir(filepath.Join(base, "out"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(base, "in", "a", "f"), []byte("f"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(base, "secret"), []byte("s"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(base, "out"), filepath.Join(base, "in", "there")))
	require.NoError(t, os.Symlink(filepath.Join(base, "secret"), filepath.Join(base, "in", "a", "link")))
	in := folder(t, filepath.Join(base, "in"))
	made, err := in.MakeFolder("new", 0o700)
	require.NoError(t, err)
	real, err := made.RealPath()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(base, "in", "new"), real)
	require.NoError(t, made.Close())
	for _, name := range []string{"new", "there", "..", "a/b"} {
		_, err := in.MakeFolder(name, 0o700)
		assert.Error(t, err, name)
	}
	for _, name := range []string{"there", "a/f", "none", ".."} {
		_, err := in.OpenFolder(name)
		assert.Error(t, err, name)
	}
	below, err := in.OpenFolder("a")
	require.NoError(t, err)
	root, err := below.Root()
	require.NoError(t, err)
	_, err = root.Stat("f")
	assert.NoError(t, err)
	require.NoError(t, errors.Join(root.Close(), below.Close()))
	target := filepath.Join(base, "target")
	require.Error(t, in.LinkFile(target, "a", "link"))
	require.Error(t, in.LinkFile(target, "a"))
	assert.NoFileExists(t, target)
	require.NoError(t, in.LinkFile(target, "a", "f"))
	content, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "f", string(content))
}

func TestUmask(t *testing.T) {
	dir := testutil.CanonicalTempDir(t)
	for mask, want := range map[string]os.FileMode{"077": 0o600, "u+rwx,g+rwx": 0o060, "000": 0o666} {
		path := filepath.Join(dir, "f"+mask[:2])
		cmd := exec.Command("/bin/sh", "-c", `: > "$1"; exit 3`, "x", path)
		require.NoError(t, Umask(cmd, mask))
		if err := Command(cmd, folder(t, dir)); err != nil {
			require.ErrorIs(t, err, ErrUnavailable)
		}
		var exit *exec.ExitError
		require.ErrorAs(t, cmd.Run(), &exit, mask)
		assert.Equal(t, 3, exit.ExitCode())
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, want, info.Mode().Perm()&want, mask)
		if mask == "077" {
			assert.Equal(t, want, info.Mode().Perm())
		}
	}
}

func TestOpen_refusesWhatIsNoFolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	_, err := Open(path)
	assert.Error(t, err)
}
