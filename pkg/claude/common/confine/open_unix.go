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
