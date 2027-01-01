package harness

import "io"

// AskSpec is a harness-agnostic description of a one-shot "ask" turn — the
// primitive behind `tclaude ask` (project tclaude-ask, JOH-250). Unlike a
// SpawnSpec (which describes a long-lived tmux-pane session), an ask runs a
// single question against the harness as a FOREGROUND child of the caller's
// shell, attached to the caller's terminal, and either streams its answer
// interactively (the agent can ask the human back, do work, etc.) or prints
// a captured answer and exits (`-p`, for `git diff | ai "…"` / `$(ai "…")`).
//
// The conversation is persisted and resumed per (terminal, cwd) so repeated
// questions in the same place continue one thread — so an AskSpec carries
// EITHER a ResumeID (continue) XOR a SessionID (mint a fresh conv with a
// caller-chosen id, the same `--session-id` trick the spawn path uses to
// know the conv-id before launch). Fields left at their zero value are
// omitted, so "unset" reliably means "let the harness use its own default".
type AskSpec struct {
	// ResumeID continues an existing conversation (Claude Code's
	// `--resume <id>`). Mutually exclusive with SessionID.
	ResumeID string
	// SessionID pins the conv-id of a FRESH ask thread (Claude Code's
	// `--session-id <uuid>`), so the caller can record the (terminal,cwd)→
	// conv mapping it just minted. Uses FreshLaunchID. Mutually exclusive
	// with ResumeID.
	SessionID string
	// Model is a validated, normalized model token, or "" to omit the flag
	// (let the harness use the user's configured default). Validate via
	// ModelCatalog.ValidateModel first.
	Model string
	// Effort is a validated, normalized reasoning-effort level, or "" to
	// omit the flag (let the harness use its own default). Validate via
	// ModelCatalog.ValidateEffort first. `tclaude ask` resolves it from
	// the per-call --effort flag, the config ask profile, then the
	// built-in default constant (JOH-253).
	Effort string
	// Print selects non-interactive capture mode (Claude Code's `-p`): the
	// harness prints its answer to stdout and exits, taking no further input.
	// false runs the harness interactively, attached to the caller's TTY.
	Print bool
	// Stream asks a print-mode turn to emit a machine-readable event stream
	// instead of one buffered answer, so a human watching a TTY sees the answer
	// build up live rather than appearing all at once at the end (Claude Code's
	// `--output-format stream-json` buffers nothing; the default `text` format
	// waits for the whole turn). Only meaningful with Print; a streaming Asker
	// (StreamAsker) builds the right flags and provides the StreamFilter that
	// turns that event stream back into clean incremental text. `tclaude ask`
	// sets it only when stdout is a real terminal (a pipe/capture reads the
	// answer whole regardless, so it keeps the simpler buffered path). Harnesses
	// that don't implement StreamAsker ignore it.
	Stream bool
	// LaunchPosture replays the containment-relevant portion of a recorded
	// long-lived launch for a brokered one-shot resume. nil keeps ordinary
	// `tclaude ask` behavior (including its intentionally read-only capture
	// default). A non-nil posture is authoritative: askers must emit its
	// sandbox, approval, and effective sandbox-profile fields instead of
	// inventing a generic capture posture.
	//
	// SpawnSpec is reused deliberately. The stopped-agent resume path and this
	// headless path must not grow parallel representations that silently drop a
	// newly-added sandbox field.
	LaunchPosture *SpawnSpec
	// Ephemeral prevents the one-shot consultation from appending another turn
	// to the resumed conversation. It is a séance lifecycle property, separate
	// from LaunchPosture: the predecessor keeps its recorded authority while
	// remaining retired.
	Ephemeral bool
	// NoTools keeps every tool from the turn, for a text question that nobody
	// watches. Only Vibe's asker honours it: the others are held by a sandbox
	// or read-only tools in LaunchPosture.
	NoTools bool
	// ResumeFile is a copy of the conversation to continue in a FRESH
	// session, for a harness that implements Ephemeral by forking rather than
	// by a no-persistence flag (EphemeralResumer). When set it replaces
	// ResumeID on the command line.
	ResumeFile string
	// Prompt is the question, already assembled by the caller (it folds in
	// any piped stdin payload). The Asker emits it as the harness's single
	// positional prompt argument, shell-quoted, so it is never split into
	// stray flags/words.
	Prompt string
}

