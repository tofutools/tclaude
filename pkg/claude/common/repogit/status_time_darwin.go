package repogit

import (
	"os"
	"syscall"
	"time"
)

// statusTime is when the file itself was last touched, its times included.
func statusTime(info os.FileInfo) (time.Time, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(int64(stat.Ctimespec.Sec), int64(stat.Ctimespec.Nsec)), true //nolint:unconvert // 32 bits on some
}
