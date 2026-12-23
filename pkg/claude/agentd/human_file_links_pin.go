package agentd

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/filelink"
)

// pinFileInfo records which file info describes, and its state.
func pinFileInfo(link *db.HumanFileLink, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	link.Device, link.Inode = uint64(stat.Dev), stat.Ino //nolint:unconvert // Dev is an int32 on macOS
	link.Size, link.MtimeNs = info.Size(), info.ModTime().UnixNano()
	return true
}

// fileLinkMatches reports whether info is still the pinned file, unchanged.
func fileLinkMatches(link db.HumanFileLink, info os.FileInfo) bool {
	now := link
	return pinFileInfo(&now, info) && now == link
}

func isGoneError(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// openPinnedPath opens a clean absolute path without following a symlink in any
// part of it, so it only ever passes the file's real parents.
func openPinnedPath(path string) (*os.File, os.FileInfo, error) {
	dir, err := unix.Open("/", sandboxProfileDirectoryOpenFlags(), 0)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = unix.Close(dir) }()
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	name := parts[len(parts)-1]
	for _, part := range parts[:len(parts)-1] {
		next, err := unix.Openat(dir, part, sandboxProfileDirectoryOpenFlags(), 0)
		if err != nil {
			return nil, nil, err
		}
		_ = unix.Close(dir)
		dir = next
	}
	// Opening a device can have effects of its own, so look first.
	var stat unix.Stat_t
	if err := unix.Fstatat(dir, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, nil, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, nil, filelink.ErrNotLinkable
	}
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	return filelink.Check(os.NewFile(uintptr(fd), path))
}