// Asker builds the argv that `tclaude ask` execs to put a single question to
// a harness. It is a capability-segregated contract like Spawner: a harness
// that cannot answer ad-hoc questions leaves Harness.Ask nil and callers gate
// on SupportsAsk.
//
// Unlike Spawner.BuildCommand (which returns a `sh -c` STRING for a tmux
// pane), an ask is exec'd directly with no shell, so this returns an ARGV
// ([]string): argv[0] is the binary, the rest are already-separated args.
// That keeps the question safe without shell-quoting — it is one element of
// the slice, never concatenated into a command line.
type Asker interface {
	// BuildAskArgv returns the argv (binary + args) to exec for one ask turn.
	BuildAskArgv(spec AskSpec) []string

	// PreMintsConvID reports whether this harness lets the caller pin a
	// FRESH ask's conv-id up front (Claude Code's `--session-id <uuid>`, fed
	// via AskSpec.SessionID), so `tclaude ask` can record the
	// (terminal,cwd)→conv mapping immediately. Codex generates its conv-id at
	// the first turn and only exposes it afterwards (rollout file / threads
	// store — JOH-205), so it returns false and ignores AskSpec.SessionID; the
	// ask flow then discovers the id post-run from the harness's ConvStore and
	// records the mapping after the fact. See Harness.PreMintsAskConvID.
	PreMintsConvID() bool

	// NoisyCaptureStderr reports whether, in capture/print mode, this harness
	// writes a verbose human transcript to STDERR (session banner, hook
	// lifecycle lines, token counts) separate from the clean answer it writes
	// to stdout. When true, `tclaude ask` hides that stderr by default so a
	// captured answer is just the answer — surfacing it only on `--verbose` or
	// when the run fails (so a real error is never swallowed). Claude Code's
	// `-p` keeps stderr quiet already, so it returns false. Only consulted in
	// print mode; an interactive turn always passes stderr through.
	NoisyCaptureStderr() bool
}

// EphemeralResumer is an optional Asker capability for a harness with no flag
// that keeps a resumed headless turn out of the conversation. It prepares a
// copy of convID for AskSpec.ResumeFile; the harness continues the copy in a
// new session, and cleanup (always safe to call) removes the copy and that
// session. A caller that sets Ephemeral on a resume must use it when the
// Asker implements it: such an Asker refuses an ephemeral resume without one.
type EphemeralResumer interface {
	PrepareEphemeralResume(convID string) (resumeFile string, cleanup func(), err error)
}

// EphemeralSessionRemover is the fresh-turn half of the same gap: a harness
// that persists every headless turn as a conversation, with no flag to stop
// it, removes the one it created under convID (pinned up front through
// AskSpec.SessionID) once an ephemeral one-shot is done.
type EphemeralSessionRemover interface {
	RemoveEphemeralSession(convID string)
}

// DirectAskLauncher can pin the executable and environment of an unconfined
// foreground ask. A sandbox owns its own launch and may never fall back to this.
type DirectAskLauncher interface {
	Asker
	DirectAskLaunch(AskSpec) (binary string, env []string, err error)
}

// AskEnvScrubber is an optional Asker capability: a harness whose containment
// can be silently PROMOTED by an ambient environment variable names that
// variable here, and `tclaude ask` removes it from the child's environment.
//
// It exists because an argv is not the whole launch. `tclaude ask` execs its
// harness with the caller's own environment, so a variable an operator exported
// once — in a shell profile, a CI job, a wrapper script — reaches every ask
// turn, with no trace in the argv the flow built and nothing tclaude decided.
// Copilot's COPILOT_ALLOW_ALL is the concrete case: it is measured to be
// strictly stronger than the `--allow-all-tools` flag it documents, and the
// spawn path already unsets it on every launch for exactly this reason (see
// copilotEnvScrub). Without the same treatment here, a capture that tclaude
// describes as unable to touch the workspace could quietly do so.
//
// The contract is deliberately narrow: names to REMOVE, never values to set.
// Removing is the safe direction — an absent variable cannot be reinterpreted
// by a future widening of a value parse — and it keeps `tclaude ask` from
// inventing a launch posture the harness never contracted. A harness with no
// such variable leaves the interface unimplemented and its ask inherits the
// caller's environment unchanged.
type AskEnvScrubber interface {
	Asker

	// AskEnvScrub returns the environment variable NAMES to drop from the ask
	// child's environment, in both capture and interactive mode.
	AskEnvScrub() []string
}

