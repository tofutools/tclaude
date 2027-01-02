// Package harness defines the seam that lets tclaude drive more than one
// coding harness. Claude Code (CC) is the harness today; OpenAI Codex CLI
// is next (project tclaude-harness-independence, JOH-149…163).
//
// The seam is deliberately NOT one monolithic `Harness` interface. The
// same feature is distributed differently across each harness's
// components — e.g. a session rename is one logical contract, but CC
// implements it by injecting `/rename` (which writes a `customTitle` turn
// to the conversation `.jsonl`) while Codex implements it against its own
// title store. So we model focused, capability-segregated contracts
// (spawn a session, validate a model, name the lifecycle slash commands)
// and let each harness satisfy each one however its storage/command model
// dictates. A small Harness descriptor composes the pieces and exposes
// capability flags for features a harness lacks.
//
// PR scope (JOH-150, first slice): the descriptor + registry, the
// Spawner, ModelCatalog and Lifecycle contracts, and the `claude`
// implementation registered as the default. The spawn path
// (`tclaude session new`) is routed through Spawner + ModelCatalog here.
// The remaining contracts named in the design doc — ConvStore (assemble a
// SessionEntry from the harness's full storage model), HookInstaller,
// HookEventMap and StatuslineInstaller — are deliberately deferred to
// follow-up slices so this PR stays a clean, reviewable, zero-behavior-
// change refactor of the CC spawn path. The Lifecycle tokens are defined
// and tested here but their slash-injection call sites in agentd are
// rewired in a separate PR (it touches the send-keys injection sink and
// gets its own cold review).
package harness

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
)

// DefaultName is the harness tclaude assumes when none is recorded. It
// matches the `harness TEXT NOT NULL DEFAULT 'claude'` column default so
// every existing session/conv row keeps resolving to Claude Code.
const DefaultName = "claude"

// OneShotReplayStrategy describes how a harness can replay a recorded
// long-lived launch posture for a brokered, headless one-shot turn. Zero is
// deliberately unsupported so a newly registered harness fails closed until
// its replay semantics have been reviewed.
type OneShotReplayStrategy uint8

const (
	OneShotReplayUnsupported OneShotReplayStrategy = iota
	// OneShotReplayDirect means the Asker can render every recorded posture
	// field itself (Claude Code's settings and permission-mode arguments).
	OneShotReplayDirect
	// OneShotReplayCodex means the Asker renders Codex's native posture, while
	// agentd must materialize and pin a split-home managed profile when the
	// recorded sandbox mode requests one.
	OneShotReplayCodex
	// OneShotReplayTclaudeLayer means the Asker renders the harness's native
	// posture (Gemini CLI's sandbox-mode environment and approval flag), and a
	// generation recorded under tclaude's built-in sandbox is replayed inside
	// that same sandbox: its native mode alone (`off`) is no containment.
	OneShotReplayTclaudeLayer
)

// NoticePane is an unjoined snapshot of the visible terminal and its
// zero-based cursor. A nil or unavailable cursor is never ready.
type NoticePane struct {
	Lines          []string
	X, Y           int
	SessionCreated int64 // tmux session creation, Unix seconds
}

