package agentd

import (
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// linuxUserHZ is the clock-tick rate /proc/<pid>/stat reports starttime in.
// It is 100 on every mainstream Linux architecture.
const linuxUserHZ = 100

// readBrokerProcessStart reads pid's start identity (the /proc starttime
// field) and when the process started, without a subprocess. starttime
// counts ticks on the boot-time clock (Linux 5.3+), so the start is placed
// on the wall clock by subtracting the time since boot from now.
func readBrokerProcessStart(pid int) (string, time.Time, error) {
	id, err := oneShotProcessStartTime(pid)
	if err != nil {
		return "", time.Time{}, err
	}
	ticks, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return "", time.Time{}, err
	}
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil {
		return "", time.Time{}, err
	}
	sinceBoot := time.Duration(ts.Nano())
	started := time.Now().Add(-sinceBoot).Add(time.Duration(ticks) * time.Second / linuxUserHZ)
	return id, started, nil
}
