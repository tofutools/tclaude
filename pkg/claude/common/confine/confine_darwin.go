package confine

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

const sandboxExec = "/usr/bin/sandbox-exec"

// Available says whether Command can work here.
func Available() error {
	if info, err := os.Stat(sandboxExec); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is missing", ErrUnavailable, sandboxExec)
	}
	return nil
}

// AttributesAvailable: the profile's rule for writing covers them.
func AttributesAvailable() error { return Available() }

func pathOf(folder *os.File) (string, error) {
	path := make([]byte, unix.PathMax)
	_, _, errno := unix.Syscall(unix.SYS_FCNTL, folder.Fd(), unix.F_GETPATH, uintptr(unsafe.Pointer(&path[0])))
	if errno != 0 {
		return "", errno
	}
	return unix.ByteSliceToString(path), nil
}

func makeFolderIn(folder *os.File, name string, mode os.FileMode) error {
	return unix.Mkdirat(int(folder.Fd()), name, uint32(mode.Perm()))
}

func openFolder(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// Seatbelt knows folders by path only, but by the real one: it looks at where
// a write arrives, after all links.
func command(cmd *exec.Cmd, folders []*Folder) error {
	if err := Available(); err != nil {
		return err
	}
	profile := strings.Builder{}
	profile.WriteString(`(version 1)(allow default)(deny file-write*)(allow file-write* (literal "/dev/null"))`)
	argv := []string{sandboxExec}
	for i, folder := range folders {
		path, err := folder.RealPath()
		if err != nil {
			return err
		}
		name := fmt.Sprintf("FOLDER%d", i)
		fmt.Fprintf(&profile, `(allow file-write* (subpath (param "%s")))`, name)
		argv = append(argv, "-D", name+"="+path)
	}
	argv = append(argv, "-p", profile.String(), cmd.Path)
	cmd.Path, cmd.Args = sandboxExec, append(argv, cmd.Args[1:]...)
	return nil
}

// RunHelper is for Linux only.
func RunHelper([]string) error { return ErrUnavailable }
