// Package paneinput owns contention-safe programmatic input into harness panes.
//
// Agentd is not the only process that may need to type into a managed pane:
// hook callbacks and the legacy task runner are separate tclaude subprocesses.
// An in-process mutex therefore cannot prevent their multi-command tmux input
// sequences from interleaving. This package adds a per-pane advisory file lock
// around the shared text/paste + submit sequence. Advisory locks are released
// by the OS if a writer exits, so a crashed helper cannot poison a pane until
// the tmux server restarts.
package paneinput

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/gofrs/flock"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	tclcommon "github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/federation/terminal"
)

// Runner executes one tmux command (without the leading tmux binary/socket
// arguments). Agentd supplies its timeout-bounded runner; other processes use
// DefaultRunner.
type Runner func(args ...string) error

// GuardedNotice binds a message to the current session inside the lock.
type GuardedNotice struct {
	ConvID  string
	Capture func() harness.NoticePane
}

// Options selects the command boundary and timing policy for one injection.
// Zero values use the production defaults.
type Options struct {
	Notice     *GuardedNotice
	noticeText string
	// AnswerHumanInput is reserved for an explicit operator-authorized dialog
	// answer (agentd auto-permit). Lifecycle/message injection never sets it.
	AnswerHumanInput bool
	// CapturePane optionally checks a known modal UI before an async hook lands.
	CapturePane    func(target string) (string, error)
	Run            Runner
	SettleDelay    time.Duration
	SettleDelaySet bool
	LockTimeout    time.Duration
	LockRetry      time.Duration
	// ForceBracketedPaste keeps even single-line text in one terminal paste
	// event. This is useful when the foreground application must distinguish
	// programmatic injection from ordinary key presses.
	ForceBracketedPaste bool
	// PrefixKeys are tmux key names sent, in order, before the text — each
	// as its own send-keys, with one settle gap after the last. They exist
	// for a foreground application that must be moved into a state where it
	// accepts the text at all (Copilot's soft exit sends C-c first, because
	// its TUI silently discards a slash command typed mid-turn). Empty for
	// every ordinary injection.
	PrefixKeys []string

	// LockID overrides the serialization identity the advisory file lock is
	// keyed on (the send target still routes the tmux commands). A caller
	// that types into an exact pane ID but knows the pane's session must pass
	// the session-shaped target here: pane-ID and session spellings of the
	// same pane otherwise hash to different lock files, so the two input
	// streams would not single-file. Empty = derive from the send target.
	LockID string
}

var ErrLockTimeout = errors.New("pane input lock timeout")

const (
	defaultSettleDelay = 500 * time.Millisecond
	defaultLockTimeout = time.Minute
	defaultLockRetry   = 10 * time.Millisecond
)

var pasteBufferSequence atomic.Uint64

// DefaultRunner executes against tclaude's tmux server.
func DefaultRunner(args ...string) error {
	return clcommon.TmuxRun(args...)
}

func (o Options) resolved() Options {
	if o.Run == nil {
		o.Run = DefaultRunner
	}
	if !o.SettleDelaySet {
		o.SettleDelay = defaultSettleDelay
	} else if o.SettleDelay < 0 {
		o.SettleDelay = 0
	}
	if o.LockTimeout <= 0 {
		o.LockTimeout = defaultLockTimeout
	}
	if o.LockRetry <= 0 {
		o.LockRetry = defaultLockRetry
	}
	return o
}

// WithLock single-files fn with every cooperating tclaude process targeting
// the same pane. fn receives the exact-match tmux pane target.
func WithLock(tmuxTarget string, opts Options, fn func(run Runner, exactTarget string) error) error {
	opts = opts.resolved()
	exactTarget := ExactInputTarget(tmuxTarget)
	lockTarget := exactTarget
	if opts.LockID != "" {
		lockTarget = ExactInputTarget(opts.LockID)
	}
	lockPath, err := paneLockPath(lockTarget)
	if err != nil {
		return err
	}
	fileLock := flock.New(lockPath)
	ctx, cancel := context.WithTimeout(context.Background(), opts.LockTimeout)
	defer cancel()
	locked, err := fileLock.TryLockContext(ctx, opts.LockRetry)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w after %s", ErrLockTimeout, opts.LockTimeout)
		}
		return fmt.Errorf("acquire pane input lock: %w", err)
	}
	if !locked {
		return fmt.Errorf("%w after %s", ErrLockTimeout, opts.LockTimeout)
	}
	defer func() { _ = fileLock.Unlock() }()
	run := func(args ...string) error {
		if len(args) > 0 && (args[0] == "send-keys" || args[0] == "paste-buffer") && !opts.AnswerHumanInput && !cancelOnlyKeys(args) {
			var draft string
			if opts.Notice != nil && args[0] == "send-keys" {
				if len(args) != 4 || args[3] != "Enter" || opts.noticeText == "" {
					return ErrAwaitingHumanInput
				}
				draft = opts.noticeText
			}
			// An editor can take more than one redraw to process a paste.
			// Recheck the whole guard under the same lock. Never retry
			// send-keys itself or submit an old draft on a later flush.
			err := checkInput(lockTarget, opts.Notice, draft)
			if draft != "" {
				deadline := time.Now().Add(3 * time.Second)
				for errors.Is(err, ErrAwaitingHumanInput) && time.Now().Before(deadline) {
					time.Sleep(100 * time.Millisecond)
					err = checkInput(lockTarget, opts.Notice, draft)
				}
			}
			if err != nil {
				return err
			}
			if opts.CapturePane != nil {
				screen, err := opts.CapturePane(exactTarget)
				if err != nil {
					return fmt.Errorf("check pane input: %w", err)
				}
				if ScreenAwaitsHumanInput(screen) {
					return ErrAwaitingHumanInput
				}
			}
		}
		return opts.Run(args...)
	}
	return fn(run, exactTarget)
}

