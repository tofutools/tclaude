//go:build windows

package executil

import (
	"os/exec"
	"time"
)

func runDrained(cmd *exec.Cmd, start, wait func() error, leftover time.Duration) error {
	cmd.WaitDelay = leftover
	if err := start(); err != nil {
		return err
	}
	return wait()
}
