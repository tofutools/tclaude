// Package restorehold keeps a machine restored from a backup from acting.
//
// A restore copies a machine's identity: its federation key, its agents, its
// schedules. If the old machine still runs, two nodes with one identity would
// answer the same mail, fire the same schedules and push each other off the
// hub. So a restored node starts held: it shows what it has, but launches no
// agent, fires no schedule and does not connect to federation, until the
// operator says that the old machine is gone (`tclaude backup release-hold`).
//
// The hold is one file in the data directory, written before the restored
// database is put in place. Whatever starts work asks Check first.
package restorehold

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	"github.com/tofutools/tclaude/pkg/common"
)

// FileName is the hold's file in the data directory.
const FileName = "restore-hold.json"

// Info says where a held machine's state came from.
type Info struct {
	RestoredAt time.Time `json:"restored_at"`
	BackupTime time.Time `json:"backup_time"`
	Host       string    `json:"host"`
	Snapshot   string    `json:"snapshot"`
}

// ErrHeld is returned by Check while the machine is held.
var ErrHeld = errors.New("this machine was restored from a backup and is held: it launches no agents, runs no schedules and does not connect to federation. When the old machine is gone for good, run `tclaude backup release-hold`")

// Path is the hold's file on this machine, "" without a home folder.
func Path() string {
	dir := common.TclaudeDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, FileName)
}

// Held reports whether this machine is held. Only a missing file means it is
// not: a hold that cannot be read holds. The exception is a sandboxed agent,
// which may not look; the daemon decides for it.
func Held() bool {
	path := Path()
	if path == "" {
		return false
	}
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrPermission) && agentipc.ManagedAgentProcess() {
		return false
	}
	return !errors.Is(err, os.ErrNotExist)
}

// Check returns ErrHeld while the machine is held.
func Check() error {
	if Held() {
		return ErrHeld
	}
	return nil
}

// Load reads where a held machine came from. An error does not mean that it
// is not held.
func Load() (Info, error) {
	var info Info
	raw, err := os.ReadFile(Path())
	if err != nil {
		return info, err
	}
	return info, json.Unmarshal(raw, &info)
}

// Write puts a hold in dataDir.
func Write(dataDir string, info Info) error {
	raw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dataDir, FileName), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	return errors.Join(err, f.Sync(), f.Close())
}

// Release ends the hold, and keeps its file under another name as a record.
func Release() error {
	path := Path()
	if err := os.Rename(path, filepath.Join(filepath.Dir(path), "restore-released.json")); err != nil {
		return fmt.Errorf("release the hold: %w", err)
	}
	return nil
}