// Harness is a descriptor composing the segregated per-harness contracts
// plus capability flags. A nil sub-contract means "this harness does not
// provide that capability"; the Supports* helpers fold those into simple
// booleans for callers that gate behavior on a capability.
type Harness struct {
	// ModelProxyProtocol declares an explicitly supported model gateway contract.
	ModelProxyProtocol string
	// Experimental marks a registered harness whose tclaude support is still
	// incomplete. It resolves for existing conversations, but cannot be
	// spawned, and spawn surfaces leave it out of their default lists, until
	// the operator opts in. See ExperimentalHarnessEnabled.
	Experimental bool
	// Name is the stable identifier persisted in the DB `harness` column
	// and accepted by `--harness`. Lower-case, no spaces (e.g. "claude").
	Name string
	// DisplayName is the human-facing label (e.g. "Claude Code").
	DisplayName string
	// AvailabilityCredentialEnv lists ambient credential variables whose
	// presence is a cheap diagnostic. Absence cannot rule out native login.
	AvailabilityCredentialEnv []string
	// UsableWithoutCredentials identifies credential-free harnesses.
	UsableWithoutCredentials bool
	// RuntimeProcessNames lists further names the running harness has in the
	// process table when that differs from Spawn.Binary(): Vibe's `vibe` is a
	// launcher that execs a native `vibe-rs`. SpawnBinaries includes them so
	// the process-tree walks recognise the harness ancestor.
	RuntimeProcessNames []string
	// ResumeKeepsModel marks a harness whose resume ignores a model or effort
	// flag: the session keeps what it was saved with (Vibe applies --model
	// and --thinking to new sessions only). A same-harness morph that changes
	// either is refused, since the relaunch would disagree with the record.
	ResumeKeepsModel bool

	// Spawn builds the in-tmux launch command + resume form.
	Spawn Spawner
	// Ask builds the argv for a one-shot `tclaude ask` turn (a foreground,
	// terminal-attached question/answer against a resumable per-(terminal,cwd)
	// thread). nil = this harness can't answer ad-hoc questions yet; callers
	// gate on SupportsAsk and degrade with a clear message. See JOH-250.
	Ask Asker
	// OneShotReplay declares whether and how Ask can reproduce a recorded
	// session launch posture. It is separate from SupportsAsk: OpenCode can
	// answer an ordinary ad-hoc question, but cannot yet reproduce its
	// daemon-managed server permission posture for a séance.
	OneShotReplay OneShotReplayStrategy
	// Models validates/normalizes model + effort for this harness.
	Models ModelCatalog
	// ModelTransport resolves the minimum network destinations required by a
	// concrete launch after harness/model/provider selection. Filtered network
	// preflight never invents a bypass: a nil or unresolved contract is a loud
	// refusal once filtered enforcement is activated.
	ModelTransport ModelTransportResolver
	// Life names the lifecycle slash commands this harness understands
	// (or reports them unsupported). Every slash injection must be gated
	// on these so no pane is typed a command it can't parse.
	Life Lifecycle
	// Convs assembles conversation metadata from the harness's storage
	// model (list / resolve / read title). Read-only for now; the write
	// counterpart (SetTitle) rides the Lifecycle/send-keys PR.
	Convs ConvStore
	// History installs a reviewed portable transcript for native resume.
	History HistoryTransfer
	// Transcript converts History's wire format to and from the neutral
	// transcript for cross-harness morph. nil = no translation support.
	Transcript TranscriptCodec
	// AmbiguousCompactionHooks marks a harness whose in-harness subagents
	// fire compaction hooks indistinguishable from the main thread's. Claude
	// Code's subagent compaction fires PreCompact, SessionStart(compact) and
	// PostCompact with the main session_id and no agent_id (observed on
	// 2.1.314), but writes its compact_boundary to its own
	// subagents/agent-<id>.jsonl; only a main-thread compaction appends one to
	// the main transcript, just after those hooks return. Which it was is
	// proved afterwards from the boundary the transcript follower records
	// (db.ConvTranscriptFacts), never by a hook reading the transcript.
	// false = the hooks attribute themselves.
	AmbiguousCompactionHooks bool
	// Hooks installs/checks/repairs the tclaude callback in the harness's
	// config target (+ any trust step). nil = this build can't install
	// hooks for the harness; `tclaude setup` skips it with a message.
	Hooks HookInstaller
	// StatusExtension materializes a per-launch status bridge that the
	// harness loads itself (pi's extension), returning its path for
	// SpawnSpec.StatusExtensionPath. It is the alternative to Hooks for a
	// harness with no hook configuration; nil means none.
	StatusExtension func() (string, error)
	// OwnUploadDir gives each session a folder of its own for the files that
	// are pasted into its terminal, and names it to the CLI at launch
	// (SpawnSpec.UploadDir): pi attaches the pictures in it, and Gemini reads
	// them without asking. Any other harness outside tclaude's sandbox shares
	// one folder.
	OwnUploadDir bool
	// ConfinedApprovals lists the approval postures that may launch only
	// inside tclaude's own sandbox, because they run commands unattended
	// and the harness has no sandbox of its own (pi's auto). Outside it, a
	// fresh launch needs the human's explicit allow-unenforced decision.
	ConfinedApprovals []string
	// CheckVersion refuses a launch binary older than the version the
	// harness's contracts were verified against. nil means no gate.
	CheckVersion func(binary string) error
	// PinCheckedExecutable runs the exact path that passed CheckVersion,
	// even if a pre-launch script changes PATH.
	PinCheckedExecutable bool
	// FreshPromptOnly means a resumed CLI may leave --prompt in the composer.
	FreshPromptOnly bool
	// Sandbox names the launch-time harness-builtin sandbox modes this harness accepts
	// (Codex's --sandbox) and its secure default. nil for harnesses whose
	// sandbox is configured out of band (Claude Code → settings.json), in
	// which case the spawn path passes no sandbox flag and rejects an
	// explicit mode. See JOH-192.
	Sandbox SandboxCatalog
	// TclaudeLayerMode is the harness-native launch posture used when
	// tclaude-layer is the single OS wall. Keeping this on the descriptor makes
	// the mapping a capability contract shared by spawn and resume instead of
	// duplicated harness-name switches.
	TclaudeLayerMode string
	// BuiltinOSSandbox reports that the harness really owns an OS-enforced
	// sandbox behind its Sandbox catalog. It is deliberately separate from
	// Sandbox itself: OpenCode has a useful access-control/tclaude-layer/off
	// mode catalog, but its built-in access control is only a command filter,
	// not confinement. Claude Code (SRT) and Codex (native --sandbox) set this.
	BuiltinOSSandbox bool
	// BuiltinOSSandboxAbsenceReason is the harness-specific sentence a
	// harness-builtin refusal states, for a harness that ships SOMETHING
	// sandbox-shaped which nonetheless does not meet this contract. It exists
	// because "no built-in OS sandbox" alone is misleading in exactly those
	// cases: OpenCode's access control is a command filter, and Copilot CLI has
	// a real OS sandbox that covers only part of the agent's action surface. An
	// operator who can see the feature in their harness needs to read WHICH
	// property is missing, not a flat denial they will assume is a bug.
	//
	// Empty for a harness with nothing of the kind (the refusal then states the
	// plain absence) and ignored entirely when BuiltinOSSandbox is true.
	BuiltinOSSandboxAbsenceReason string
	// Approval names the launch-time approval policies this harness accepts
	// (Codex's --ask-for-approval) and its non-escalating default. nil for
	// harnesses whose approval handling is configured out of band (Claude
	// Code → settings.json), in which case the spawn path passes no approval
	// flag and rejects an explicit policy. The default exists so a daemon-
	// spawned (unattended) pane can't deadlock on an approval prompt no human
	// can answer — see JOH-200.
	Approval ApprovalCatalog
	// AskTimeout names the per-session AskUserQuestion idle-timeout override
	// this harness accepts (Claude Code's `askUserQuestionTimeout` settings.json
	// key, delivered via `--settings`) and its default. nil for harnesses with
	// no AskUserQuestion dialog (Codex), in which case the spawn path passes no
	// timeout and rejects an explicit value. Enabling auto-continue is an
	// explicit per-agent / per-profile opt-in — the default (inherit) adds no
	// override, so an un-chosen spawn keeps the operator's settings.json value.
	AskTimeout AskTimeoutCatalog
	// ToolGovernance names the uniform allow/ask/deny action applied to a
	// harness-defined built-in tool group. OpenCode supplies this catalog for
	// bash/glob/grep/lsp/skill; Claude Code and Codex leave it nil.
	ToolGovernance ToolGovernanceCatalog
	// HostControlSandbox is the optional harness-native launch preparation that
	// keeps an agent from reaching tclaude's host control plane. nil means the
	// harness has no reviewed implementation; callers preserve its launch
	// posture rather than inferring support from the harness name.
	HostControlSandbox HostControlSandboxContract

	// TmuxScrollback marks a harness that relies on tmux for scroll-back
	// history rather than rendering its own. The spawn path turns tmux mouse
	// mode on for *that session only* so the wheel scrolls the pane's
	// copy-mode buffer (see WantsTmuxScrollback + session.ConfigureTmuxScrollback).
	//
	// Claude Code leaves this false: it is a full-screen TUI that owns its
	// offscreen rendering and mouse-wheel handling, so tmux mouse mode would
	// fight it. Codex CLI sets it true — its TUI scrolls through the terminal,
	// which without mouse mode means the wheel does nothing in a tmux pane.
	// See JOH-213.
	TmuxScrollback bool

	// LaunchEnrollment marks a harness whose conv-id can be known before its
	// pane starts. Claude Code accepts a caller-preset UUID
	// (SpawnSpec.SessionID → `claude --session-id`); a server-authoritative
	// harness can instead mint the id through its managed API and pass that id
	// to the attach client. The daemon may therefore enroll group membership
	// and the inbox briefing before the fork. Claude carries rename + welcome
	// as launch args; OpenCode applies the title at POST /session and submits
	// the welcome through prompt_async. Codex leaves this false because its id
	// only appears after the first turn.
	LaunchEnrollment bool
	// PresetSessionID declares whether, and in which shape, `session new
	// --session-id` may pin the conversation id before the pane starts. The
	// zero value refuses an explicit id. See PresetSessionIDKind.
	PresetSessionID PresetSessionIDKind
	// MintFreshSessionID marks a harness for which `session new` mints a UUID
	// for a fresh launch that was not handed one, so even a plain interactive
	// session is known by its conversation id before any hook fires. Gemini
	// CLI sets it: nothing else would report the id it mints for itself.
	// Supported for plain and prefixed UUIDs.
	MintFreshSessionID bool
	// ResumeFullIDWithoutStore marks a harness that can resume from a full
	// conversation UUID plus the launch cwd alone, without its ConvStore
	// resolving the id first. Managed relaunches always carry both, and must
	// not depend on tclaude's reading of a store that cannot yet see a
	// conversation whose first turn never landed. The store is still consulted
	// first when there is one. Gemini CLI sets it.
	ResumeFullIDWithoutStore bool
	// ResumeTiedToFolder marks a harness that goes on with a conversation only in the
	// folder it began in: Gemini CLI looks for it there, and pi works there wherever
	// the pane is.
	ResumeTiedToFolder bool
	// ResumeInNewDirectory preserves conversation identity after an explicit folder edit.
	ResumeInNewDirectory bool
	// CommandInput marks a pseudo-harness whose InitialPrompt is executable
	// command text rather than a conversational turn. Callers must never send
	// inbox nudges or lifecycle handoff prose into such a pane.
	CommandInput bool
	// ForwardTerminalInterruptsInSandbox marks a harness whose pane ^C and ^\
	// must reach the command it runs when tclaude's Linux sandbox wraps it.
	// That sandbox gives the harness its own session, so a terminal ^C in
	// cooked mode signals only the wrappers, which drop it (a TUI harness owns
	// the keystroke and would otherwise be killed mid-shutdown by tclaude's own
	// soft exit). With this set, the relay forwards it to the sandbox's process
	// group instead. Only the shell sets it: a one-shot command shell has no
	// TUI of its own to read the keystroke. Never set it for a TUI harness;
	// that brings back the killed-mid-SessionEnd bug.
	ForwardTerminalInterruptsInSandbox bool

	// SeedsFirstTurn marks a harness that needs a positional first-turn prompt
	// at launch to materialise its conversation id / on-disk history: Codex
	// generates the id at launch but only persists+exposes it (rollout file,
	// threads row, hooks) once a turn actually runs (JOH-205), and an unattended
	// pane has no human to type that first message. The daemon spawn path always
	// supplies such a harness a launch prompt — and, rather than an inert
	// placeholder, that prompt IS the [system: ...] welcome (so the seed doubles
	// as the greeting; a short briefing rides in inline, matching the Claude
	// Code launch prompt). Claude Code reports its id at launch via the
	// SessionStart hook and needs no seed, so it leaves this false. Distinct
	// from LaunchEnrollment: that is "id can be PRESET" (Claude Code); this is
	// "id only appears after a seeded first turn" (Codex) — the two are mutually
	// exclusive in practice.
	SeedsFirstTurn bool

	// SessionStartAfterPrompt marks a harness that announces a session AFTER
	// the first prompt of that session rather than before it.
	//
	// Every harness tclaude supported before GitHub Copilot CLI fires
	// SessionStart first, which is why the status machine could treat it as
	// "nothing is running yet" and settle the session to idle. Copilot's
	// recorded event order is UserPromptSubmit, UserPromptTransformed,
	// SessionStart, ..., so the same reset would blank a turn that had just
	// started. The hook path consults this instead of switching on a harness
	// name; see session.lateSessionStart.
	SessionStartAfterPrompt bool

	// SessionEndBestEffort marks a harness whose SessionEnd hook is NOT proof
	// that the process is going away.
	//
	// tclaude's receiver otherwise treats SessionEnd as an exit: it settles the
	// ledgers, writes an exit observation and raises an "Exited" notification.
	// That is right for Claude Code, whose SessionEnd is process-scoped. GitHub
	// Copilot CLI has only ever been observed firing it on a clean run, it
	// cannot fire on a SIGKILL, and it is at-least-once rather than
	// exactly-once — a hook that steers the agent into forced continuation
	// makes it repeat within a single prompt. Declaring a live pane dead is a
	// far worse failure than being slow to notice a real exit, so a harness in
	// that position sets this and exit detection stays with the reaper's
	// tmux/PID liveness.
	//
	// Deliberately phrased as an opt-OUT: every harness that predates it keeps
	// its exact behavior, and an unknown or legacy harness row does too.
	SessionEndBestEffort bool

	// ServerAuthoritative marks a harness whose conversation lives in a
	// daemon-owned side server rather than in the pane process. The pane is
	// only an attach client. agentd must start/authenticate that server,
	// pre-mint the conversation through its API, supervise it independently,
	// and reap it when the pane dies. OpenCode is the first such harness.
	//
	// This is deliberately additive: existing pane-authoritative harnesses
	// leave it false and retain their exact liveness behavior.
	ServerAuthoritative bool

	// ApprovalsReviewer marks a harness exposing the experimental `--auto-review`
	// opt-in — a routable guardian that auto-decides approval *prompts* in the
	// human's place: Codex's `approvals_reviewer=auto_review`. It is a DISTINCT
	// axis from Approval: a harness can have a launch approval/permission catalog
	// yet no such `--auto-review`-style toggle. Claude Code is exactly that case
	// — its `auto` permission mode IS a supervisor model that approves/blocks
	// actions, but that lives inside the permission catalog (selected via
	// --permission-mode), not as a separate routable `--auto-review` flag — so it
	// leaves this false and `--auto-review` stays rejected for it
	// (SupportsAutoReview gates on this, NOT on SupportsApproval). Codex sets it
	// true. See JOH-200 part 2.
	ApprovalsReviewer bool

	// MailMidTurn marks a harness proven to take mail while a turn runs, by
	// queueing or steering it. Continuous dictation gates on it: Gemini CLI and
	// pi only have send-keys, so a dictated message per sentence stays unproven
	// there, and those agents get one message at a time.
	MailMidTurn bool

	// BackgroundShells marks a harness that can run a shell command in the
	// BACKGROUND — detached from the turn, so the agent's turn ends while
	// the command keeps running — and that names each such command in its
	// hook stream well enough for tclaude to track it. Claude Code sets it
	// true: its Bash tool takes `run_in_background: true` (or moves a
	// foreground command to the background mid-run), and its PostToolUse
	// payload carries the resulting backgroundTaskId. Codex has
	// no equivalent mechanism and leaves it false, so nothing in the
	// background-shell ledger, its liveness reconcile, or the "⚙+N" badge
	// engages for a Codex agent. See db.BgShellSet (TCL-613).
	BackgroundShells bool

	// Monitors marks a harness that can run a MONITOR — a long-running
	// watch whose output is streamed back into the conversation as events,
	// outliving the turn that started it — and that names each such watch
	// in its hook stream well enough for tclaude to track it. Claude Code
	// sets it true: its `Monitor` tool's PostToolUse payload carries the
	// resulting taskId, the watch's timeout, and whether it is persistent.
	// Codex has no equivalent and leaves it false, so nothing in the
	// monitor ledger, its liveness reconcile, or the "👁+N" badge engages
	// for a Codex agent.
	//
	// This is deliberately a separate capability from BackgroundShells even
	// though the two share a task id namespace: a harness could gain either
	// without the other, and Claude Code itself withholds Monitor on
	// several platforms and under CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC.
	// A monitor that never launches simply never enters the ledger, so the
	// capability bit stays a coarse harness-level gate. See db.MonitorSet.
	Monitors bool

	// AwaitingInputObservation declares that this adapter has a concrete live
	// signal for a harness question waiting on a human answer. It deliberately
	// excludes approval/permission prompts, which are a separate fact. A false
	// value means callers must report agent.awaiting_input as unknown rather
	// than infer false from an idle/working status.
	AwaitingInputObservation bool

	// OfflineModelTransport marks a harness for which tclaude has a supported
	// way to run the model/control transport without IP networking. It does not
	// assert that a particular launch configured such a transport; the
	// tclaude-layer gate additionally requires the operator's explicit
	// TCLAUDE_OFFLINE_MODEL=1 assertion in the resolved sandbox profile.
	OfflineModelTransport bool

	// DirTrust marks a harness that gates its first launch in an untrusted
	// directory behind a blocking "do you trust this folder?" dialog, AND whose
	// trust record tclaude can pre-seed from outside the process. Both halves
	// matter: the dialog is what freezes an unattended pane, and the writable
	// record is what lets the trust-dir opt-in do anything about it.
	//
	// Three harnesses set it, and their stores are unrelated in shape:
	//
	//   - Codex: a [projects."<dir>"] trust_level table in ~/.codex/config.toml
	//     (codex_dir_trust.go).
	//   - Claude Code: a projects[<dir>].hasTrustDialogAccepted flag in
	//     ~/.claude.json (claude_dir_trust.go).
	//   - Copilot: the dir appended to trustedFolders in COPILOT_HOME's
	//     config.json (copilot_dir_trust.go). Its dialog is the earliest of the
	//     three — it blocks before the CLI contacts the model provider at all —
	//     and its store is the only one that MOVES with the launch environment.
	//
	// EnsureDirTrustedForLaunch dispatches on that shape; this flag is only the "is there
	// anything to dispatch to" gate that ResolveTrustDir, the spawn dialog and
	// the profile editor read.
	//
	// OpenCode leaves it false: no trust dialog, hence no record to seed.
	DirTrust bool

	// Backup names the directories and login files a fleet backup needs to
	// know about. An experimental harness without safe export must say why.
	Backup                  *BackupContract
	BackupUnavailableReason string

	// ManualPaneOnly holds automated pane input for a CLI whose composer
	// cannot yet be reliably distinguished from a modal prompt.
	ManualPaneOnly bool

	// NoticeReady permits one guarded message paste in an otherwise manual
	// pane. Recheck with the expected text before the single submit.
	NoticeReady func(conv string, pane NoticePane, draft string) bool
}

