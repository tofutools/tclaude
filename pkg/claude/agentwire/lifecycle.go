package agentwire

import (
	"strings"
)

// MaxInitialMessageBytes caps a spawn task-brief (`--initial-message`).
// The brief is delivered to the new agent's inbox as a SQLite
// agent_messages row — not typed into a tmux pane — so it carries none
// of the follow-up's tmux-invocation constraints (see paneinput.ValidFollowUp,
// capped far lower for that reason) and can comfortably hold a detailed
// multi-paragraph brief. Both the client-side validator here and the
// daemon-side one (agentd/handlers.go) share this constant so their
// caps stay identical.
const MaxInitialMessageBytes = 16384

// MaxSpawnNameLen caps an agent's spawn name. It matches the rename
// title's 64-char display cap (a spawn name becomes the conversation
// title via the post-spawn /rename injection), so a name that clears
// this also clears the daemon's downstream isValidRenameTitle gate.
const MaxSpawnNameLen = 64

// IsValidSpawnName is the one spawn-name gate, used by this CLI and by the
// daemon (agentd), and mirrored by the dashboard's SPAWN_NAME_VALID; all three
// are pinned to agentd/jstest/spawn-name-fixture.json. It enforces the agent-name charset
// at the spawn boundary: ASCII letters, digits, '_' and '-' only — no spaces,
// punctuation, or unicode — and at most MaxSpawnNameLen bytes. An empty name
// is valid (the name is optional; the agent gets an auto-generated label).
// This is intentionally stricter than the rename-title gate: a spawn name
// doubles as a git worktree branch name (the dashboard's name→branch sync), so
// it must be a safe branch token, and the strict set is a clean subset of the
// rename charset so a non-empty validated name always clears the downstream
// /rename gate.
func IsValidSpawnName(name string) bool {
	if len(name) > MaxSpawnNameLen {
		return false
	}
	for _, r := range name {
		if !isSpawnNameRune(r) {
			return false
		}
	}
	return true
}

// isSpawnNameRune reports whether r is in the spawn-name charset: ASCII
// letters, digits, '-' and '_'. Factored out so IsValidSpawnName (the
// accept set) and NormalizeSpawnName (the coerce set) read off ONE
// definition and can't drift.
func isSpawnNameRune(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z':
	case r >= 'A' && r <= 'Z':
	case r >= '0' && r <= '9':
	case r == '-' || r == '_':
	default:
		return false
	}
	return true
}

// NormalizeSpawnName coerces an arbitrary string into a valid spawn name —
// the safe [A-Za-z0-9_-] branch-token charset IsValidSpawnName accepts —
// so any name a human types "just works" instead of being rejected. It is
// the opt-out-able auto-normalization the spawn surfaces (the dashboard
// modal, `tclaude agent spawn`, the daemon's spawn boundary) apply when
// config's agent.spawn_name_normalize is on (the default).
//
// Every maximal run of disallowed characters (spaces, punctuation, unicode,
// control chars) collapses to a single '-', and leading/trailing '-'
// introduced this way are trimmed — so "code reviewer!" → "code-reviewer"
// and "[café]" → "caf". The result is then capped at MaxSpawnNameLen (it is
// all ASCII, so bytes == runes), re-trimming a trailing '-' a mid-run cut
// may leave.
//
// It is idempotent: normalizing its own output returns it unchanged, and
// the output always satisfies IsValidSpawnName, so a caller can
// normalize-then-spawn with no second rejection. An all-disallowed input
// (e.g. "🎉") normalizes to "" — still valid, since an empty spawn name is
// the "just give me an auto-labelled agent" case.
func NormalizeSpawnName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	prevSep := false
	for _, r := range name {
		if isSpawnNameRune(r) {
			b.WriteRune(r)
			prevSep = false
		} else if !prevSep {
			// Collapse a run of disallowed chars into one separator.
			b.WriteByte('-')
			prevSep = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > MaxSpawnNameLen {
		out = strings.TrimRight(out[:MaxSpawnNameLen], "-")
	}
	return out
}

// RelaunchFallbackNote ends the warning of a relaunch that fell back to its
// stored sandbox policy. The CLI and the dashboard's message after a wake or a
// restart (relaunch-notes.js) match on it to tell that warning from standing
// notices.
const RelaunchFallbackNote = "relaunched under the sandbox policy stored at its last launch"
