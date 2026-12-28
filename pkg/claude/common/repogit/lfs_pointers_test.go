package repogit

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func lfsPointer(n int) string {
	return fmt.Sprintf("version https://git-lfs.github.com/spec/v1\noid sha256:%064x\nsize %d\n", n, n)
}

func headOf(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}

func TestNewLFSPointers(t *testing.T) {
	dir := repo(t)
	add := func(name, content string) string {
		write(t, filepath.Join(dir, name), content)
		git(t, dir, "add", ".")
		git(t, dir, "commit", "-qm", name)
		return headOf(t, dir)
	}
	found := func(commit string) []LFSPointer {
		t.Helper()
		list, complete, err := NewLFSPointers(context.Background(), dir, commit, "origin")
		require.NoError(t, err)
		assert.True(t, complete)
		return list
	}
	assert.Empty(t, found(headOf(t, dir)))

	there := add("there.bin", lfsPointer(1))
	git(t, dir, "update-ref", "refs/remotes/origin/main", there)
	assert.Empty(t, found(there), "the remote has it")

	add("big/a b.bin", lfsPointer(2))
	add("copy.bin", lfsPointer(2))
	add("text.md", "how a pointer looks:\n"+lfsPointer(3))
	add("long.bin", lfsPointer(4)+strings.Repeat("x-other y\n", 100))
	add("gone.bin", lfsPointer(5))
	git(t, dir, "rm", "-q", "gone.bin")
	git(t, dir, "commit", "-qm", "without")
	head := headOf(t, dir)
	list := found(head)
	require.Len(t, list, 2, "each file once, and one that a later commit removed counts too: %v", list)
	byOID := map[string]LFSPointer{}
	for _, p := range list {
		byOID[p.OID] = p
	}
	assert.Contains(t, []string{"big/a b.bin", "copy.bin"}, byOID[fmt.Sprintf("%064x", 2)].Path)
	assert.Equal(t, LFSPointer{OID: fmt.Sprintf("%064x", 5), Size: 5, Path: "gone.bin"}, byOID[fmt.Sprintf("%064x", 5)])

	// Another remote doesn't have what this one has.
	list, _, err := NewLFSPointers(context.Background(), dir, head, "elsewhere")
	require.NoError(t, err)
	assert.Len(t, list, 3)

	_, complete, err := NewLFSPointers(context.Background(), dir, strings.Repeat("0", 40), "origin")
	assert.Error(t, err)
	assert.False(t, complete)
}

func TestNewLFSPointers_saysWhenThereMayBeMore(t *testing.T) {
	defer func(n int) { maxLFSBlobs = n }(maxLFSBlobs)
	maxLFSBlobs = 10
	dir := repo(t)
	for i := range 20 {
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.bin", i)), []byte(lfsPointer(i)), 0o644))
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "many")
	list, complete, err := NewLFSPointers(context.Background(), dir, headOf(t, dir), "origin")
	require.NoError(t, err)
	assert.NotEmpty(t, list)
	assert.Less(t, len(list), 20)
	assert.False(t, complete)
}

func TestLFSElsewhere(t *testing.T) {
	dir := repo(t)
	is := func(want bool, why string) {
		t.Helper()
		got, err := LFSElsewhere(context.Background(), dir, headOf(t, dir))
		require.NoError(t, err)
		assert.Equal(t, want, got, why)
	}
	git(t, dir, "remote", "add", "origin", "https://git.example/a/b.git")
	git(t, dir, "config", "remote.origin.pushurl", "https://git.example/a/b.git")
	git(t, dir, "config", "lfs.repositoryformatversion", "0")
	is(false, "the remote's own addresses are none for LFS")
	for _, key := range []string{"lfs.url", "lfs.pushurl", "remote.origin.lfsurl", "remote.origin.lfspushurl", "lfs.standalonetransferagent", "lfs.https://git.example/.standalonetransferagent"} {
		git(t, dir, "config", key, "https://files.example/x")
		is(true, key)
		git(t, dir, "config", "--unset", key)
	}
	commit := func(content string) {
		write(t, filepath.Join(dir, ".lfsconfig"), content)
		git(t, dir, "add", ".lfsconfig")
		git(t, dir, "commit", "-qm", "lfsconfig")
	}
	commit("[lfs]\n\tfetchexclude = big\n")
	is(false, "an .lfsconfig without an address")
	commit("[lfs]\n\turl = https://files.example/x\n")
	is(true, ".lfsconfig")
}

func TestParseLFSPointer(t *testing.T) {
	good := lfsPointer(7)
	_, ok := parseLFSPointer([]byte(good))
	assert.True(t, ok)
	for _, bad := range []string{"", "x" + good, strings.Replace(good, "sha256:", "md5:", 1), strings.Replace(good, "size 7", "size -7", 1),
		strings.Replace(good, "size 7", "", 1), strings.Replace(good, "0007", "00", 1), strings.Replace(good, "sha256:0", "sha256:/", 1)} {
		_, ok := parseLFSPointer([]byte(bad))
		assert.False(t, ok, "%q", bad)
	}
}