// SupportsDirTrust reports whether tclaude can pre-trust a launch directory
// for this harness, i.e. whether the trust-dir opt-in is meaningful at all.
// An unknown/empty harness folds to false, so a harness tclaude cannot reason
// about is never handed a config file to edit.
func (h *Harness) SupportsDirTrust() bool {
	return h != nil && h.DirTrust
}

// SupportsBackgroundShells reports whether tclaude tracks background shell
// commands for this harness. Callers must not feed or read the
// background-shell ledger when it is false — an unknown/empty harness folds
// to false, so a harness tclaude cannot reason about never grows a ledger
// nothing would ever retire.
func (h *Harness) SupportsBackgroundShells() bool {
	return h != nil && h.BackgroundShells
}

// SupportsMonitors reports whether tclaude tracks monitors for this
// harness. Callers must not feed or read the monitor ledger when it is
// false — an unknown/empty harness folds to false, so a harness tclaude
// cannot reason about never grows a ledger nothing would ever retire.
func (h *Harness) SupportsMonitors() bool {
	return h != nil && h.Monitors
}

func (h *Harness) SupportsAwaitingInputObservation() bool {
	return h != nil && h.AwaitingInputObservation
}

// SupportsOfflineModelTransport reports whether the harness descriptor can
// participate in a whole-process network-isolated launch. The per-launch
// transport assertion is checked separately at the tclaude-layer boundary.
func (h *Harness) SupportsOfflineModelTransport() bool {
	return h != nil && h.OfflineModelTransport
}

