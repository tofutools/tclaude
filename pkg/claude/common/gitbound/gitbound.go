// Package gitbound gives git a folder of programs (GIT_EXEC_PATH) with which its
// children that read objects do so within bounds; see confine.Reading. Git itself,
// ssh, the network and the user's credential helpers are as they always are.
//
// In a push all that is sent comes from "git pack-objects", in a fetch all that
// is kept goes through "git index-pack" or "git unpack-objects".
package gitbound

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
)

// Bound are the commands of git's that read a repository's objects and that git
// starts, or might, for a fetch or a push. The others aren't bound: a credential
// helper may well ask "git config".
var Bound = []string{
	"pack-objects", "index-pack", "unpack-objects", "rev-list",
	"http-push", "http-fetch", "bundle", "cat-file", "fsck", "gc", "repack",
	"commit-graph", "multi-pack-index", "prune", "prune-packed",
}

// theirs are the other side's commands when that is on this machine: they are
// about its repository, and nothing here holds for what they start.
var theirs = []string{"upload-pack", "receive-pack", "upload-archive"}

const (
	askLibraries = "tclaude-libraries"
	askStarts    = "tclaude-starts"
)

// Git is a git that is installed here.
type Git struct {
	Path string   // the program
	Env  []string // all of its environment
}

// Programs makes the folder dir, which isn't there yet, for GIT_EXEC_PATH. The
// bounds are those of the repository; what git needs for itself is added.
//
// The error is confine.ErrUnavailable where a program can't be confined. Any
// other one says that git can't be started this way, and it shouldn't be then.
func Programs(ctx context.Context, dir string, git Git, bounds confine.Reading) error {
	if err := confine.Available(); err != nil {
		return err
	}
	core, err := git.run(ctx, "", "--exec-path")
	core = strings.TrimSpace(core)
	if err != nil || !filepath.IsAbs(core) {
		return fmt.Errorf("ask %s where its programs are: %q, %w", git.Path, core, err)
	}
	real := filepath.Join(core, "git")
	if info, err := os.Stat(real); err != nil || !info.Mode().IsRegular() {
		if real, err = filepath.EvalSymlinks(git.Path); err != nil {
			return err
		}
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	if err := link(dir, core, real); err != nil {
		return err
	}
	key, err := keyOf(git.Path, real)
	if err != nil {
		return err
	}
	folders, known := needed.Load(key)
	if !known {
		if folders, err = git.folders(ctx, dir, core, real); err != nil {
			return err
		}
	}
	bounds.Read = append(slices.Clone(bounds.Read), confine.Place{Path: dir})
	for _, folder := range folders.([]string) {
		bounds.Read = append(bounds.Read, confine.Place{Path: folder})
	}
	// A list of the user's that git hands to index-pack by its path.
	if list, err := git.run(ctx, "", "config", "--type=path", "--get", "fetch.fsck.skipList"); err == nil && filepath.IsAbs(strings.TrimSpace(list)) {
		bounds.Read = append(bounds.Read, confine.Place{Path: strings.TrimSpace(list)})
	}
	start, err := confine.Reader(filepath.Join(dir, "bounds"), bounds)
	if err != nil {
		return err
	}
	if err := write(dir, "git", script(dir, real, start)); err != nil {
		return err
	}
	if known {
		return nil
	}
	if err := write(dir, "git-"+askStarts, "#!/bin/sh\nexec "+words(append(start, real))+" version\n"); err != nil {
		return err
	}
	if _, err := git.run(ctx, dir, askStarts); err != nil {
		return fmt.Errorf("%s doesn't start when it may read only the repository and what belongs to git (%s): %w. "+
			"Something that it needs is in another folder. Put a git from your system's packages first in the PATH of tclaude's daemon",
			git.Path, strings.Join(folders.([]string), ", "), err)
	}
	needed.Store(key, folders)
	return nil
}

// needed is, for each git that has started within bounds, what it needs to read.
var needed sync.Map // key -> []string

type key struct {
	path, real  string
	size, mtime int64
}

func keyOf(path, real string) (key, error) {
	info, err := os.Stat(real)
	if err != nil {
		return key{}, err
	}
	return key{path, real, info.Size(), info.ModTime().UnixNano()}, nil
}

func (g Git) run(ctx context.Context, programs string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, g.Path, args...)
	cmd.Dir, cmd.Env = "/", slices.Clone(g.Env)
	if programs != "" {
		cmd.Env = append(cmd.Env, "GIT_EXEC_PATH="+programs)
		cmd.Dir = programs
	}
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	return string(out), err
}

