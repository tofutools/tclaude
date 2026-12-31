package fleetbackup

import (
	"context"
	"encoding/json"
	"errors"

	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// History is a local journal, not a catalog of snapshots still in the
// repository. It stays out of the backup with the other files in stateDir.
// Save only an allowlist: repository logins, process output, paths of input
// files, and the warnings mentioning them must not be copied here.
type History struct {
	ID          uint64    `json:"id"`
	Kind        Kind      `json:"kind"`
	Started     time.Time `json:"started"`
	Seconds     float64   `json:"seconds"`
	Source      string    `json:"source"`
	Destination string    `json:"destination"`
	Target      string    `json:"target"`
	Problem     string    `json:"problem,omitempty"`
	Snapshot    string    `json:"snapshot,omitempty"`
	Files       int64     `json:"files,omitempty"`
	Bytes       int64     `json:"bytes,omitempty"`
	Added       int64     `json:"added,omitempty"`
	Harnesses   []string  `json:"harnesses,omitempty"`
	Extra       int       `json:"extra,omitempty"`
	Warnings    []string  `json:"warnings,omitempty"`
	Pushed      bool      `json:"pushed,omitempty"`
}

const historyLimit = 500

type scheduledKey struct{}

// Scheduled marks timer passes so the journal can tell them from runs
// explicitly requested through Config or the CLI.
func Scheduled(ctx context.Context) context.Context {
	return context.WithValue(ctx, scheduledKey{}, true)
}

func historyFile(home string) string {
	return filepath.Join(home, filepath.FromSlash(stateDir), "history.json")
}

func loadHistory(home string) ([]History, error) {
	data, err := os.ReadFile(historyFile(home))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rows []History
	err = json.Unmarshal(data, &rows)
	return rows, err
}

// PastRuns reads a page, newest first. An exclusive ID cursor keeps pages
// stable even if a run finishes while the user is reading an older page.
func PastRuns(before uint64, limit int) ([]History, bool, error) {
	home, err := operatorHome()
	if err != nil {
		return nil, false, err
	}
	rows, err := loadHistory(home)
	if err != nil {
		return nil, false, err
	}
	if before > 0 {
		i := slices.IndexFunc(rows, func(row History) bool { return row.ID < before })
		if i < 0 {
			return nil, false, nil
		}
		rows = rows[i:]
	}
	limit = min(max(limit, 1), historyLimit)
	return rows[:min(limit, len(rows))], len(rows) > limit, nil
}

// remember runs under the same cross-process lock as record. Failure to
// write this convenience log must never turn a valid backup into a failure.
func remember(ctx context.Context, home string, kind Kind, address string, start time.Time, state State, err error) {
	row := History{
		Kind: kind, Started: start, Seconds: time.Since(start).Seconds(), Source: "manual",
		Destination: historyDestination(address), Target: addressDigest(HideAddressLogin(address)),
	}
	if ctx.Value(scheduledKey{}) == true {
		row.Source = "scheduled"
	}
	if err != nil {
		row.Problem = problemCategory(err)
	} else {
		row.Snapshot, row.Bytes, row.Files, row.Added = state.Snapshot, state.Bytes, state.Files, state.Added
		row.Harnesses, row.Extra, row.Pushed = state.harnesses, state.extra, state.pushed
		for _, warning := range state.Warnings {
			reason := warningCategory(warning)
			if !slices.Contains(row.Warnings, reason) {
				row.Warnings = append(row.Warnings, reason)
			}
		}
	}
	if err := appendHistory(home, row); err != nil {
		slog.Warn("backup: could not save the run history", "error", err)
	}
}

func appendHistory(home string, row History) error {
	rows, err := loadHistory(home)
	if err != nil {
		return err
	}
	row.ID = 1
	if len(rows) > 0 {
		row.ID = rows[0].ID + 1
	}
	rows = append([]History{row}, rows[:min(len(rows), historyLimit-1)]...)
	raw, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	return writeFileAtomic(historyFile(home), raw)
}

func historyDestination(address string) string {
	dir := strings.TrimPrefix(address, "local:")
	if filepath.IsAbs(dir) || strings.HasPrefix(dir, "~/") {
		return dir
	}
	// Drop userinfo, paths that may be signed, options, queries and fragments.
	// A short fingerprint distinguishes two repositories on the same host.
	service, remote, found := strings.Cut(address, ":")
	if !found {
		return "Remote repository"
	}
	host := ""
	switch service {
	case "sftp":
		endpoint, _, _ := strings.Cut(remote, ":/")
		_, after, hasLogin := strings.Cut(endpoint, "@")
		if hasLogin {
			endpoint = after
		}
		if !strings.ContainsAny(endpoint, "/=?#@ :") {
			host = endpoint
		}
	case "rest", "s3", "sftp+ssh":
		if u, err := url.Parse(remote); err == nil {
			host = u.Host
		}
	case "rclone", "b2", "azure", "gs", "swift":
	default:
		return "Remote repository"
	}
	if host != "" {
		return service + " · " + host
	}
	return service
}

func problemCategory(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "Interrupted before completion."
	case errors.Is(err, context.DeadlineExceeded):
		return "The backup timed out."
	case errors.Is(err, os.ErrPermission):
		return "Permission denied."
	case errors.Is(err, os.ErrNotExist):
		return "A required file or folder was missing."
	case strings.Contains(err.Error(), "could not be read back"):
		return "The saved manifest could not be verified."
	case strings.Contains(err.Error(), "not pushed"):
		return "The local copy was updated, but Git push failed."
	default:
		return "The run failed. See tclaude backup status for the latest error."
	}
}

func warningCategory(w string) string {
	switch {
	case strings.Contains(w, "look like a credential"):
		return "The readable copy may contain credentials."
	case strings.HasPrefix(w, "old backups"):
		return "Old backups could not be removed."
	case strings.Contains(w, "files could not be read"):
		return "Some files could not be read."
	case strings.Contains(w, "links lead to folders"):
		return "Some links point outside the saved folders."
	case strings.Contains(w, "working folders"):
		return "Working folder locations were not recorded."
	case strings.Contains(w, "extra folder"):
		return "An extra folder was unavailable."
	default:
		return "Some items may need attention. See the backup status."
	}
}