// SupportsRename reports whether the harness has a usable in-pane rename
// command. Callers must skip the rename injection when this is false.
func (h *Harness) SupportsRename() bool {
	return h != nil && h.Life != nil && h.Life.RenameCommand() != ""
}

// SupportsCompact reports whether the harness has a usable in-pane
// compaction command.
func (h *Harness) SupportsCompact() bool {
	return h != nil && h.Life != nil && h.Life.CompactCommand() != ""
}

// SupportsSoftExit reports whether the harness has a usable in-pane
// soft-exit command (graceful "/exit" rather than killing the tmux pane).
func (h *Harness) SupportsSoftExit() bool {
	return h != nil && h.Life != nil && h.Life.SoftExitCommand() != ""
}

// SignalExitKeys returns the harness's keystroke-free soft-exit key sequence
// (Lifecycle.SignalExitKeys), or nil when the harness has none and its soft
// exit is typed or dispatched out of band. nil-safe for a zero Harness.
func (h *Harness) SignalExitKeys() []string {
	if h == nil || h.Life == nil {
		return nil
	}
	return h.Life.SignalExitKeys()
}

// SupportsRemoteControl reports whether the harness has a usable in-pane
// remote-control toggle command (Claude Code's "/remote-control"). Callers
// must skip the toggle injection — and hide the affordance — when false
// (e.g. Codex, which has no built-in remote access). See JOH-254.
func (h *Harness) SupportsRemoteControl() bool {
	return h != nil && h.Life != nil && h.Life.RemoteControlCommand() != ""
}

