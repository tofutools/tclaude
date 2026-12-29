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
	start, real, err := begin(ctx, dir, git, bounds)
	if err != nil {
		return err
	}
	return write(dir, "git", script(dir, real, start))
}

// Start is the beginning of a command line for git as a whole within these
// bounds; its path and arguments follow. The folder dir and the error are as with
// Programs.
func Start(ctx context.Context, dir string, git Git, bounds confine.Reading) ([]string, error) {
	start, _, err := begin(ctx, dir, git, bounds)
	return start, err
}

func begin(ctx context.Context, dir string, git Git, bounds confine.Reading) (start []string, real string, err error) {
	if err := confine.Available(); err != nil {
		return nil, "", err
	}
	core, err := git.run(ctx, "", "--exec-path")
	core = strings.TrimSpace(core)
	if err != nil || !filepath.IsAbs(core) {
		return nil, "", fmt.Errorf("ask %s where its programs are: %q, %w", git.Path, core, err)
	}
	real = filepath.Join(core, "git")
	if info, err := os.Stat(real); err != nil || !info.Mode().IsRegular() {
		if real, err = filepath.EvalSymlinks(git.Path); err != nil {
			return nil, "", err
		}
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, "", err
	}
	if err := link(dir, core, real); err != nil {
		return nil, "", err
	}
	key, err := keyOf(git.Path, real)
	if err != nil {
		return nil, "", err
	}
	var folders []string
	found, known := needed.Load(key)
	if known {
		folders = found.([]string)
	} else if folders, err = git.folders(ctx, dir, core, real); err != nil {
		return nil, "", err
	}
	bounds.Read = append(slices.Clone(bounds.Read), confine.Place{Path: dir})
	for _, folder := range folders {
		bounds.Read = append(bounds.Read, confine.Place{Path: folder})
	}
	// Files of the user's that git reads by their paths.
	for _, setting := range []string{"fetch.fsck.skipList", "core.attributesFile", "core.excludesFile"} {
		if file, err := git.run(ctx, "", "config", "--type=path", "--get", setting); err == nil && filepath.IsAbs(strings.TrimSpace(file)) {
			bounds.Read = append(bounds.Read, confine.Place{Path: strings.TrimSpace(file)})
		}
	}
	for _, file := range git.usersFiles() {
		bounds.Read = append(bounds.Read, confine.Place{Path: file})
	}
	if start, err = confine.Reader(filepath.Join(dir, "bounds"), bounds); err != nil {
		return nil, "", err
	}
	if known {
		return start, real, nil
	}
	if err := write(dir, "git-"+askStarts, "#!/bin/sh\nexec "+words(append(start, real))+" version\n"); err != nil {
		return nil, "", err
	}
	if _, err := git.run(ctx, dir, askStarts); err != nil {
		return nil, "", fmt.Errorf("%s doesn't start when it may read only the repository and what belongs to git (%s): %w. "+
			"Something that it needs is in another folder. Put a git from your system's packages first in the PATH of tclaude's daemon",
			git.Path, strings.Join(folders, ", "), err)
	}
	needed.Store(key, folders)
	return start, real, nil
}

// usersFiles are those that git reads where no setting names another.
func (g Git) usersFiles() []string {
	folder := ""
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME"} {
		for _, entry := range g.Env {
			if value, ok := strings.CutPrefix(entry, name+"="); ok && filepath.IsAbs(value) {
				folder = value
				if name == "HOME" {
					folder = filepath.Join(value, ".config")
				}
			}
		}
	}
	if folder == "" {
		return nil
	}
	return []string{filepath.Join(folder, "git", "attributes"), filepath.Join(folder, "git", "ignore")}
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
	folders := []string{core, filepath.Dir(real), filepath.Dir(g.Path)}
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
