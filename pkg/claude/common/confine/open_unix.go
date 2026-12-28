//go:build linux || darwin

package confine

import (
	"os"

	"golang.org/x/sys/unix"
)

func openBelow(folder *os.File, names []string) (*os.File, error) {
	at := int(folder.Fd())
	for i, name := range names {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
		if i < len(names)-1 {
			flags |= unix.O_DIRECTORY
		}
		fd, err := unix.Openat(at, name, flags, 0)
		if i > 0 {
			_ = unix.Close(at)
		}
		if err != nil {
			return nil, err
		}
		at = fd
	}
	return os.NewFile(uintptr(at), names[len(names)-1]), nil
}

// createIn makes a new file directly in the folder; one that is there is an error.
func createIn(folder *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(folder.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func openFolderIn(folder *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(folder.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

// linkIn gives a file directly in the folder a second name. Of a link it's the
// link itself.
func linkIn(folder *os.File, name, target string) error {
	return unix.Linkat(int(folder.Fd()), name, unix.AT_FDCWD, target, 0)
}

func renameIn(folder *os.File, from, to string) error {
	return unix.Renameat(int(folder.Fd()), from, int(folder.Fd()), to)
}

func removeIn(folder *os.File, name string) error {
	return unix.Unlinkat(int(folder.Fd()), name, 0)
}