// CanRemoteControl reports whether a remote-control toggle is deliverable
// for this harness. Like compaction there is no out-of-band fallback — the
// toggle is only ever an in-pane slash command — so this is exactly
// SupportsRemoteControl. It is the UI-side predicate a row/spawn control
// gates on (mirrors CanCompact); the daemon's toggle endpoint refuses a
// harness without it.
func (h *Harness) CanRemoteControl() bool {
	return h.SupportsRemoteControl()
}

// ResolveRemoteControl gates the spawn-time "start with Remote Access on"
// opt-in (JOH-258): it returns the requested bool to thread into
// SpawnSpec.RemoteControl, or an error if remote control was requested for a
// harness with no built-in Remote Access (Codex). Like ResolveAutoReview a
// single function serves both the daemon spawn path and the direct `session
// new` path — false is the default everywhere and the flag is only ever set by
// an explicit opt-in, so there is no non-false default to apply. Gated on
// CanRemoteControl so silently dropping the flag can't hide a mistake.
func ResolveRemoteControl(h *Harness, requested bool) (bool, error) {
	if requested && !h.CanRemoteControl() {
		return false, fmt.Errorf("harness %q has no built-in remote access "+
			"(--remote-control is a Claude Code feature; not available for this harness)", h.Name)
	}
	return requested, nil
}

// SupportsAsk reports whether the harness can answer a one-shot `tclaude ask`
// turn (it provides an Asker). `tclaude ask` gates on this and fails with a
// clear message for a harness that hasn't implemented the ask argv yet (Codex
// — its exec/resume shape is a follow-up), rather than building a bogus
// command. See Harness.Ask / JOH-250.
func (h *Harness) SupportsAsk() bool {
	return h != nil && h.Ask != nil
}

// CanReplayOneShotLaunchPosture reports whether a brokered headless resume can
// reproduce this harness's recorded sandbox and approval posture. The default
// is false so adding an Asker alone never silently enables a billable séance.
func (h *Harness) CanReplayOneShotLaunchPosture() bool {
	return h != nil && h.Ask != nil &&
		(h.OneShotReplay == OneShotReplayDirect || h.OneShotReplay == OneShotReplayCodex ||
			h.OneShotReplay == OneShotReplayTclaudeLayer)
}

// ReplaysOneShotInsideTclaudeLayer reports whether a one-shot replay of a
// generation recorded under tclaude's built-in sandbox must run inside it.
func (h *Harness) ReplaysOneShotInsideTclaudeLayer() bool {
	return h != nil && h.OneShotReplay == OneShotReplayTclaudeLayer
}

