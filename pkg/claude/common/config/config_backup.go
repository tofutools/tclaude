package config

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// BackupConfig is the opt-in backup of the whole fleet on this machine: every
// agent and group with its conversations, written to a restic repository. See
// docs/backup.md. Off by default.
type BackupConfig struct {
	// Enabled runs the scheduled backups in agentd. `tclaude backup run`
	// works without it.
	Enabled bool `json:"enabled,omitempty"`
	// Repository is a restic repository: a folder, or any address restic
	// takes (sftp:…, s3:…).
	Repository string `json:"repository,omitempty"`
	// PasswordFile or PasswordCommand gives the repository's password. One
	// of them is required for scheduled backups.
	PasswordFile    string `json:"password_file,omitempty"`
	PasswordCommand string `json:"password_command,omitempty"`
	// Every is the time between full backups, a Go duration. Default 1h.
	Every string `json:"every,omitempty"`
	// ExtraFolders are folders inside the home folder to back up as well:
	// work that exists nowhere else.
	ExtraFolders []string `json:"extra_folders,omitempty"`
	// Keep is how many backups to keep; nil means the defaults.
	Keep *BackupKeepConfig `json:"keep,omitempty"`
	// Git is a second, readable copy with a switch of its own.
	Git *BackupGitConfig `json:"git,omitempty"`
}

// BackupGitConfig is the readable copy of tclaude's database in a local Git
// repository. It is not encrypted.
type BackupGitConfig struct {
	Enabled bool `json:"enabled,omitempty"`
	// Repository is a folder that only these backups write to.
	Repository string `json:"repository,omitempty"`
	// Every is the time between passes, a Go duration. Default 1h.
	Every string `json:"every,omitempty"`
	// Push sends each commit to the repository's remote "origin", which the
	// operator adds.
	Push bool `json:"push,omitempty"`
}

// EveryDuration is the resolved time between passes.
func (g BackupGitConfig) EveryDuration() time.Duration {
	return BackupConfig{Every: g.Every}.EveryDuration()
}

// GitSettings returns the readable copy's block; its zero value is off.
func (b BackupConfig) GitSettings() BackupGitConfig {
	if b.Git == nil {
		return BackupGitConfig{}
	}
	return *b.Git
}

// BackupKeepConfig is the retention: the newest backup of each of the last N
// hours, days, weeks and months.
type BackupKeepConfig struct {
	Hourly  int `json:"hourly,omitempty"`
	Daily   int `json:"daily,omitempty"`
	Weekly  int `json:"weekly,omitempty"`
	Monthly int `json:"monthly,omitempty"`
}

const (
	DefaultBackupEvery = time.Hour
	MinBackupEvery     = 5 * time.Minute
)

// DefaultBackupKeep is the retention when the config names none.
var DefaultBackupKeep = BackupKeepConfig{Hourly: 24, Daily: 7, Weekly: 5, Monthly: 12}

// BackupSettings returns the backup block with defaults filled in. Nil-safe.
func (c *Config) BackupSettings() BackupConfig {
	var b BackupConfig
	if c != nil && c.Backup != nil {
		b = *c.Backup
	}
	keep := DefaultBackupKeep
	if b.Keep != nil && *b.Keep != (BackupKeepConfig{}) {
		keep = *b.Keep
	}
	b.Keep = &keep
	return b
}

// EveryDuration is the resolved time between full backups.
func (b BackupConfig) EveryDuration() time.Duration {
	d, err := time.ParseDuration(b.Every)
	if err != nil {
		return DefaultBackupEvery
	}
	return max(d, MinBackupEvery)
}

func validateBackup(b *BackupConfig) []string {
	if b == nil {
		return nil
	}
	var errs []string
	if b.Enabled && strings.TrimSpace(b.Repository) == "" {
		errs = append(errs, "backups are on, but backup.repository does not say where they go")
	}
	// restic would look for it in whatever folder the daemon runs in.
	folder := strings.TrimPrefix(b.Repository, "local:")
	if folder != "" && !strings.Contains(folder, ":") && !filepath.IsAbs(folder) && !strings.HasPrefix(b.Repository, "~/") {
		errs = append(errs, "backup.repository must be a restic address, an absolute path, or start with ~/")
	}
	if b.Enabled && strings.TrimSpace(b.PasswordFile) == "" && strings.TrimSpace(b.PasswordCommand) == "" {
		errs = append(errs, "backups are on, but there is no backup.password_file or backup.password_command")
	}
	if b.PasswordFile != "" && b.PasswordCommand != "" {
		errs = append(errs, "set backup.password_file or backup.password_command, not both")
	}
	if b.PasswordFile != "" && !filepath.IsAbs(b.PasswordFile) && !strings.HasPrefix(b.PasswordFile, "~/") {
		errs = append(errs, "backup.password_file must be an absolute path or start with ~/")
	}
	if b.Every != "" {
		if d, err := time.ParseDuration(b.Every); err != nil || d < MinBackupEvery {
			errs = append(errs, fmt.Sprintf("backup.every must be a duration of at least %s, such as 1h", MinBackupEvery))
		}
	}
	for _, folder := range b.ExtraFolders {
		if !filepath.IsAbs(folder) && !strings.HasPrefix(folder, "~/") {
			errs = append(errs, fmt.Sprintf("backup.extra_folders: %q must be an absolute path or start with ~/", folder))
		}
	}
	if g := b.Git; g != nil {
		if g.Enabled && strings.TrimSpace(g.Repository) == "" {
			errs = append(errs, "the readable Git copy is on, but backup.git.repository does not say where it goes")
		}
		if g.Repository != "" && !filepath.IsAbs(g.Repository) && !strings.HasPrefix(g.Repository, "~/") {
			errs = append(errs, "backup.git.repository must be a local folder: an absolute path, or one that starts with ~/")
		}
		if g.Every != "" {
			if d, err := time.ParseDuration(g.Every); err != nil || d < MinBackupEvery {
				errs = append(errs, fmt.Sprintf("backup.git.every must be a duration of at least %s, such as 1h", MinBackupEvery))
			}
		}
	}
	if k := b.Keep; k != nil && (k.Hourly < 0 || k.Daily < 0 || k.Weekly < 0 || k.Monthly < 0) {
		errs = append(errs, "backup.keep values must be 0 or more")
	}
	return errs
}
