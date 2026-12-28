package gitwork

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/testutil"
)

type world struct {
	t          *testing.T
	root, repo string
}

func newWorld(t *testing.T) world {
	t.Helper()
	root := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	w := world{t: t, root: root, repo: filepath.Join(root, "repo")}
	w.write(".gitconfig", "[user]\n\tname = t\n\temail = t@example.invalid\n[init]\n\tdefaultBranch = main\n", 0o600)
	w.git("init", "-q", w.repo)
	return w
}

func (w world) git(args ...string) string {
	w.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = w.root
	if info, err := os.Stat(w.repo); err == nil && info.IsDir() {
		cmd.Dir = w.repo
	}
	out, err := cmd.CombinedOutput()
	require.NoError(w.t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

func (w world) write(name, content string, mode os.FileMode) (folder string) {
	w.t.Helper()
	name = filepath.Join(w.root, name)
	require.NoError(w.t, os.MkdirAll(filepath.Dir(name), 0o755))
	require.NoError(w.t, os.WriteFile(name, []byte(content), mode))
	require.NoError(w.t, os.Chmod(name, mode))
	return filepath.Dir(name)
}

func (w world) commit() {
	w.t.Helper()
	w.git("add", ".")
	w.git("commit", "-q", "--allow-empty", "-m", "some")
}

func (w world) named() []gitallow.Program {
	w.t.Helper()
	programs, err := ForWorktree(context.Background(), w.repo)
	require.NoError(w.t, err)
	return programs
}

func (w world) program(kind gitallow.Kind, name, origin, content string) gitallow.Program {
	return gitallow.Program{Repo: filepath.Join(w.repo, ".git"), Kind: kind, Name: name, Origin: origin, Content: []byte(content)}
}

func TestForWorktree_hooks(t *testing.T) {
	w := newWorld(t)
	assert.Empty(t, w.named(), "no commit yet, and only samples")
	w.write("repo/.git/hooks/post-merge", "#!/bin/sh\n", 0o755)
	w.write("repo/.git/hooks/post-checkout", "#!/bin/sh\n", 0o644)
	assert.Empty(t, w.named(), "not of a worktree, and not executable")
	w.write("repo/.git/hooks/post-checkout", "#!/bin/sh\necho 1\n", 0o755)
	assert.Equal(t, []gitallow.Program{w.program(gitallow.Hook, "post-checkout", ".git/hooks/post-checkout", "#!/bin/sh\necho 1\n")}, w.named())

	w.write("repo/.git/hooks/post-checkout", strings.Repeat("x", gitallow.MaxContent+1), 0o755)
	long := w.named()
	require.Len(t, long, 1)
	assert.True(t, long[0].TooLong)
	assert.Len(t, long[0].Content, gitallow.MaxContent)

	w.git("config", "core.hooksPath", ".mine")
	w.write("repo/.mine/post-checkout", "#!/bin/sh\necho 2\n", 0o755)
	assert.Empty(t, w.named(), "a new worktree has only what is in the commit")
	w.commit()
	w.write("repo/.mine/post-checkout", "#!/bin/sh\necho 3\n", 0o755)
	assert.Equal(t, []gitallow.Program{w.program(gitallow.Hook, "post-checkout", ".mine/post-checkout", "#!/bin/sh\necho 2\n")}, w.named())

	w.write("elsewhere/post-checkout", "#!/bin/sh\necho 4\n", 0o755)
	elsewhere := []gitallow.Program{w.program(gitallow.Hook, "post-checkout", filepath.Join(w.root, "elsewhere/post-checkout"), "#!/bin/sh\necho 4\n")}
	w.git("config", "core.hooksPath", filepath.Join(w.root, "elsewhere"))
	assert.Equal(t, elsewhere, w.named())
	w.git("config", "core.hooksPath", "~/elsewhere")
	assert.Equal(t, elsewhere, w.named())
	w.git("config", "--unset", "core.hooksPath")
	w.git("config", "--global", "core.hooksPath", "~/elsewhere")
	assert.Empty(t, w.named(), "the user's own")
}

func TestForWorktree_configuredHooks(t *testing.T) {
	w := newWorld(t)
	w.write("repo/tools/run", "#!/bin/sh\n", 0o755)
	w.commit()
	w.git("config", "hook.one.command", "tools/run --now")
	w.git("config", "hook.one.event", "post-checkout")
	w.git("config", "hook.other.command", "echo other")
	w.git("config", "hook.other.event", "post-merge")
	w.git("config", "hook.off.command", "echo off")
	w.git("config", "hook.off.event", "post-checkout")
	w.git("config", "hook.off.enabled", "false")
	w.git("config", "--global", "hook.user.command", "echo user")
	w.git("config", "--global", "hook.user.event", "post-checkout")
	// The user's line, but the repository would say when it runs.
	w.git("config", "--global", "hook.shared.command", "echo shared")
	w.git("config", "hook.shared.event", "post-checkout")
	w.git("config", "alias.hook", "!touch '"+filepath.Join(w.root, "seen")+"'") // git before 2.36 has no such command
	defer func() { assert.NoFileExists(t, filepath.Join(w.root, "seen")) }()
	if out, _ := exec.Command("git", "-C", w.repo, "hook", "list", "post-checkout").CombinedOutput(); strings.Contains(string(out), "usage:") {
		assert.Empty(t, w.named(), "this git doesn't run them")
		return
	}
	want := w.program(gitallow.Hook, "post-checkout hook.one.command", ".git/config", "tools/run --now")
	want.File, want.FileContent = "tools/run", []byte("#!/bin/sh\n")
	found := w.named()
	require.Len(t, found, 2)
	assert.Equal(t, "post-checkout hook.shared.command", found[0].Name)
	assert.Equal(t, want, found[1])
}

func TestForWorktree_filters(t *testing.T) {
	w := newWorld(t)
	w.git("config", "filter.used.smudge", "./tools/out.sh %f")
	w.git("config", "filter.unused.smudge", "echo unused")
	w.git("config", "filter.in.clean", "echo in")
	w.git("config", "filter.lfs.smudge", "git-lfs smudge -- %f")
	w.git("config", "filter.lfs.process", "git-lfs filter-process")
	w.git("config", "--global", "filter.user.smudge", "echo user")
	assert.Empty(t, w.named(), "nothing uses one")
	w.write("repo/tools/out.sh", "#!/bin/sh\ncat\n", 0o755)
	w.write("repo/a/.gitattributes", "*.x filter=used -text\n*.y filter=in\n*.z filter=lfs\n*.u filter=user\n", 0o644)
	w.commit()
	w.write("repo/tools/out.sh", "#!/bin/sh\nchanged\n", 0o755)
	want := w.program(gitallow.Filter, "filter.used.smudge", ".git/config", "./tools/out.sh %f")
	want.File, want.FileContent = "./tools/out.sh", []byte("#!/bin/sh\ncat\n")
	assert.Equal(t, []gitallow.Program{want}, w.named())

	w.git("config", "filter.used.process", "server")
	process := w.program(gitallow.Filter, "filter.used.process", ".git/config", "server")
	assert.Equal(t, []gitallow.Program{process}, w.named(), "git runs this one then")

	w.write("repo/.git/info/attributes", "*.w filter=unused\n", 0o644)
	assert.Equal(t, []gitallow.Program{process, w.program(gitallow.Filter, "filter.unused.smudge", ".git/config", "echo unused")}, w.named())

	w.git("config", "filter.lfs.process", "mine")
	assert.Contains(t, w.named(), w.program(gitallow.Filter, "filter.lfs.process", ".git/config", "mine"), "not the usual line")
}

func TestForWorktree_whichFile(t *testing.T) {
	w := newWorld(t)
	for _, name := range []string{"tools/x", "x.sh", "5", "nice", "sh"} {
		w.write("repo/"+name, name, 0o755)
	}
	require.NoError(t, os.Symlink("x.sh", filepath.Join(w.repo, "link")))
	w.write("repo/.gitattributes", "* filter=f\n", 0o644)
	w.commit()
	for line, file := range map[string]string{
		`./tools/x "%f"`: "./tools/x", `tools/x '%f'`: "tools/x", "sh x.sh %f": "x.sh",
		"/bin/sh tools/x 5": "tools/x", "python3.12 x.sh": "x.sh", "sh sh": "sh",
		// Which one runs isn't sure, or isn't the one that could be shown.
		"nice -n 5 tools/x": "", "sh link ./5": "", "./link ./5": "", "python3 -m tools ./5": "", "A=./5 tools/x": "", "make 5": "",
		"nice": "", "cat": "", `sh -c "tools/x"`: "", "sh -e x.sh": "",
	} {
		w.git("config", "filter.f.smudge", line)
		found := w.named()
		require.Len(t, found, 1)
		assert.Equal(t, file, found[0].File, line)
	}
}

func TestForWorktree_includedAndFromALinkedOne(t *testing.T) {
	w := newWorld(t)
	w.write("repo/.gitattributes", "* filter=f\n", 0o644)
	w.commit()
	w.write("more", "[filter \"f\"]\n\tsmudge = echo more\n", 0o600)
	w.git("config", "include.path", filepath.Join(w.root, "more"))
	want := []gitallow.Program{w.program(gitallow.Filter, "filter.f.smudge", filepath.Join(w.root, "more"), "echo more")}
	assert.Equal(t, want, w.named(), "an included file is as much the repository's")
	linked := filepath.Join(w.root, "linked")
	w.git("-c", "filter.f.smudge=cat", "worktree", "add", "-q", "-b", "linked", linked)
	programs, err := ForWorktree(context.Background(), linked)
	require.NoError(t, err)
	assert.Equal(t, want, programs)
}

func TestLFSHook(t *testing.T) {
	begin, end := "#!/bin/sh\ncommand -v git-lfs >/dev/null 2>&1 || { ", "; exit 2; }\ngit lfs post-checkout \"$@\"\n"
	for _, usual := range []string{
		`printf >&2 "\n%s\n\n" "This repository is configured for Git LFS but 'git-lfs' was not found on your path."`,
		`echo >&2 "\nThis repository is configured for Git LFS.\n"`,
	} {
		assert.True(t, lfsHook.MatchString(begin+usual+end), usual)
	}
	for _, other := range []string{
		`echo >&2 "$(touch x)"`, "echo >&2 \"`touch x`\"", `echo >&2 "a"; touch x; echo "b"`, `echo >&2 "a\" ";touch x;"b"`,
	} {
		assert.False(t, lfsHook.MatchString(begin+other+end), other)
	}
	assert.False(t, lfsHook.MatchString(begin+`echo >&2 "a"`+end+"touch x\n"))
}