// UsesCodexOneShotReplay reports whether replay needs Codex's cwd-safety guard
// and optional split-home profile materialization.
func (h *Harness) UsesCodexOneShotReplay() bool {
	return h != nil && h.OneShotReplay == OneShotReplayCodex
}

// NeedsManagedProfileForOneShot reports whether this recorded posture needs a
// launch-unique managed profile before the Asker can render it.
func (h *Harness) NeedsManagedProfileForOneShot(harnessBuiltinMode string) bool {
	return h.UsesCodexOneShotReplay() && harnessBuiltinMode == SandboxManagedProfile
}

// PreMintsAskConvID reports whether a FRESH `tclaude ask` can pin its conv-id
// before the turn runs (Claude Code's `--session-id`) so the mapping is
// recorded up front, vs. having to discover the id from the harness's
// ConvStore after the turn (Codex — JOH-205). Nil-safe; false for a harness
// with no Asker. Callers must have checked SupportsAsk first. See
// Asker.PreMintsConvID.
func (h *Harness) PreMintsAskConvID() bool {
	return h != nil && h.Ask != nil && h.Ask.PreMintsConvID()
}

// SupportsAskStream reports whether the harness's Asker can emit an incremental
// event stream in print mode (it implements StreamAsker), so `tclaude ask` can
// render the answer live to a TTY instead of waiting for the whole buffered
// turn. Nil-safe; false for a harness with no Asker or a buffer-only one.
// Callers must have checked SupportsAsk first. See Asker / StreamAsker.
func (h *Harness) SupportsAskStream() bool {
	if h == nil || h.Ask == nil {
		return false
	}
	_, ok := h.Ask.(StreamAsker)
	return ok
}

// AskEnvScrub returns the environment variable names `tclaude ask` must drop
// from the harness child's environment (see AskEnvScrubber). Nil-safe, and nil
// for a harness with no Asker or one that names no ambient promoter — in which
// case the ask inherits the caller's environment unchanged.
func (h *Harness) AskEnvScrub() []string {
	if h == nil || h.Ask == nil {
		return nil
	}
	scrubber, ok := h.Ask.(AskEnvScrubber)
	if !ok {
		return nil
	}
	return scrubber.AskEnvScrub()
}

// SupportsConvs reports whether the harness exposes a ConvStore. Callers
// that fall back to ConvStore (e.g. a rename for a harness without an
// in-pane rename command) must check this first — a descriptor may leave
// Convs nil.
func (h *Harness) SupportsConvs() bool {
	return h != nil && h.Convs != nil
}

// CanRename reports whether a rename is DELIVERABLE for this harness by
// either mechanism the daemon's deliverRename dispatch uses: an in-pane
// rename slash command (Claude Code's `/rename`), OR an out-of-band
// title-store write (Codex's ConvStore.SetTitle). It mirrors deliverRename
// exactly — if deliverRename would attempt a path, CanRename is true — so
// a spawn/row UI can gate the rename affordance on "will this actually
// work" rather than on the in-pane flag alone.
//
// This is deliberately broader than SupportsRename: Codex has no TUI
// rename command (SupportsRename() == false) yet renames fine through its
// ConvStore, so gating the dashboard's rename control on SupportsRename
// alone would wrongly hide a working feature for Codex agents.
func (h *Harness) CanRename() bool {
	return h.SupportsRename() || h.SupportsConvs()
}

// CanCompact reports whether a context-compaction is deliverable for this
// harness. Unlike rename there is no out-of-band fallback — compaction is
// only ever an in-pane slash command — so this is exactly SupportsCompact.
// A harness without it must have every compaction affordance hidden, and the
// daemon's compact endpoint already refuses it; this is the matching UI-side
// predicate.
func (h *Harness) CanCompact() bool {
	return h.SupportsCompact()
}

// SupportsLaunchEnrollment reports whether the daemon can spawn this harness
// fully enrolled at launch — preset conv-id + launch-arg rename + launch-arg
// welcome — and so skip the post-connect `/rename` + welcome tmux injection.
// See Harness.LaunchEnrollment.
func (h *Harness) SupportsLaunchEnrollment() bool {
	return h != nil && h.LaunchEnrollment && h.Spawn != nil
}

func (h *Harness) UsesCommandInput() bool {
	return h != nil && h.CommandInput
}

// NeedsSpawnSeed reports whether a daemon-spawned pane of this harness needs a
// positional first-turn prompt to materialise its conv-id (Codex does; Claude
// Code reports its id at launch). When true, the spawn path always supplies a
// launch prompt and uses it to deliver the [system: ...] welcome. See
// Harness.SeedsFirstTurn.
func (h *Harness) NeedsSpawnSeed() bool {
	return h != nil && h.SeedsFirstTurn && h.Spawn != nil
}

// SessionEndProvesExit reports whether a SessionEnd hook from this harness may
// be treated as evidence that the process ended. Nil-safe, and true by default:
// only a harness that explicitly declares its SessionEnd best-effort opts out.
func (h *Harness) SessionEndProvesExit() bool {
	return h == nil || !h.SessionEndBestEffort
}

// AnnouncesSessionAfterPrompt reports whether this harness fires SessionStart
// after the turn's first prompt event. Nil-safe: an unknown or legacy harness
// row keeps the historical prompt-after-session ordering.
func (h *Harness) AnnouncesSessionAfterPrompt() bool {
	return h != nil && h.SessionStartAfterPrompt
}

// UsesAuthoritativeServer reports whether agentd must own a side server for
// this harness. Nil-safe so unknown/legacy harness rows retain pane liveness.
func (h *Harness) UsesAuthoritativeServer() bool {
	return h != nil && h.ServerAuthoritative && h.Spawn != nil
}