// A signal-only cancellation cannot accept a dialog's default selection.
// Keep stop/interrupt usable while human input is pending; text and Enter
// always pass the shared guard, including after a soft-exit prefix.
func cancelOnlyKeys(args []string) bool {
	if len(args) < 4 || args[0] != "send-keys" || args[1] != "-t" {
		return false
	}
	for _, key := range args[3:] {
		if key != "C-c" && key != "Escape" {
			return false
		}
	}
	return true
}

// ExactInputTarget canonicalizes an input target to its exact form: tmux
// pane IDs are already exact targets and pass through (prefixing one with
// the session-name exact marker produces the invalid target "=%N" in real
// tmux), while session-shaped targets get the marker to avoid tmux's
// unique-prefix fallback onto a namesake session. Exported so in-process
// serialization (agentd's pane-inject mutexes) can key on the very same
// canonical identity as this package's cross-process advisory file lock.
func ExactInputTarget(tmuxTarget string) string {
	target := strings.TrimPrefix(tmuxTarget, "=")
	if strings.HasPrefix(target, "%") {
		return target
	}
	return clcommon.ExactTarget(target)
}

// bufferPartBytes keeps a set-buffer command below the 16 KiB that a tmux client may send.
const bufferPartBytes = 8 * 1024

// bufferParts cuts text for the paste buffer, never inside a character.
func bufferParts(text string) []string {
	var parts []string
	for len(text) > bufferPartBytes {
		cut := bufferPartBytes
		for cut > bufferPartBytes-utf8.UTFMax && !utf8.RuneStart(text[cut]) {
			cut--
		}
		parts = append(parts, text[:cut])
		text = text[cut:]
	}
	return append(parts, text)
}

// InjectTextAndSubmit delivers one complete prompt turn. Multiline/tabbed
// content (or any content with ForceBracketedPaste) uses tmux bracketed paste
// so its bytes remain one input submission; other single-line content uses the
// smaller send-keys path. The two settled Enter presses preserve the
// long-standing paste-coalescing workaround.
func InjectTextAndSubmit(tmuxTarget, text string, opts Options) error {
	opts = opts.resolved()
	if opts.Notice != nil {
		opts.noticeText = text
		opts.ForceBracketedPaste = true
	}
	return WithLock(tmuxTarget, opts, func(run Runner, target string) error {
		if len(opts.PrefixKeys) > 0 {
			for _, key := range opts.PrefixKeys {
				if err := run("send-keys", "-t", target, key); err != nil {
					return fmt.Errorf("send-keys prefix %q: %w", key, err)
				}
			}
			// The same settle the text/Enter split uses: the application has
			// to process the cancel and redraw before the text arrives, or
			// the text lands in the state the prefix was there to leave.
			time.Sleep(opts.SettleDelay)
		}
		if opts.ForceBracketedPaste || strings.ContainsAny(text, "\n\t") {
			buffer := fmt.Sprintf("tclaude-inject-%d-%d", os.Getpid(), pasteBufferSequence.Add(1))
			for i, part := range bufferParts(text) {
				args := []string{"set-buffer", "-b", buffer, "--", terminal.TmuxLiteralArg(part)}
				if i > 0 {
					args = []string{"set-buffer", "-a", "-b", buffer, "--", terminal.TmuxLiteralArg(part)}
				}
				if err := run(args...); err != nil {
					if i > 0 {
						_ = run("delete-buffer", "-b", buffer)
					}
					return fmt.Errorf("set-buffer text: %w", err)
				}
			}
			if err := run("paste-buffer", "-d", "-p", "-r", "-b", buffer, "-t", target); err != nil {
				_ = run("delete-buffer", "-b", buffer)
				return fmt.Errorf("paste-buffer text: %w", err)
			}
		} else if err := run("send-keys", "-l", "-t", target, terminal.TmuxLiteralArg(text)); err != nil {
			return fmt.Errorf("send-keys text: %w", err)
		}
		time.Sleep(opts.SettleDelay)
		if err := run("send-keys", "-t", target, "Enter"); err != nil {
			return fmt.Errorf("send-keys submit: %w", err)
		}
		if opts.Notice != nil {
			return nil
		}
		time.Sleep(opts.SettleDelay)
		// The first Enter already submitted. A dialog raised by that turn
		// suppresses this workaround Enter, but must not cause full-text retry.
		_ = run("send-keys", "-t", target, "Enter")
		return nil
	})
}

// SendKeys serializes a single non-text tmux key operation (for example the
// Enter that accepts a plan dialog) with message and lifecycle input streams.
func SendKeys(tmuxTarget string, opts Options, keys ...string) error {
	return WithLock(tmuxTarget, opts, func(run Runner, target string) error {
		args := []string{"send-keys", "-t", target}
		args = append(args, keys...)
		return run(args...)
	})
}

func paneLockPath(tmuxTarget string) (string, error) {
	dataDir := tclcommon.TclaudeDataDir()
	if dataDir == "" {
		return "", errors.New("resolve tclaude data directory for pane input lock")
	}
	dir := filepath.Join(dataDir, "pane-input-locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create pane input lock directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("inspect pane input lock directory: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("pane input lock path is not a directory: %s", dir)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() {
		return "", fmt.Errorf("pane input lock directory is not owned by uid %d: %s", os.Getuid(), dir)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("secure pane input lock directory: %w", err)
	}
	sum := sha256.Sum256([]byte(tmuxTarget))
	return filepath.Join(dir, fmt.Sprintf("%x.lock", sum[:16])), nil
}
