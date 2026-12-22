package db

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	"github.com/tofutools/tclaude/pkg/common"
)

var (
	// setupLockWait bounds how long an open waits for another process that is
	// creating or upgrading the database. A whole chain on a fresh database
	// takes about a second; this leaves room for a large old one, while a hook
	// or status line still gives up instead of hanging its agent.
	setupLockWait = 20 * time.Second
	// setupLockRetry is how often a waiter looks again.
	setupLockRetry = 20 * time.Millisecond
	// setupLockContended, set by tests, runs when the lock is found held.
	setupLockContended func()
)

// lockSetup makes this the only process relocating, creating or migrating the
// database. The kernel drops the lock when its holder exits, however it exits,
// so a killed holder never blocks the next one.
//
// The lock file is always in the data directory, also when a pre-split daemon
// keeps the database itself in ~/.tclaude, so that every opener agrees on it.
// It is not named db.sqlite*: relocation sweeps those files up.
func lockSetup() (unlock func(), err error) {
	dir := common.TclaudeDataDir()
	if dir == "" {
		return nil, os.ErrNotExist
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "db-setup.lock")
	lock := flock.New(path)
	locked, err := lock.TryLock()
	if err == nil && !locked {
		if setupLockContended != nil {
			setupLockContended()
		}
		ctx, cancel := context.WithTimeout(context.Background(), setupLockWait)
		defer cancel()
		locked, err = lock.TryLockContext(ctx, setupLockRetry)
		if errors.Is(err, context.DeadlineExceeded) {
			_ = lock.Close()
			return nil, fmt.Errorf("another tclaude process is still creating or upgrading the database after %s; try again when it is done (lock: %s)",
				setupLockWait, path)
		}
	}
	if err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("lock database setup %s: %w", path, err)
	}
	if !locked {
		_ = lock.Close()
		return nil, fmt.Errorf("lock database setup %s: not acquired", path)
	}
	return func() { _ = lock.Close() }, nil
}

// isWALDatabase reports whether path is a SQLite database already in WAL mode
// (file format 2 in its header). Until then, another process may still be
// creating it, and merely connecting can make that process's switch to WAL
// fail with "database is locked".
//
// Closing a database file drops this process's own SQLite locks on it, so this
// is only for use before the first connection.
func isWALDatabase(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var header [20]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return false
	}
	return string(header[:16]) == "SQLite format 3\x00" && header[18] == 2 && header[19] == 2
}
