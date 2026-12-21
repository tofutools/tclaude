package agentd

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// readBrokerProcessStart reads pid's start identity (p_starttime, the fork
// time) and when the process started, with one sysctl and no subprocess.
func readBrokerProcessStart(pid int) (string, time.Time, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		if errors.Is(err, unix.ESRCH) {
			return "", time.Time{}, os.ErrNotExist
		}
		return "", time.Time{}, err
	}
	if info.Proc.P_pid != int32(pid) {
		return "", time.Time{}, os.ErrNotExist
	}
	st := info.Proc.P_starttime
	return fmt.Sprintf("%d:%d", st.Sec, st.Usec), time.Unix(int64(st.Sec), int64(st.Usec)*1000), nil
}