// folders are what a child of git's reads before it comes to the repository.
func (g Git) folders(ctx context.Context, dir, core, real string) ([]string, error) {
	folders := []string{core, filepath.Dir(real)}
	if runtime.GOOS != "linux" {
		return folders, nil // the bounds are about objects only
	}
	folders = append(folders, "/lib", "/lib32", "/lib64", "/usr/lib", "/usr/lib32", "/usr/lib64", "/usr/libexec",
		"/usr/share", "/bin", "/usr/bin", "/etc", "/proc", "/dev/urandom", "/sys/devices/system/cpu")
	// The loader says where it finds the libraries, in the environment that git
	// gives a child. A static git has none, and just says its version.
	ask := "#!/bin/sh\nLD_TRACE_LOADED_OBJECTS=1 exec " + quote(real) + " version\n"
	if err := write(dir, "git-"+askLibraries, ask); err != nil {
		return nil, err
	}
	libraries, err := g.run(ctx, dir, askLibraries)
	if err != nil {
		return nil, fmt.Errorf("ask %s for its libraries: %w", g.Path, err)
	}
	// Git and a library are often links to a file in another folder.
	for _, file := range append(strings.Fields(libraries), real) {
		if !filepath.IsAbs(file) {
			continue
		}
		folders = append(folders, filepath.Dir(file))
		if resolved, err := filepath.EvalSymlinks(file); err == nil {
			folders = append(folders, filepath.Dir(resolved))
		}
	}
	slices.Sort(folders)
	return slices.Compact(folders), nil
}

// link puts git's own programs into the folder. Those that are git itself under
// another name become ours.
func link(dir, core, real string) error {
	git, err := os.Stat(real)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(core)
	if err != nil {
		return err
	}
	ours := func(name string) error {
		if err := os.Symlink("git", filepath.Join(dir, name)); !errors.Is(err, fs.ErrExist) {
			return err
		}
		return nil
	}
	// First, as a git may have a copy of itself for each command.
	for _, name := range slices.Concat(Bound, theirs) {
		if err := ours("git-" + name); err != nil {
			return err
		}
	}
	for _, entry := range entries {
		at := filepath.Join(core, entry.Name())
		info, err := os.Stat(at)
		switch {
		case entry.Name() == "git" || err != nil:
		case os.SameFile(info, git):
			if err := ours(entry.Name()); err != nil {
				return err
			}
		default:
			if err := os.Symlink(at, filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
		}
	}
	return nil
}

// script is the "git" that git starts.
func script(dir, real string, start []string) string {
	return `#!/bin/sh
name=${0##*/}
[ "$name" = git ] || set -- "${name#git-}" "$@"
command= value=
for word; do
	if [ "$value" ]; then value=; continue; fi
	case $word in
	-c | -C | --shallow-file | --git-dir | --work-tree | --namespace | --config-env | --attr-source) value=1 ;;
	-*) ;;
	*) command=$word; break ;;
	esac
done
case $command in
` + strings.Join(Bound, " | ") + `)
	# The settings that matter came with the environment.
	export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 HOME=` + quote(dir) + `
	unset XDG_CONFIG_HOME
	exec ` + words(append(start, real)) + ` "$@" ;;
` + strings.Join(theirs, " | ") + `)
	unset GIT_EXEC_PATH
	ours=` + quote(dir) + `:
	while [ "${PATH#"$ours"}" != "$PATH" ]; do PATH=${PATH#"$ours"}; done ;;
esac
exec ` + quote(real) + ` "$@"
`
}

func words(of []string) string {
	quoted := make([]string, len(of))
	for i, word := range of {
		quoted[i] = quote(word)
	}
	return strings.Join(quoted, " ")
}

func quote(word string) string { return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'" }

func write(dir, name, text string) error {
	return os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700)
}
