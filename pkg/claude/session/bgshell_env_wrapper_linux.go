package session

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// readEnvWrapperScript returns the value of envWrapperVar, and nothing else,
// from the environment pid was started with. Never log what it returns. The
// file reads as empty for a moment while pid execs, which is ok=false too.
func readEnvWrapperScript(pid int) (string, bool) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
	if err != nil {
		return "", false
	}
	defer clear(data)
	for entry := range bytes.SplitSeq(data, []byte{0}) {
		if value, ok := bytes.CutPrefix(entry, []byte(envWrapperVar+"=")); ok {
			return string(value), true
		}
	}
	return "", false
}

// processStartedAt places /proc/<pid>/stat's starttime on the wall clock. It
// counts USER_HZ ticks (100 per second on every mainstream architecture) on
// the boot-time clock.
func processStartedAt(pid int) (time.Time, bool) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return time.Time{}, false
	}
	s := string(data)
	// Fields after the parenthesised comm start at field 3; starttime is 22.
	fields := strings.Fields(s[strings.LastIndex(s, ")")+1:])
	if len(fields) < 20 {
		return time.Time{}, false
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil {
		return time.Time{}, false
	}
	return time.Now().Add(time.Duration(ticks)*(time.Second/100) - time.Duration(ts.Nano())), true
}
