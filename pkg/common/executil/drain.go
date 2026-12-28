package executil

import (
	"os/exec"
	"time"
)

// RunDrained is cmd.Run for a command whose Stdout and Stderr are writers, with
// all that the command wrote.
//
// os/exec closes the pipes cmd.WaitDelay after the command has ended, read or
// not. That bounds the wait for a child that keeps them open, but on a stalled
// machine the reader may not have had a turn by then: a command that is done
// comes back as ErrWaitDelay, its output gone. Here the pipes are emptied first,
// without waiting for more, and how they end says which of the two it was.
//
// leftover is how long a child that outlives the command may keep a pipe open.
// If one still does then, the result is exec.ErrWaitDelay, with what is there.
// The writers must not block, as nothing bounds them. A Stdin that is no file is
// still copied by os/exec, within cmd.WaitDelay.
func RunDrained(cmd *exec.Cmd, leftover time.Duration) error {
	return runDrained(cmd, cmd.Start, cmd.Wait, leftover)
}

// RunDrained is the function RunDrained for a Cmd.
func (c *Cmd) RunDrained(leftover time.Duration) error {
	return runDrained(c.Cmd, c.Start, c.Wait, leftover)
}
