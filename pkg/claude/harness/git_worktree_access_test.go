package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// The grant is the main worktree (which holds the shared Git metadata), never
// the directory that contains it: that parent is typically a folder of
// unrelated repositories (~/src), so granting it would make every one of them
// writable.
func TestGitWorktreeWriteDirsGrantsMainWorktreeNotItsParent(t *testing.T) {
	for _, common := range []string{
		filepath.FromSlash("/home/dev/src/project/.git"),
		filepath.FromSlash("/home/dev/project/.git"),
	} {
		want := []string{filepath.Dir(common)}
		if got := GitWorktreeWriteDirs("", common); !reflect.DeepEqual(got, want) {
			t.Fatalf("GitWorktreeWriteDirs(%q) = %v, want %v", common, got, want)
		}
	}
	// A non-".git" common dir (bare repo / unusual layout) is granted as is.
	bare := filepath.FromSlash("/home/dev/src/bare.git")
	if got := GitWorktreeWriteDirs("", bare); !reflect.DeepEqual(got, []string{bare}) {
		t.Fatalf("GitWorktreeWriteDirs(bare) = %v, want [%s]", got, bare)
	}
	if got := GitWorktreeWriteDirs("", ""); got != nil {
		t.Fatalf("GitWorktreeWriteDirs(\"\") = %v, want nil", got)
	}
}

func TestGitWorktreeWriteDirsIncludesExactLinkedAdminDir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	repo := filepath.Join(root, "repo")
	wt := filepath.Join(root, "repo-feature")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git -C %s %v: %v\n%s", dir, args, err, out)
		}
	}
	runGit(repo, "init")
	runGit(repo, "-c", "user.name=tclaude", "-c", "user.email=tclaude@example.invalid",
		"commit", "--allow-empty", "-m", "initial")
	runGit(repo, "worktree", "add", "-b", "feature", wt)

	commonDir, err := GitCommonDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	gitDir, err := GitDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{repo, filepath.Join(repo, ".git", "worktrees", filepath.Base(wt))}
	if gitDir != want[1] {
		t.Fatalf("GitDir() = %q, want %q", gitDir, want[1])
	}
	if got := GitWorktreeWriteDirs(wt, commonDir); !reflect.DeepEqual(got, want) {
		t.Fatalf("GitWorktreeWriteDirs() = %v, want %v", got, want)
	}
}

func TestIsDefaultSiblingWorktree(t *testing.T) {
	common := filepath.FromSlash("/home/dev/git/project/.git")
	for _, tc := range []struct {
		cwd  string
		want bool
	}{
		{filepath.FromSlash("/home/dev/git/project-feature"), true},
		{filepath.FromSlash("/home/dev/git/project"), false},
		{filepath.FromSlash("/home/dev/git/other-feature"), false},
		{filepath.FromSlash("/home/dev/git/project-feature/subdir"), false},
	} {
		if got := IsDefaultSiblingWorktree(tc.cwd, common); got != tc.want {
			t.Errorf("IsDefaultSiblingWorktree(%q) = %v, want %v", tc.cwd, got, tc.want)
		}
	}
}

// A conversation is resumed although the folder it began in is gone.
func TestGitDirsOfAFolderThatIsGone(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	for _, ask := range []func(string) (string, error){GitCommonDir, GitDir} {
		if dir, err := ask(gone); dir != "" || err != nil {
			t.Errorf("got %q, %v; want no repository and no error", dir, err)
		}
	}
}
