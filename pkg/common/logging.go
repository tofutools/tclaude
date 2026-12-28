package common

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// OutputLogPath returns the path to the general output log file
// (~/.tclaude/data/output.log — private daemon state).
func OutputLogPath() string {
	return TclaudeStatePath("output.log")
}

// SetupLogging configures slog to write to ~/.tclaude/data/output.log (file
// only, not stderr).
//
// The file is written as JSON lines (one slog.JSONHandler record per
// line) so the dashboard's Logs tab — and any other tooling — can parse
// it structurally (level, time, msg, attrs) instead of scraping text.
// slog's JSON time is fixed-width RFC3339-with-millis. A `grep msg`
// against the file still works: the message text is a plain JSON string
// value on each line.
func SetupLogging(level slog.Level) {
	rw := fileWriter()
	if rw == nil {
		// File logging unavailable (e.g. no home directory). Leave any
		// existing slog handler in place rather than blanking it.
		return
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(rw, &slog.HandlerOptions{Level: level})))
}

// activeLogRotator is the one RotatingWriter behind tclaude's log file —
// opened lazily by the first fileWriter call and reused by every later
// one. agentd fetches it via ActiveLogRotator to drive size-based
// rotation of ~/.tclaude/output.log.
//
// SetupLogging runs more than once per process (main.go, then cobra's
// PersistentPreRun with the configured level). Reusing one writer keeps
// a single log fd for the process lifetime — not one leaked per call —
// and keeps this var pointing at that single live writer, never a
// stale one (it is set once, nil→writer, and never overwritten).
//
// It is written only during logging setup at process startup, on the
// main goroutine before any concurrency starts, so no lock is needed.
var activeLogRotator *RotatingWriter

// ActiveLogRotator returns the RotatingWriter behind tclaude's log file,
// or nil if file logging could not be set up (e.g. no home directory).
// agentd uses it to size-rotate ~/.tclaude/output.log.
func ActiveLogRotator() *RotatingWriter {
	return activeLogRotator
}

// fileWriter returns the RotatingWriter to log through, opening it on
// the first call and reusing it on every later one. It returns nil when
// the log path cannot be resolved or the file cannot be opened — in
// which case activeLogRotator is left untouched (nil on a first-call
// failure; an already-open writer is never discarded).
func fileWriter() *RotatingWriter {
	if activeLogRotator != nil {
		return activeLogRotator
	}
	logPath := OutputLogPath()
	if logPath == "" {
		return nil
	}
	// Self-heal the api/data split in the log-open path: every tclaude
	// invocation opens this log, so — like the DB — relocate a pre-split
	// ~/.tclaude/output.log into ~/.tclaude/data BEFORE opening the new path,
	// or the first post-upgrade command would create a fresh log there and
	// strand the old one (still readable outside the denied data/ subtree).
	relocateLegacyOutputLog(logPath)
	rw, err := OpenRotatingWriter(logPath)
	if err != nil {
		return nil
	}
	activeLogRotator = rw
	return rw
}

// relocateLegacyOutputLog moves a pre-split ~/.tclaude/output.log to newPath
// (~/.tclaude/data/output.log) when the new path does not yet exist. Best
// effort and idempotent: any error (or an already-present new log, or a missing
// old one) leaves OpenRotatingWriter to create/append at the new path.
func relocateLegacyOutputLog(newPath string) {
	root := TclaudeDir()
	if root == "" {
		return
	}
	oldPath := filepath.Join(root, "output.log")
	if oldPath == newPath {
		return
	}
	if _, err := os.Stat(newPath); err == nil {
		return // new log already exists
	}
	if _, err := os.Stat(oldPath); err != nil {
		return // no legacy log to move
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0o700); err != nil {
		return
	}
	_ = os.Rename(oldPath, newPath)
}

// ParseLogLevel parses a string log level into a slog.Level.
func ParseLogLevel(level string) slog.Level {
	switch strings.ToLower(level) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
