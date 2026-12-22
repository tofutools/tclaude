package session

import (
	"time"

	"golang.org/x/sys/unix"
)

// readEnvWrapperScript cannot answer here: macOS withholds the environment
// of its own binaries, /bin/bash and /bin/zsh among them.
func readEnvWrapperScript(int) (string, bool) { return "", false }

func processStartedAt(pid int) (time.Time, bool) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || info.Proc.P_pid != int32(pid) {
		return time.Time{}, false
	}
	st := info.Proc.P_starttime
	return time.Unix(int64(st.Sec), int64(st.Usec)*1000), true
}