// SupportsSandbox reports whether the harness has a launch-time sandbox-mode
// catalog. Callers gate sandbox handling on this. Codex supplies native
// --sandbox modes and Claude Code supplies inherit/on/off through a `--settings`
// override. OpenCode supplies access-control/tclaude-layer/off modes; that
// catalog is real, but its built-in access-control mode is only a command
// filter and does not imply an OS sandbox. Use SupportsBuiltinOSSandbox for
// that narrower capability.
func (h *Harness) SupportsSandbox() bool {
	return h != nil && h.Sandbox != nil
}

// SupportsBuiltinOSSandbox reports whether the harness itself owns a real,
// OS-enforced sandbox. It is narrower than SupportsSandbox: OpenCode has a
// sandbox-mode catalog but no built-in OS sandbox.
func (h *Harness) SupportsBuiltinOSSandbox() bool {
	return h != nil && h.BuiltinOSSandbox
}

// BuiltinOSSandboxInvalidError marks the semantic mismatch between the
// harness-builtin implementation and a harness with no built-in OS sandbox.
// Callers use the type to distinguish a typed 422 applicability refusal from a
// malformed sandbox-implementation enum (400).
type BuiltinOSSandboxInvalidError struct {
	Harness string
	// Reason is the descriptor's BuiltinOSSandboxAbsenceReason, carried so the
	// refusal names the property this harness is actually missing. Empty falls
	// back to the plain absence sentence.
	Reason string
	// OffOnly drops tclaude's sandbox from the remedy, for a harness that
	// cannot run under it either (no TclaudeLayerMode).
	OffOnly bool
}

func (e *BuiltinOSSandboxInvalidError) Error() string {
	name := e.Harness
	if name == "" {
		name = "the selected harness"
	}
	reason := strings.TrimSpace(e.Reason)
	if reason == "" {
		reason = name + " has no built-in OS sandbox"
	}
	remedy := "use tclaude’s sandbox or spawn with the sandbox off"
	if e.OffOnly {
		remedy = "spawn with the sandbox off"
	}
	return fmt.Sprintf("sandbox implementation %q is invalid for %s: %s; %s",
		"harness-builtin", name, reason, remedy)
}

// ValidateHarnessBuiltinOSSandbox rejects a harness-builtin pin when the
// descriptor says no such OS sandbox exists. It is capability-based so launch
// callers never need a harness-name switch.
func ValidateHarnessBuiltinOSSandbox(h *Harness) error {
	if h.SupportsBuiltinOSSandbox() {
		return nil
	}
	name := ""
	reason := ""
	offOnly := false
	if h != nil {
		name = h.DisplayName
		if name == "" {
			name = h.Name
		}
		reason = h.BuiltinOSSandboxAbsenceReason
		offOnly = strings.TrimSpace(h.TclaudeLayerMode) == ""
	}
	return &BuiltinOSSandboxInvalidError{Harness: name, Reason: reason, OffOnly: offOnly}
}

// IsBuiltinOSSandboxInvalid reports whether err is the semantic applicability
// refusal returned by ValidateHarnessBuiltinOSSandbox.
func IsBuiltinOSSandboxInvalid(err error) bool {
	var target *BuiltinOSSandboxInvalidError
	return errors.As(err, &target)
}

// SupportsApproval reports whether the harness has a launch-time approval /
// permission catalog. Callers gate approval handling on this. Codex supplies
// --ask-for-approval and Claude Code supplies its --permission-mode enum
// (carried through the same Approval field). OpenCode supplies tclaude's
// per-session deny/ask/allow-tools policy compiler. NOTE: this does NOT imply a
// guardian reviewer — that is the separate SupportsAutoReview axis. See JOH-200.
func (h *Harness) SupportsApproval() bool {
	return h != nil && h.Approval != nil
}

// SupportsAskTimeout reports whether the harness has a launch-time
// AskUserQuestion idle-timeout catalog. Callers gate the timeout override on
// this. Claude Code sets it (the `askUserQuestionTimeout` settings.json enum,
// carried per-session via `--settings`); Codex leaves AskTimeout nil (no
// AskUserQuestion dialog), so it rejects an explicit value and the dashboard
// hides the selector. It is the UI-side + validation predicate, mirroring
// SupportsSandbox.
func (h *Harness) SupportsAskTimeout() bool {
	return h != nil && h.AskTimeout != nil
}

// SupportsToolGovernance reports whether the harness exposes the independent
// built-in tool-governance axis. OpenCode is currently the only implementation.
func (h *Harness) SupportsToolGovernance() bool {
	return h != nil && h.ToolGovernance != nil
}

// SupportsAutoReview reports whether the harness has a guardian/reviewer
// subagent the experimental `--auto-review` opt-in can route approval prompts
// to (Codex only). It is gated on the ApprovalsReviewer descriptor flag, NOT on
// SupportsApproval: Claude Code has an approval (permission-mode) catalog but no
// guardian, so it must still reject `--auto-review`. See JOH-200 part 2.
func (h *Harness) SupportsAutoReview() bool {
	return h != nil && h.ApprovalsReviewer
}

// SupportsHooks reports whether this build can install tclaude hooks for
// the harness. `tclaude setup` checks it before dispatching to
// Hooks.Install, and skips with a message when false.
func (h *Harness) SupportsHooks() bool {
	return h != nil && h.Hooks != nil
}

// WantsTmuxScrollback reports whether the spawn path should enable tmux
// mouse mode for this harness's panes so the wheel scrolls the scroll-back
// buffer. False for a harness that renders its own scrollback (Claude
// Code); true for one that leans on the terminal/tmux for it (Codex CLI).
// See the TmuxScrollback field and session.ConfigureTmuxScrollback (JOH-213).
func (h *Harness) WantsTmuxScrollback() bool {
	return h != nil && h.TmuxScrollback
}

