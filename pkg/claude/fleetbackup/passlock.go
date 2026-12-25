package fleetbackup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// One pass runs at a time on a machine, whether the daemon or `tclaude backup
// run` started it. The programs a pass starts hold the same lock: if tclaude
// is killed and its Git or restic lives on, the next pass waits for them. So
// whoever has the lock knows that lock files Git left are nobody's.

type passLockKey struct{}

// lockPass takes the lock, or fails with ErrRunning.
func lockPass(ctx context.Context, home string) (context.Context, func(), error) {
	f, err := os.OpenFile(filepath.Join(home, filepath.FromSlash(stateDir), "run.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return ctx, nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return ctx, nil, ErrRunning
		}
		return ctx, nil, err
	}
	return context.WithValue(ctx, passLockKey{}, f), func() {
		// Outright: something started by Git, such as a shared SSH
		// connection, may still have the file open.
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// holdPassLock makes a program hold the lock of the pass that starts it.
func holdPassLock(ctx context.Context, cmd *exec.Cmd) {
	if f, ok := ctx.Value(passLockKey{}).(*os.File); ok {
		cmd.ExtraFiles = append(cmd.ExtraFiles, f)
	}
}