// StreamAsker is an optional Asker capability: a harness that can emit a
// machine-readable EVENT STREAM in print mode (rather than one buffered answer)
// implements it so `tclaude ask` can render the answer incrementally to a TTY.
// Harnesses whose print mode already streams plain text — or that only buffer —
// leave it unimplemented; callers gate on Harness.SupportsAskStream and fall
// back to the plain buffered path.
//
// The two halves are deliberately coupled in one contract because they must
// agree: BuildAskArgv (given an AskSpec with Stream=true) emits the flags that
// turn on the event stream, and StreamFilter knows how to read exactly that
// stream back. Keeping both behind the harness means the generic ask flow never
// learns a harness's event-stream wire format.
type StreamAsker interface {
	Asker

	// StreamFilter wraps the caller's real stdout w and returns a writer that
	// `tclaude ask` makes the harness process's stdout. As the harness writes
	// its raw event stream into the returned writer, the filter parses it and
	// writes only the assistant's clean, incremental VISIBLE text to w — no
	// JSON, no reasoning/thinking, no tool-use chatter — so a captured answer
	// (`x=$(tclaude ask …)`) would still be just the answer, and a human
	// watching sees it stream.
	//
	// smooth asks the filter to PACE the visible text into a steady, character-
	// by-character "typewriter" (a cosmetic refinement for a human watching a
	// TTY) rather than forwarding each chunk the instant it is parsed. `tclaude
	// ask` resolves it from the --no-smoothing flag / TCLAUDE_ASK_SMOOTH and the
	// built-in default; a filter that doesn't pace may ignore it. Either way the
	// emitted bytes are identical — smooth only changes their timing.
	//
	// status is an optional sink for the live "working…" indicator (see
	// StreamStatus); the filter drives its phase transitions as it parses. nil
	// disables it. The filter calls status only at phase boundaries, never per
	// byte, so a non-TTY caller simply passes nil.
	//
	// The returned writer may also implement AskStreamFlusher; `tclaude ask`
	// calls Flush once after the process exits so the filter can emit any
	// trailing text the stream implied but never streamed as deltas (a final
	// result or an error message) and a terminating newline.
	StreamFilter(w io.Writer, smooth bool, status StreamStatus) io.Writer
}

// StreamStatus is an optional sink for the transient "working…" indicator
// `tclaude ask` shows (on stderr) while a streamed answer is still on its way —
// so a human watching a TTY sees that the harness is alive both during the
// model's initial "thinking" pause and during mid-stream stalls (when the agent
// pauses to run a tool, then continues). The ask layer supplies the concrete
// renderer (a spinner) and owns its lifecycle (create, start, final teardown). A
// nil StreamStatus disables the indicator entirely.
//
// The filter's only job is to announce each visible write; the renderer decides,
// from the timing of those announcements, when to show or hide itself. BeforeOutput
// may be called from the filter's stdout-parsing and pacing goroutines, so an
// implementation must be safe for concurrent use.
type StreamStatus interface {
	// BeforeOutput is called immediately before each visible character is written
	// to the real stdout. The indicator must hide itself (erasing any on-screen
	// frame) synchronously, so it never overlaps the answer, and note the write as
	// activity (its idle timer drives the mid-stream re-show). Cheap and a no-op
	// when already hidden.
	BeforeOutput()
}

// AskStreamFlusher is the optional flush half of a StreamFilter's returned
// writer. `tclaude ask` type-asserts for it and calls Flush exactly once, after
// the harness process exits, regardless of whether the run succeeded — so the
// filter gets a chance to surface a buffered final answer/error and end the
// line cleanly. A filter that needs no end-of-stream work simply omits it.
type AskStreamFlusher interface {
	Flush() error
}
