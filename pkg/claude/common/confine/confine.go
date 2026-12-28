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
	"io"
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
	if err := makeFolderIn(f.file, name, 0o777); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

// MakeFolder makes a new folder directly in this one and opens it: that very
// one, or it's an error.
func (f *Folder) MakeFolder(name string, mode os.FileMode) (*Folder, error) {
	if name != filepath.Base(name) || name == "." || name == ".." || name == "/" {
		return nil, fmt.Errorf("%q isn't the name of a folder", name)
	}
	if err := makeFolderIn(f.file, name, mode); err != nil {
		return nil, &os.PathError{Op: "mkdir", Path: filepath.Join(f.path, name), Err: err}
	}
	file, err := openFolderIn(f.file, name)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: filepath.Join(f.path, name), Err: err}
	}
	made := &Folder{file: file, path: filepath.Join(f.path, name)}
	in, err := f.RealPath()
	if err == nil {
		var at string
		if at, err = made.RealPath(); err == nil && at != filepath.Join(in, name) {
			err = fmt.Errorf("%s is somewhere else than it was made", made.path)
		}
	}
	if err != nil {
		return nil, errors.Join(err, made.Close())
	}
	return made, nil
}

// LinkFile gives a file below this folder a second name, target, whose folder is
// ours: the same file, without its content being read. No link is followed, and
// only an ordinary file gets one.
func (f *Folder) LinkFile(target string, names ...string) error {
	file, err := f.OpenFile(names...)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	folder := f.file
	if len(names) > 1 {
		if folder, err = openBelow(f.file, names[:len(names)-1]); err != nil {
			return err
		}
		defer func() { _ = folder.Close() }()
	}
	if err := linkIn(folder, names[len(names)-1], target); err == nil {
		// It may have become another since it was opened.
		linked, err := os.Lstat(target)
		if err == nil && linked.Mode().IsRegular() {
			return nil
		}
		if err := os.Remove(target); err != nil {
			return err
		}
	}
	// Another file system, or one without second names.
	to, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(to, file)
	return errors.Join(err, to.Close())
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

// OpenFolder opens a folder below this one, name by name, and follows no link.
func (f *Folder) OpenFolder(names ...string) (*Folder, error) {
	if len(names) == 0 {
		return nil, errors.New("no folder named")
	}
	for _, name := range names {
		if name != filepath.Base(name) || name == "." || name == ".." || name == "/" {
			return nil, fmt.Errorf("%q isn't the name of a folder", name)
		}
	}
	path := filepath.Join(append([]string{f.path}, names...)...)
	file, err := openBelow(f.file, names)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	if info, err := file.Stat(); err != nil || !info.IsDir() {
		_ = file.Close()
		return nil, errors.Join(fmt.Errorf("%s isn't a folder", path), err)
	}
	return &Folder{file: file, path: path}, nil
}

// Root is this very folder for os.Root's calls, which don't leave it.
func (f *Folder) Root() (*os.Root, error) {
	path, err := f.RealPath()
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	is, err := root.Stat(".")
	if err == nil {
		var want os.FileInfo
		if want, err = f.file.Stat(); err == nil && !os.SameFile(is, want) {
			err = fmt.Errorf("%s has become another folder", path)
		}
	}
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return root, nil
}

// Edit changes a file directly in the folder as git changes its configuration:
// the new content is written to <name>.lock, which keeps others out meanwhile and
// then takes the file's place, with its mode. For a file that isn't there edit
// gets nothing, and mode is the new one's. An error that is os.ErrExist says
// that somebody else holds the lock. Nothing is opened through a link.
func (f *Folder) Edit(name string, mode os.FileMode, edit func(old []byte) ([]byte, error)) (err error) {
	if name != filepath.Base(name) {
		return fmt.Errorf("%q isn't the name of a file", name)
	}
	lock := name + ".lock"
	written, err := createIn(f.file, lock)
	if err != nil {
		return &os.PathError{Op: "create", Path: lock, Err: err}
	}
	defer func() {
		_ = written.Close()
		if err != nil {
			_ = removeIn(f.file, lock)
		}
	}()
	var old []byte
	file, err := f.OpenFile(name)
	if err == nil {
		info, statErr := file.Stat()
		old, err = io.ReadAll(io.LimitReader(file, maxEdited+1))
		_ = file.Close()
		if err = errors.Join(err, statErr); err != nil {
			return err
		}
		if len(old) > maxEdited {
			return fmt.Errorf("%s is too long", name)
		}
		mode = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	content, err := edit(old)
	if err != nil {
		return err
	}
	if _, err = written.Write(content); err != nil {
		return err
	}
	if err = written.Chmod(mode); err != nil {
		return err
	}
	if err = written.Close(); err != nil {
		return err
	}
	return renameIn(f.file, lock, name)
}

const maxEdited = 16 << 20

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