// registry holds the registered harnesses keyed by Name. Populated from
// each harness file's init() (single-threaded, before main) and read at
// runtime; the mutex guards against any test that registers concurrently.
var (
	registryMu sync.RWMutex
	registry   = map[string]*Harness{}
)

// Register adds a harness to the registry, overwriting any prior
// registration with the same Name. Intended to be called from init().
func Register(h *Harness) {
	if h == nil || h.Name == "" {
		panic("harness: Register requires a non-nil Harness with a Name")
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[h.Name] = h
}

// RegisterForTest temporarily adds or replaces a harness and returns a cleanup
// that restores the prior registration. Pass it to t.Cleanup; tests using this
// process-wide registry override must not run in parallel with registry readers.
func RegisterForTest(h *Harness) func() {
	if h == nil || h.Name == "" {
		panic("harness: RegisterForTest requires a non-nil Harness with a Name")
	}
	name := h.Name
	registryMu.Lock()
	original, existed := registry[name]
	registry[name] = h
	registryMu.Unlock()
	return func() {
		registryMu.Lock()
		defer registryMu.Unlock()
		if existed {
			registry[name] = original
		} else {
			delete(registry, name)
		}
	}
}

// Get returns the registered harness for name, or (nil, false) when none
// is registered under that name.
func Get(name string) (*Harness, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	h, ok := registry[name]
	return h, ok
}

// MustGet returns the registered harness for name, panicking if none is
// registered. Use for names that are guaranteed registered (e.g. the
// built-in DefaultName); use Get for caller-supplied names.
func MustGet(name string) *Harness {
	h, ok := Get(name)
	if !ok {
		panic(fmt.Sprintf("harness: no harness registered under %q", name))
	}
	return h
}

// Default returns the default harness (Claude Code). It is always
// registered by claude.go's init().
func Default() *Harness {
	return MustGet(DefaultName)
}

// SpawnBinaries returns the executable name of every registered harness
// that can be spawned (has a Spawner) — e.g. ["claude", "codex"]. Used by
// the process-tree walk that recognises a hook callback's harness ancestor
// (session.FindClaudePID), so a newly-registered harness is matched
// without editing that walk. Order is unspecified.
func SpawnBinaries() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]string, 0, len(registry))
	for _, h := range registry {
		// The shell pseudo-harness deliberately runs a ubiquitous system shell.
		// Treating every sh/bash process as a coding-harness ancestor would make
		// ordinary terminals eligible for hook attribution.
		if h.Spawn != nil && h.Name != ShellName {
			out = append(out, h.Spawn.Binary())
			out = append(out, h.RuntimeProcessNames...)
		}
	}
	return out
}

// Resolve returns the harness for name, falling back to Default when name
// is empty. An unknown non-empty name is an error so a typo surfaces
// rather than silently running Claude Code.
func Resolve(name string) (*Harness, error) {
	if name == "" {
		return Default(), nil
	}
	if h, ok := Get(name); ok {
		return h, nil
	}
	return nil, fmt.Errorf("unknown harness %q: must be one of %v", name, Names())
}

// ResolveSpawnable resolves name like Resolve, but additionally requires
// the harness to be launchable by tclaude: it must carry both a Spawner
// (to build the `session new` command) and a ModelCatalog (to validate the
// requested model/effort). Spawn surfaces — the daemon's group-spawn, the
// `agent spawn` CLI, `--join-group` — use this so an unknown or
// not-yet-spawnable harness fails fast with a clear message instead of a
// silent conv-id-poll timeout once the forked session exits.
func ResolveSpawnable(name string) (*Harness, error) {
	h, err := ResolveSpawnCatalog(name)
	if err != nil {
		return nil, err
	}
	if !h.Spawnable() {
		return nil, fmt.Errorf("harness %q is experimental and not enabled; add %q to "+
			"\"experimental_harnesses\" in %s (or set %s=%s) to opt in",
			h.Name, h.Name, config.ConfigPath(), ExperimentalHarnessesEnvVar, h.Name)
	}
	return h, nil
}

// ResolveSpawnCatalog is ResolveSpawnable without the experimental opt-in. It
// is for client-side pre-validation of a spawn the daemon will still gate: a
// sandboxed agent may not see the operator's config, so its own view of the
// opt-in is not authoritative.
func ResolveSpawnCatalog(name string) (*Harness, error) {
	h, err := Resolve(name)
	if err != nil {
		return nil, err
	}
	if h.Spawn == nil || h.Models == nil {
		return nil, fmt.Errorf("harness %q is not spawnable (no spawner/model catalog)", h.Name)
	}
	return h, nil
}

// Names returns the registered harness names in sorted order.
func Names() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]string, 0, len(registry))
	for name := range registry {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// SupportsModelProxy gates per-launch credential bridging on the descriptor.
func (h *Harness) SupportsModelProxy() bool {
	return h != nil && (h.ModelProxyProtocol == "anthropic-messages-v1" || h.ModelProxyProtocol == "openai-responses-v1")
}

// ModelProxyDialect is the wire dialect owned by the declared binding.
func (h *Harness) ModelProxyDialect() string {
	if h != nil && h.ModelProxyProtocol == "openai-responses-v1" {
		return "openai"
	}
	return "anthropic"
}

// ModelProxyRefusal explains the missing security or protocol contract.
func (h *Harness) ModelProxyRefusal() string {
	if h == nil {
		return "selected harness does not support model gateways"
	}
	switch h.Name {
	case OpenCodeName:
		return "OpenCode model gateways are unsupported: persistent account/org and managed configuration can override the launch provider; credential isolation is not established"
	case GeminiName:
		return "Gemini CLI model gateways are unsupported: its native GenerateContent dialect and forced API-key authentication are not implemented"
	default:
		return h.DisplayName + " does not support model gateways"
	}
}
