package agentd

import (
	"errors"
	"io/fs"
	"os"
	"syscall"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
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

func isGoneError(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
