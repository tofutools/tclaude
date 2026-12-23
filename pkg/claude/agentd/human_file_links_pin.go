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
	tclcommon "github.com/tofutools/tclaude/pkg/common"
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
//
// It never opens tclaude's own state: closing any descriptor of a file drops
// every lock this process holds on it, and SQLite relies on those locks.
func openPinnedPath(path string) (*os.File, os.FileInfo, error) {
	private, err := privateStateFiles()
	if err != nil {
		return nil, nil, err
	}
	dir, err := openRetry(func() (int, error) { return unix.Open("/", sandboxProfileDirectoryOpenFlags(), 0) })
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = unix.Close(dir) }()
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	name := parts[len(parts)-1]
	var stat unix.Stat_t
	for _, part := range parts[:len(parts)-1] {
		next, err := openRetry(func() (int, error) {
			return unix.Openat(dir, part, sandboxProfileDirectoryOpenFlags(), 0)
		})
		if err != nil {
			return nil, nil, err
		}
		_ = unix.Close(dir)
		dir = next
		if err := unix.Fstat(dir, &stat); err != nil {
			return nil, nil, err
		}
		if private[fileIdentityOf(&stat)] {
			return nil, nil, filelink.ErrNotLinkable
		}
	}
	// Opening a device can have effects of its own, so look first.
	if err := unix.Fstatat(dir, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, nil, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || private[fileIdentityOf(&stat)] {
		return nil, nil, filelink.ErrNotLinkable
	}
	fd, err := openRetry(func() (int, error) {
		return unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	})
	if err != nil {
		return nil, nil, err
	}
	return filelink.Check(os.NewFile(uintptr(fd), path))
}

type fileIdentity struct{ device, inode uint64 }

func fileIdentityOf(stat *unix.Stat_t) fileIdentity {
	return fileIdentity{uint64(stat.Dev), stat.Ino} //nolint:unconvert // Dev is an int32 on macOS
}

// privateStateFiles is tclaude's private data directory, and the database files
// in it, which a hard link could name from elsewhere.
func privateStateFiles() (map[fileIdentity]bool, error) {
	out := map[fileIdentity]bool{}
	var stat unix.Stat_t
	if err := unix.Stat(tclcommon.TclaudeDataDir(), &stat); err != nil {
		return nil, err
	}
	out[fileIdentityOf(&stat)] = true
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := unix.Stat(db.DBPath()+suffix, &stat); err == nil {
			out[fileIdentityOf(&stat)] = true
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return out, nil
}

// openRetry repeats an open that a signal interrupted, as os.Open does.
func openRetry(open func() (int, error)) (int, error) {
	for {
		fd, err := open()
		if !errors.Is(err, unix.EINTR) {
			return fd, err
		}
	}
}
