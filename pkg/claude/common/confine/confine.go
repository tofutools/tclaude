// Package confine runs a program that may read all that its user may, and
// write only in a few folders. It is for git in a repository that an agent
// works in: whatever is in there, git writes in the repository and nowhere else.
//
// On Linux it also changes no file's mode, owner or times by path, in these
// folders either; the modes of new files are what Umask says.
//
// The program itself is trusted, git or what the operator's own settings name.
// So this is about where it writes, not about what a hostile program could do:
// it says nothing about the network, other processes or sockets.
package confine

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// HelperMode is the private argument with which tclaude starts itself, sets
// the bounds and becomes the program. See probehelper.
const HelperMode = "__tclaude_stacked_probe_confine"

// answers: this program does that. One that doesn't would begin its own work
// again in the program's place; a test binary would run its tests, which start
// the next.
var answers bool

// Answers says that this program gives HelperMode's arguments to RunHelper.
// Command needs it on Linux.
func Answers() { answers = true }

// Main is for the beginning of a program that has no other private modes, such
// as a package's tests.
func Main(args []string) {
	Answers()
	if len(args) > 1 && args[1] == HelperMode {
		_, _ = fmt.Fprintln(os.Stderr, RunHelper(args[2:]))
		os.Exit(74)
	}
}

// ErrUnavailable: this machine has no way to confine a program.
var ErrUnavailable = errors.New("this machine can't keep git's writes inside the repository")

// Folder is a place where the program may write, held open: what counts is the
// folder that was opened, whatever its path leads to later.
type Folder struct {
	file *os.File
	path string
}

// Open opens a folder for Command. The path is followed now, once.
func Open(path string) (*Folder, error) {
	file, err := openFolder(path)
	if err != nil {
		return nil, fmt.Errorf("open %s to confine git: %w", path, err)
	}
	return &Folder{file: file, path: path}, nil
}

// RealPath is where the open folder is, without links: the system says so for
// the folder itself, not for the path with which it was opened.
func (f *Folder) RealPath() (string, error) { return pathOf(f.file) }

// Mkdir makes a folder directly in this one. One that is there is fine.
func (f *Folder) Mkdir(name string) error {
	if name != filepath.Base(name) {
		return fmt.Errorf("%q isn't the name of a folder", name)
	}
	if err := mkdirIn(f.file, name); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func (f *Folder) Close() error { return f.file.Close() }

// Command makes cmd, which hasn't started, write only in these folders and to
// /dev/null; what it starts is bound in the same way. The folders stay open
// until it has started. On an error, such as ErrUnavailable, cmd is as before.
func Command(cmd *exec.Cmd, folders ...*Folder) error {
	if cmd.Err != nil {
		return cmd.Err
	}
	if len(cmd.ExtraFiles) > 0 {
		return errors.New("confine: the program can't have open files of its own")
	}
	return command(cmd, folders)
}

// OpenFile opens a file below the folder for reading, name by name, and follows
// no link on the way. Only an ordinary file is opened.
func (f *Folder) OpenFile(names ...string) (*os.File, error) {
	for _, name := range names {
		if name != filepath.Base(name) || name == "." || name == ".." || name == "/" {
			return nil, fmt.Errorf("%q isn't the name of a file or folder", name)
		}
	}
	if len(names) == 0 {
		return nil, errors.New("no file named")
	}
	file, err := openBelow(f.file, names)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: filepath.Join(names...), Err: err}
	}
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, errors.Join(fmt.Errorf("%s isn't an ordinary file", filepath.Join(names...)), err)
	}
	return file, nil
}

// Umask makes cmd, which hasn't started, run with this umask, as umask(1) reads
// it. It goes before Command.
func Umask(cmd *exec.Cmd, mask string) error {
	if cmd.Err != nil {
		return cmd.Err
	}
	cmd.Args = append([]string{"sh", "-c", `umask "$0" && exec "$@"`, mask, cmd.Path}, cmd.Args[1:]...)
	cmd.Path = "/bin/sh"
	return nil
}
