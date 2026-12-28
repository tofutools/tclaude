package core

import (
	"bytes"
	"errors"
	"io"
	"os"
	"syscall"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Smaller files are not worth a look at others.
const ShareStoredFileFrom = 64 << 10

// ShareStoredFile puts a stored file with the same bytes in the place of the new one at path,
// as another name of it: each goes when its message does. It reports whether it did.
func ShareStoredFile(path string, size int64) bool {
	if size < ShareStoredFileFrom {
		return false
	}
	stored, err := db.MessageFilesOfSize(size)
	if err != nil {
		return false
	}
	looked := map[FileOnDisk]bool{}
	for _, other := range stored {
		on, ok := OnDiskAs(other)
		if !ok || looked[on] {
			continue // another name of one that was looked at
		}
		looked[on] = true
		if same, err := sameBytes(path, other); err != nil || !same {
			continue
		}
		link := path + ".same"
		if os.Link(other, link) != nil {
			return false // this file system may have none, and others of the same bytes are no better
		}
		// It is on no message yet, and the cleanup spares only what is new.
		now := time.Now()
		if os.Chtimes(link, now, now) == nil && os.Rename(link, path) == nil {
			return true
		}
		_ = os.Remove(link)
	}
	return false
}

// FileOnDisk is the file behind a name: equal for two names of one file.
type FileOnDisk struct{ dev, ino uint64 }

func OnDiskAs(path string) (FileOnDisk, bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return FileOnDisk{}, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return FileOnDisk{}, false
	}
	return FileOnDisk{uint64(st.Dev), uint64(st.Ino)}, true //nolint:unconvert // Dev is an int32 on macOS
}

func sameBytes(a, b string) (bool, error) {
	x, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer func() { _ = x.Close() }()
	y, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer func() { _ = y.Close() }()
	p, q := make([]byte, 128<<10), make([]byte, 128<<10)
	for {
		n, errX := io.ReadFull(x, p)
		m, errY := io.ReadFull(y, q)
		if !bytes.Equal(p[:n], q[:m]) {
			return false, nil
		}
		if errX != nil || errY != nil {
			end := func(err error) bool { return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) }
			return end(errX) && end(errY), nil
		}
	}
}
