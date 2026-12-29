package agentwire

import (
	"encoding/json"
	"fmt"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"sort"
	"strings"
)

// SpawnResponse is the daemon's response shape for
// POST /v1/groups/{name}/spawn — used by both `tclaude agent spawn`
// and `tclaude --join-group`. Mirrors the keys handleGroupSpawn writes
// in pkg/claude/agentd/lifecycle_spawn_handler.go.
type SpawnResponse struct {
	Group string `json:"group"`
	// AgentID is the spawned agent's stable actor key — the canonical ID
	// the CLI leads with; ConvID is the live generation behind it (kept as
	// the snapshot/hover). AgentID remains present when an asynchronous Codex
	// spawn is pending and only ConvID has not materialised yet.
	AgentID     string `json:"agent_id,omitempty"`
	ConvID      string `json:"conv_id"`
	Label       string `json:"label"`
	TmuxSession string `json:"tmux_session"`
	AttachCmd   string `json:"attach_cmd"`

	// Resolved echoes the launch shape after the daemon's default-resolution
	// chain, with per-field provenance so the caller can SEE where each value
	// came from — the mistake-preventer for TCL-304, where a blank spawn
	// silently inherited a default profile's harness/model (flipping vendor).
	// Additive on the wire: an older client that ignores it keeps working. nil
	// only for a response from a daemon that predates this field.
	Resolved *ResolvedLaunch `json:"resolved,omitempty"`

	// TaskRefURL / TaskRefState echo a --task spawn's requested link and its
	// verified binding state: "bound" once the daemon read the link back off
	// the enrolled actor, "pending" while a delayed (pending) spawn still owes
	// the binding to its back-fill enrollment (TCL-568). Both empty when the
	// spawn carried no task link, or on a response from an older daemon.
	TaskRefURL   string `json:"task_ref_url,omitempty"`
	TaskRefState string `json:"task_ref_state,omitempty"`

	// Chat says where the agent finds its task; nil without a thread, and with a daemon from
	// before threads for tasks.
	Chat *SpawnChat `json:"chat,omitempty"`
	// BriefNote says that the agent cannot get at its briefing, and what to do. It is among
	// Resolved.Warnings too.
	BriefNote string `json:"brief_note,omitempty"`

	// Queued is set when the instance was at capacity and the spawn now waits
	// in the capacity queue (HTTP 202): no agent exists yet, and there is no ETA.
	Queued      bool   `json:"queued,omitempty"`
	QueueID     int64  `json:"queue_id,omitempty"`
	Position    int    `json:"position,omitempty"`
	QueueReason string `json:"queue_reason,omitempty"`

	// What making the worktree for it left out. The CLI fills it in from the worktree's own answer.
	GitOutcome
}

// SpawnChat says where a spawned agent finds its task (SpawnRequest.ChatChannel).
type SpawnChat struct {
	// State is SpawnChatPosted, or SpawnChatDirect when the agent got the text itself; Reason
	// says why.
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// Thread and Post are ids; Post is another one than Thread when the agent was started in a
	// thread that was there.
	Thread  string `json:"thread,omitempty"`
	Post    string `json:"post,omitempty"`
	Channel string `json:"channel,omitempty"`
	URL     string `json:"url,omitempty"`
}

// SpawnRefusal is the body of a spawn that failed after its thread was written: the usual error,
// and Chat for another try in that thread.
type SpawnRefusal struct {
	Error string     `json:"error"`
	Code  string     `json:"code"`
	Chat  *SpawnChat `json:"chat,omitempty"`
}

const (
	SpawnChatPosted = "posted"
	SpawnChatDirect = "direct"
)

// ResolvedLaunch is the resolved launch shape echoed in a spawn response — the
// harness/model/effort that actually took effect, each tagged with the tier of
// the resolution chain it came from. See ResolvedField.Source for the tier
// vocabulary. Started as the three vendor-carrying fields the TCL-304 incident
// turned on, plus the sandbox implementation (TCL-769); add more here (and in
// resolveLaunchProvenance) if a future silently-defaulted field needs
// surfacing.
type ResolvedLaunch struct {
	Harness ResolvedField `json:"harness"`
	Model   ResolvedField `json:"model"`
	Effort  ResolvedField `json:"effort"`
	// ContextWindowMax is tclaude's Copilot configured/assumed meter cap. It is
	// intentionally separate from the observed context_window_size snapshot.
	ContextWindowMax ResolvedField `json:"context_window_max"`
	// CopilotAPI names WHICH DRIVE tclaude uses for a Copilot agent — its
	// embedded JSON-RPC API, or tmux send-keys — and which tier chose it. It is
	// echoed for the same reason SandboxImpl is: with two drives live at once,
	// an operator debugging an agent has to be able to see which one it is on
	// without reading the profile chain back by hand. Blank Value = the
	// send-keys default, echoed like any unpinned field. See TCL-1053.
	CopilotAPI     ResolvedField `json:"copilot_api"`
	CodexAppServer ResolvedField `json:"codex_app_server"`
	FastMode       ResolvedField `json:"fast_mode"`
	// SandboxImpl names WHO OWNS OS-level containment for this launch and which
	// tier chose it. It is echoed rather than left to Notes because a spawn that
	// silently inherited the tclaude-layer from a group or global
	// default profile is exactly the surprise the echo exists to prevent — an
	// operator must be able to see that the wall around their agent was picked
	// by a profile they did not name. A blank Value is the legacy
	// harness-builtin path, echoed as "(harness default)" like any unpinned
	// field. See TCL-769.
	SandboxImpl ResolvedField `json:"sandbox_implementation"`
	// RemoteControl, AutoMemory and PeerMessaging are the launch toggles the
	// dashboard's spawn dialog pre-fills, with the tier that decided each
	// ("true"/"false"). The spawn preview reads them (tcl-ezvrww); nil on an
	// echo from a daemon that does not resolve them here.
	RemoteControl *ResolvedField `json:"remote_control,omitempty"`
	AutoMemory    *ResolvedField `json:"auto_memory,omitempty"`
	PeerMessaging *ResolvedField `json:"peer_messaging,omitempty"`
	// RelaunchPolicy is each configurable relaunch-policy row the agent would
	// get (re-resolve or reuse), with where it comes from: this spawn, a
	// profile tier, or the global table (tcl-ezvrww).
	RelaunchPolicy map[string]ResolvedField `json:"relaunch_policy,omitempty"`
	// SandboxPolicy exposes the frozen profile chain, canonical grants, and
	// environment names. Environment values remain private in the snapshot.
	SandboxPolicy *ResolvedSandboxPolicy `json:"sandbox_policy,omitempty"`
	// Notes disclose ignored profile fields outside the three echoed values
	// above (for example a foreign sandbox or auto-review setting).
	Notes []string `json:"notes,omitempty"`
	// Info discloses useful details about a safe launch boundary that do not
	// require operator action. Keep these separate so clients do not style or
	// announce them as warnings.
	Info []string `json:"info,omitempty"`
	// Warnings disclose a resolved launch that is permitted but risky — today,
	// an approval posture that runs commands unattended while no OS sandbox is
	// provably active (TCL-586). They are separate from Notes because they say
	// something about the agent's blast radius rather than about which tier won
	// a field, and the CLI labels them accordingly.
	Warnings []string `json:"warnings,omitempty"`
}

type ResolvedSandboxPolicy struct {
	Version     int                             `json:"version"`
	Applied     []sandboxpolicy.AppliedProfile  `json:"applied"`
	Filesystem  []sandboxpolicy.FilesystemGrant `json:"filesystem"`
	Environment []string                        `json:"environment"`
}

func SummarizeSandboxPolicy(snapshot sandboxpolicy.Snapshot) *ResolvedSandboxPolicy {
	launchEnvironment := sandboxpolicy.EnvironmentForLaunch(&snapshot)
	environment := make([]string, 0, len(launchEnvironment)+len(snapshot.Effective.AgentDirectories))
	for _, entry := range launchEnvironment {
		environment = append(environment, entry.Name)
	}
	environment = append(environment, snapshot.Effective.AgentDirectories...)
	sort.Strings(environment)
	out := &ResolvedSandboxPolicy{
		Version:     snapshot.Version,
		Applied:     append([]sandboxpolicy.AppliedProfile(nil), snapshot.Applied...),
		Filesystem:  append([]sandboxpolicy.FilesystemGrant(nil), snapshot.Effective.Filesystem...),
		Environment: environment,
	}
	return out
}

// ResolvedField pairs a resolved launch value with its provenance. Value is the
// value that took effect ("" when nothing pinned it and the harness uses its
// own default). Source names the resolution tier that supplied Value, one of:
//
//	explicit                            — a flag / request field set it
//	profile "<name>"                    — a CLI --profile filled it (CLI-side only)
//	group default profile "<name>"      — the group's default spawn profile
//	global default profile "<name>"     — the dashboard/global default profile
//	harness default                     — nothing pinned it; the harness decides
//	default profile (applied at launch) — a post-snapshot safety-net fill
//
// The daemon fills every Source tier after resolving the complete launch shape.
type ResolvedField struct {
	Value  string `json:"value"`
	Source string `json:"source"`
	// Note discloses an ambient profile value that was skipped because it was
	// incompatible with the resolved harness. The value still falls through to
	// the next profile tier / harness default; the skip is never silent.
	Note string `json:"note,omitempty"`
	// Kind is a stable machine name for the source, where a field has one
	// (the relaunch-policy rows: explicit, profile, global); Source stays the
	// readable text.
	Kind string `json:"kind,omitempty"`
}

// Provenance source labels for ResolvedField.Source. The profile-name tiers are
// formatted with the profile name appended (see provGroupProfile etc.).
const (
	ProvExplicit       = "explicit"
	ProvHarnessDefault = "harness default"
	ProvInstallDefault = "install default"
	// ProvFirstInstalled is of a harness only, where nothing names one.
	ProvFirstInstalled = "first installed, Claude Code not found"
	ProvLaunchDefault  = "default profile (applied at launch)"
)

// ProvLaunchFillNote qualifies a field the launch-time safety-net overlay
// resolved differently from the request's own resolution.
//
// It rides Note rather than Source because the two say different things and an
// operator needs both: Source names the TIER they can go and edit, while this
// says the value was decided after their request was resolved — which is why the
// echo can differ from what the request looked like it would produce. Before
// TCL-1097 the anonymous ProvLaunchDefault occupied Source and carried only the
// second half, leaving the operator told that "a default profile" did it and
// unable to find out which.
const ProvLaunchFillNote = "filled by the launch-time overlay, after this request was resolved"

// ProvGroupProfileSource / ProvGlobalProfileSource / ProvCLIProfileSource format
// the three name-bearing provenance tiers. Exported so the daemon (which fills
// the group/global tiers) and the CLI relabel path (which fills the --profile
// tier) emit byte-identical Source strings.
func ProvGroupProfileSource(name string) string { return `group default profile ` + quoteName(name) }

func ProvGlobalProfileSource(name string) string { return `global default profile ` + quoteName(name) }

func ProvCLIProfileSource(name string) string { return `profile ` + quoteName(name) }

// quoteName wraps a profile name in double quotes for a provenance label,
// matching the spec's `global default profile "gpt5.6-sol-high"` shape.
func quoteName(name string) string { return `"` + name + `"` }

// SpawnRequest is the JSON body of POST /v1/groups/{name}/spawn — the
// single shared request shape behind every spawn surface. The
// `tclaude agent spawn` CLI, `tclaude --join-group`, and the agentd
// dashboard's spawn modal all marshal one of these; agentd's
// handleGroupSpawn decodes it. One type means the CLI and the
// dashboard cannot drift in which fields the daemon understands.
type SpawnRequest struct {
	// Environment is the explicit per-spawn process environment. The daemon
	// overlays it after sandbox-profile, group, and spawn-profile values, then
	// freezes the result for every lifecycle relaunch.
	Environment []sandboxpolicy.EnvironmentEntry `json:"environment,omitempty"`
	// AllowUnenforcedSandbox is the dashboard-only, fresh-spawn authorization
	// to proceed when the selected implementation cannot enforce closed network
	// access or every authored network deny entry. It is accepted only from the
	// cookie-authenticated dashboard route,
	// is never profile/config-backed, and has no CLI flag. False or absent keeps
	// the ordinary fail-closed behavior.
	AllowUnenforcedSandbox bool `json:"allow_unenforced_sandbox,omitempty"`
	// SandboxProfile is an optional filesystem/environment profile.
	// Agent callers may select it when their spawn permission is unscoped or
	// admits the name through its sandbox_profile scope. Sandbox lineage still
	// prevents the selection from widening the parent's authority.
	SandboxProfile string `json:"sandbox_profile,omitempty"`
	// HarnessConfig selects the harness-config posture for this launch: "read"
	// pins the read-only floor over the harness's own settings/hook/skill
	// surface, "write" lifts it. "" inherits the profile chain, whose own
	// default is the floor. A human may set it outright; an agent needs
	// sandbox.harness-config, and sandbox lineage still refuses a posture wider
	// than the recorded parent's.
	HarnessConfig string `json:"harness_config,omitempty"`

	// RelaunchPolicy is this spawn's per-agent relaunch-policy rows (launchspec
	// field key → mode, or "inherit" to follow the global table over a spawn
	// profile's row). Copied into the agent's launch layers at spawn, where
	// they override the global relaunch policy for this agent (launch slice
	// 11). An agent caller needs relaunch-policy.manage for a row that keeps
	// old settings (reuse, explicit-wins) where the agent would not inherit it.
	RelaunchPolicy map[string]string `json:"relaunch_policy,omitempty"`
	// OmitSandboxProfiles explicitly suppresses every tclaude sandbox-profile
	// tier for this launch: global, group, and explicit. It is distinct from a
	// blank SandboxProfile, which still inherits the ambient tiers, and is
	// human-only because dropping inherited denies can widen authority.
	OmitSandboxProfiles bool `json:"omit_sandbox_profiles,omitempty"`
	// SandboxDeny is the spawn-time deny overlay: absolute paths the child may
	// not reach at all, on top of whatever sandbox profiles it resolves. Each
	// covers its whole subtree. It is stored with the child, kept across its
	// relaunches and inherited by its own children, so it only ever narrows.
	SandboxDeny []string `json:"sandbox_deny,omitempty"`
	// UsageProfiles names usage profiles (budgets and alerts) for the new
	// agent, replacing whatever its spawn profile, group or the global default
	// would apply. Human-only: an agent must not pick a laxer budget for the
	// workers it spawns.
	UsageProfiles []string `json:"usage_profiles,omitempty"`
	// Profile names the CLI's explicit --profile. Launch fields remain separate
	// on the wire so the daemon can distinguish direct flags (loud on
	// incompatibility) from ambient profile values (skip + disclose when a
	// higher tier selected a foreign harness).
	Profile string `json:"profile,omitempty"`
	// SSHWorkaround controls tclaude's Git-over-SSH compatibility config. nil
	// inherits the selected profile and then defaults on for Codex's managed
	// sandbox and every harness in tclaude's packet sandbox; false is an
	// explicit opt-out.
	SSHWorkaround *bool `json:"ssh_workaround,omitempty"`
	// BreakGlassAcknowledged is a tombstone. TCL-791 removed break-glass; the
	// field survives ONLY so a spawn payload still carrying it is refused
	// loudly instead of silently ignored as an unknown JSON key. It is never
	// read for any purpose other than that refusal, and never persisted.
	BreakGlassAcknowledged *bool `json:"break_glass_acknowledged,omitempty"`
	// Name, when set, becomes the new agent's conversation title:
	// runSpawnPostInit injects `/rename <name>` into the fresh pane. An
	// agent has exactly one name — its title — so there is no separate
	// per-group handle. On a non-interactive spawn it names the one-shot's
	// tmux session instead.
	Name string `json:"name,omitempty"`
	Role string `json:"role,omitempty"`
	// RoleRef selects behavioral guidance and access defaults from the role
	// library. RoleRefs is the multi-role form; RoleRef remains accepted as a
	// compatibility shorthand for one role. Role remains the independent
	// membership/routing label.
	RoleRef  string   `json:"role_ref,omitempty"`
	RoleRefs []string `json:"role_refs,omitempty"`
	// PromptRefs names saved prompts whose bodies, in order, are composed
	// ahead of InitialMessage into the agent's task brief. Like RoleRefs the
	// set is resolved whole: an explicit set (even empty) beats the profile
	// and group defaults.
	PromptRefs []string `json:"prompt_refs,omitempty"`
	// Descr is the short, one-line description shown on the dashboard
	// (the group-member "Description" column). Keep it terse — the
	// agent's actual task brief goes in InitialMessage instead.
	Descr string `json:"descr,omitempty"`
	// ChatChannel is where InitialMessage goes as a thread of the chat, for the agent to read
	// there: "" for the group's default (its main channel, unless the group says another or
	// none), "none" for no thread, or a channel that the group reaches: its id, ch:name, or
	// ch:group/name. Where a thread cannot be had, the agent gets the text itself. Only with
	// the chat on.
	ChatChannel string `json:"chat_channel,omitempty"`
	// ChatThread starts the agent in a thread that is there already (po_…); InitialMessage, if
	// there is one, becomes a post in it. Not with ChatChannel.
	ChatThread string `json:"chat_thread,omitempty"`
	// TaskURL is an optional per-agent task-reference link (http(s)) —
	// the work item the agent is on (a Linear issue, GitHub issue/PR,
	// ticket, …), rendered as a clickable label in the dashboard's Task
	// column. TaskLabel overrides the auto-derived display label.
	// Stored on the agent (not the membership), so a lead spawning
	// workers can point each at its Linear issue up front.
	TaskURL   string `json:"task_ref_url,omitempty"`
	TaskLabel string `json:"task_ref_label,omitempty"`
	// InitialMessage, when set, is delivered to the new agent as its
	// first task brief — placed in its inbox as an agent_messages row,
	// not typed into its pane, so newlines survive verbatim. Split from
	// Descr so a long brief doesn't bloat the dashboard's description
	// column.
	InitialMessage string `json:"initial_message,omitempty"`
	// NonInteractive runs InitialMessage as a one-shot prompt and returns its
	// output. No group member or conversation is enrolled by tclaude.
	NonInteractive    bool  `json:"non_interactive,omitempty"`
	RunTimeoutSeconds int64 `json:"run_timeout_seconds,omitempty"`
	// NoQueue refuses the spawn when capacity is full even where
	// capacity.when_full is "queue".
	NoQueue bool `json:"no_queue,omitempty"`
	// Cwd is the working directory for the new CC session. Empty falls
	// back to the group's default_cwd, then CallerCwd, then the daemon's
	// own cwd.
	Cwd string `json:"cwd,omitempty"`
	// CallerCwd is where the CLI was run. It is only a fallback, and the
	// daemon has to apply it: the group's default_cwd comes first, and the
	// group listing does not show that to an agent caller.
	CallerCwd string `json:"caller_cwd,omitempty"`
	// TimeoutSeconds bounds how long the daemon waits for the new
	// conv-id to materialise. <= 0 falls back to 30s; capped at 300s.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`

	// Effort sets the spawned agent's Claude reasoning effort. It is
	// forwarded to the new agent's `tclaude session new --effort <level>`
	// (and on to `claude`). Empty omits the flag so claude uses its own
	// default; a non-empty value must be accepted by the selected harness's
	// ModelCatalog (Copilot has two additional documented levels).
	// Every spawn surface — `tclaude agent spawn`, `tclaude --join-group`,
	// and the dashboard's spawn modal — sets this same field, so the wire
	// contract stays single-sourced.
	Effort string `json:"effort,omitempty"`

	// Model picks the Claude model the spawned agent runs on. It is
	// forwarded to the new agent's `tclaude session new --model <alias>`
	// (and on to `claude`). Empty omits the flag so claude uses its own
	// default; a non-empty value must be one of clcommon.ValidModels.
	// Same single-sourced wire contract as Effort above.
	Model      string `json:"model,omitempty"`
	ModelProxy string `json:"model_proxy,omitempty"`

	// Harness picks which coding harness the spawned agent runs — ""
	// (or "claude") = Claude Code, the default; "codex" = OpenAI Codex CLI
	// (JOH-160). It forwards to `tclaude session new --harness <h>`. The
	// daemon validates it against the harness registry and validates the
	// Effort/Model fields above through the chosen harness's own catalog
	// (so a Codex spawn is checked against Codex's rules, not Claude's).
	Harness string `json:"harness,omitempty"`

	// HarnessBuiltinMode picks the launch containment for a harness that takes one
	// (Codex). Empty resolves to the harness's secure default — for Codex the
	// managed tclaude-agent profile (workspace-write containment PLUS the
	// agentd-socket allowlist, so the agent can still run `tclaude agent …`),
	// forwarded as `--permission-profile tclaude-agent`. The raw Codex modes
	// (workspace-write|read-only|danger-full-access) are forwarded as `tclaude
	// session new --sandbox <mode>` and do NOT get the socket allowlist;
	// danger-full-access opts out of the sandbox entirely. Not applicable to
	// Claude Code (settings.json-driven), which rejects a non-empty value. See
	// JOH-192 / JOH-207.
	HarnessBuiltinMode string `json:"sandbox,omitempty"`

	// SandboxImplementation picks WHO OWNS OS-level containment for the new
	// agent, independently of the per-harness HarnessBuiltinMode above: "harness-builtin"
	// (the current behavior — the harness's own sandbox) or the
	// "tclaude-layer", which runs the whole harness process inside a
	// tclaude-owned bubblewrap mount namespace and disables the harness's own
	// sandbox inside it.
	//
	// Empty = unspecified, so the daemon's profile tier stack fills it; unset
	// everywhere means harness-builtin, which is what every spawn did before this
	// field existed. An explicit "harness-builtin" is not the same as empty: it
	// PINS the legacy implementation so a lower-tier profile cannot flip it.
	//
	// tclaude-layer is Linux-only and needs `bwrap` plus unprivileged user
	// namespaces. A host that cannot provide them REFUSES the spawn naming the
	// missing capability; it never falls back. Likewise a harness whose
	// tool-executing process lives outside the wrapped pane (OpenCode) is a 400.
	// Forwarded to `tclaude session new --sandbox-impl`. See TCL-769.
	SandboxImplementation string `json:"sandbox_implementation,omitempty"`

	// AskUserQuestionTimeout is the Claude Code AskUserQuestion idle-timeout
	// override for the new agent (never|60s|5m|10m). Empty = inherit (no
	// override — the agent uses the operator's own settings.json value). The
	// explicit values make an UNATTENDED agent auto-continue a question with its
	// default answer after the idle interval instead of stalling. Delivered
	// per-spawn via `--settings` and forwarded to `tclaude session new
	// --ask-user-question-timeout <v>`. Claude-Code-only: a value for a harness
	// with no AskUserQuestion dialog (Codex) is a 400.
	AskUserQuestionTimeout string `json:"ask_user_question_timeout,omitempty"`

	// ApprovalPolicy picks the launch-time approval policy for a harness that
	// takes one (Codex's --ask-for-approval). Empty resolves to the harness's
	// non-escalating default (Codex: never), so a daemon-owned Codex agent —
	// detached, with no human at its TUI — never deadlocks on an approval
	// prompt no one can answer. Forwarded to `tclaude session new
	// --ask-for-approval <policy>`. Not applicable to Claude Code
	// (settings.json-driven), which rejects a non-empty value. See JOH-200.
	ApprovalPolicy string `json:"approval,omitempty"`

	// ToolGovernance controls OpenCode's bash/glob/grep/lsp/skill block
	// uniformly. Empty is resolved by agentd to the OpenCode default (allow).
	ToolGovernance string `json:"tools,omitempty"`

	// AutoReview opts the spawned agent into the harness's guardian subagent
	// (Codex's `-c approvals_reviewer=auto_review`), which auto-decides approval
	// prompts in the human's place — the orthogonal "who answers" axis to
	// ApprovalPolicy's "when to ask". false (the default) keeps the human as
	// reviewer. The daemon gates it on the chosen harness having an approvals
	// subsystem (Codex); requesting it for Claude Code is a 400. Forwarded to
	// `tclaude session new --auto-review`. Experimental/undocumented upstream,
	// hence an explicit opt-in. See JOH-200 part 2.
	AutoReview bool `json:"auto_review,omitempty"`

	// TrustDir opts the spawned agent into pre-trusting its launch directory:
	// the daemon seeds the harness's own trust record BEFORE launch (Codex's
	// [projects."<cwd>"] trust_level in ~/.codex/config.toml, Claude Code's
	// projects.<cwd>.hasTrustDialogAccepted in ~/.claude/.claude.json), so a detached
	// pane doesn't freeze on the "do you trust this folder?" dialog (JOH-205,
	// JOH-369). false (the default) leaves the dialog in place — to be cleared
	// by focusing the pending pane. Unlike HarnessBuiltinMode/ApprovalPolicy this
	// edits a config tclaude does not own, so it is strictly opt-in (dashboard
	// checkbox / `--trust-dir`) and NEVER defaulted. Requesting it for a
	// harness with no trust dialog is a 400. Forwarded to `tclaude session new
	// --trust-dir`.
	TrustDir bool `json:"trust_dir,omitempty"`

	// RemoteControl arms the spawned agent's built-in Remote Access at launch
	// (Claude Code's --remote-control), so it is reachable from the Claude app
	// from its first turn (JOH-258). It is tri-state (*bool): a non-nil value is
	// the AUTHORITATIVE per-spawn intent — it overrides the group's remote-control
	// policy AND the group default profile's remote-control default, so "whatever
	// the spawn form shows decides" (JOH-262 revised). nil = unspecified, so the
	// daemon's policy stack (group policy → profile default → off) fills it; this
	// is the CLI's opt-in-only path (the `--remote-control` flag sets &true, its
	// absence leaves nil). The dashboard spawn modal always sends the checkbox
	// state (true OR false) for a Remote-Access-capable harness. The daemon gates a
	// non-nil true on the chosen harness having Remote Access (Claude Code);
	// requesting it for Codex is a 400. Forwarded to `tclaude session new
	// --remote-control`, and the daemon tags sessions.remote_control=1 once the
	// row materialises.
	RemoteControl *bool `json:"remote_control,omitempty"`

	// AutoMemory keeps Claude Code's built-in auto memory ON for the spawned
	// agent. Tri-state (*bool): a non-nil value is the AUTHORITATIVE per-spawn
	// intent and overrides any profile default; nil = unspecified, so the
	// daemon's profile tier stack fills it, falling back to FALSE.
	//
	// The default is off — and off is the interesting direction here: Claude
	// Code's auto memory writes a per-project memory store that every tclaude
	// agent on that repo reads, so several agents working one codebase
	// cross-pollute each other's notes. tclaude therefore injects
	// CLAUDE_CODE_DISABLE_AUTO_MEMORY=1 unless something opts back in. Setting
	// it true has the launch inject "0" (Claude Code's documented force-enable)
	// so an operator's own exported "=1" can't override the agent's posture.
	//
	// CLAUDE.md / AGENTS.md are unaffected either way. The daemon gates a
	// non-nil true on the chosen harness having an auto-memory system (Claude
	// Code); requesting it for Codex is a 400. Forwarded to `tclaude session
	// new --auto-memory`.
	AutoMemory *bool `json:"auto_memory,omitempty"`

	// PeerMessaging keeps Claude Code's own cross-session messaging mesh
	// available to the spawned agent. Tri-state for the same reason as
	// AutoMemory: a non-nil value is the caller's explicit intent and overrides
	// any profile default; nil = unspecified, so the daemon's profile tier stack
	// fills it, falling back to FALSE.
	//
	// The default is off — and off is the interesting direction here too:
	// Claude Code ships its own agent-to-agent mesh (ListAgents + SendMessage
	// over a per-session socket), which is a second coordination channel with
	// none of the group membership, permission slugs or audit trail tclaude's
	// own agent messaging has. tclaude therefore injects the refusal unless
	// something opts back in, and `tclaude agent send` stays the way agents
	// coordinate. In-harness subagent messaging is unaffected either way — the
	// deny names ListAgents, never SendMessage. The daemon gates a non-nil true
	// on the chosen harness having a messaging system (Claude Code).
	PeerMessaging *bool `json:"peer_messaging,omitempty"`

	// ContextFeatures trims Claude Code's startup context for the spawned agent —
	// bundled skills, tool schemas for capabilities it will never use,
	// system-prompt blocks — as a map of catalog slug → "on" | "off". See
	// harness/context_features.go for the catalog and TCL-597 for why.
	//
	// The point is focus, not thrift: a worker spawned for one job reads past
	// every irrelevant capability the harness advertises, and that competes with
	// its actual brief. Trimming raises the share of the window that is about the
	// task.
	//
	// A non-nil map (INCLUDING an explicitly empty one, which means "trim
	// nothing") is the AUTHORITATIVE per-spawn intent and replaces any profile
	// default outright — the tiers do not merge, so one profile always tells the
	// whole story. nil = unspecified, so the daemon's profile tier stack fills it.
	// The daemon gates a non-empty map on the chosen harness having steerable
	// startup context (Claude Code); requesting it for Codex is a 400. Forwarded
	// to `tclaude session new --context-features`.
	// It is a POINTER so the three states survive JSON: absent/null =
	// unspecified, {} = an explicit "trim nothing", non-empty = these trims. A
	// plain map with omitempty could not express the middle case.
	ContextFeatures *map[string]string `json:"context_features,omitempty"`

	// AutoCompactWindow pins the context capacity in tokens that Claude Code's
	// auto-compaction calculations run against (CLAUDE_CODE_AUTO_COMPACT_WINDOW),
	// as a token count — "450000", "450k" and "0.5M" all mean the same thing and
	// normalize to the first. Empty = unspecified, so the daemon's profile tier
	// stack fills it; unset everywhere leaves the model's own default threshold in
	// charge.
	//
	// The point is long-lived agents: on a 1M-context model Claude Code compacts
	// near the top of the window, well after answer quality has started to slide.
	// Pinning it lower makes compaction fire while the agent is still sharp.
	// Claude Code caps the value at the model's real context window, so it is a
	// ceiling and never a floor, and setting it decouples the compaction threshold
	// from the status line's percentage.
	//
	// Claude-Code-only: a value for a harness with no such knob (Codex, OpenCode)
	// is a 400. Forwarded to `tclaude session new --auto-compact-window`.
	AutoCompactWindow string `json:"auto_compact_window,omitempty"`

	// ContextWindowMax is tclaude's configured Copilot context cap. Copilot does
	// not receive this as a harness flag; it is persisted as launch intent and
	// used by the usage meter as the configured/assumed denominator.
	ContextWindowMax int64 `json:"context_window_max,omitempty"`

	// CopilotAPI selects the API-backed Copilot mode: tclaude drives the agent
	// over Copilot CLI's embedded JSON-RPC server rather than tmux send-keys.
	// Tri-state (*bool) for the same reason as AutoMemory: a non-nil value is the
	// AUTHORITATIVE per-spawn intent and overrides any profile default, while nil
	// = unspecified, so the daemon's profile tier stack fills it — falling back to
	// FALSE, the send-keys path.
	//
	// Off is the deliberate default and the property this field exists to
	// protect: the API drive is built alongside the send-keys one so both can run
	// side by side, and agents migrate per spawn once it proves out. The daemon
	// gates a non-nil true on the chosen harness having an API-backed mode
	// (Copilot); requesting it for Claude Code or Codex is a 400. Forwarded to
	// `tclaude session new --copilot-api`. See TCL-1051 / TCL-1053.
	CopilotAPI *bool `json:"copilot_api,omitempty"`
	// PiDrive opts a pi agent into the extension drive: tclaude's pi extension
	// takes deliveries, rename, compaction and soft exit over its channel to
	// agentd instead of tmux send-keys. Off unless set; pi only.
	PiDrive *bool `json:"pi_drive,omitempty"`
	// CodexAppServer selects the private app-server drive. nil lets profile
	// tiers speak; false pins legacy send-keys; true opts in and fails closed.
	CodexAppServer *bool `json:"codex_app_server,omitempty"`
	// FastMode is omitted when profile tiers may fill it, or one of inherit/on/off
	// when this request authoritatively chooses the Codex service tier. Keeping
	// explicit inherit on the wire lets a launch override a profile that pins on.
	FastMode string `json:"fast_mode,omitempty"`

	// WorktreePath / WorktreeBranch describe a git worktree the agent
	// should do its code work in, when Cwd is a parent "monorepo"
	// directory rather than the repo itself. They are purely
	// informational — the agent still launches in Cwd; the worktree
	// path rides into the welcome message so the agent knows where to
	// make edits. Empty for an ordinary spawn where Cwd already is the
	// repo (or already is the worktree).
	WorktreePath   string `json:"worktree_path,omitempty"`
	WorktreeBranch string `json:"worktree_branch,omitempty"`

	// AutoFocus, when true, opens a terminal window attached to the new
	// agent once the spawn lands. Opt-in on the wire — the dashboard's
	// spawn modal defaults its checkbox on; CLI / agent callers pass it
	// explicitly.
	AutoFocus bool `json:"auto_focus,omitempty"`
	// AutoFocusWeb routes AutoFocus to the dashboard's in-browser terminal
	// instead of asking agentd to open a native OS window. The dashboard sets
	// this when dashboard.default_terminal is "web"; CLI callers leave it off.
	AutoFocusWeb bool `json:"auto_focus_web,omitempty"`

	// IncludeGroupContext controls whether the group's default_context
	// (when set) is folded into the new agent's startup briefing. A nil
	// pointer means opt-in — every spawn path inherits the group
	// context by default, the same way it inherits default_cwd. Set it
	// to false explicitly to opt out.
	IncludeGroupContext *bool `json:"include_group_context,omitempty"`

	// ReplyTo optionally names whom the spawned agent's reply to its
	// startup briefing should reach — any selector ResolveSelector
	// accepts (conv-id / prefix / title). Omitted: the briefing's
	// sender defaults to the spawn requester (the calling agent, or ""
	// for a human-initiated spawn).
	ReplyTo string `json:"reply_to,omitempty"`

	// Attachments is an optional list of absolute file paths to surface in
	// the new agent's startup briefing — the dashboard spawn modal uploads
	// files / pasted screenshots to /api/spawn-attachments (which writes them
	// to a temp dir) and passes the resulting paths here. They are purely
	// informational: the daemon folds them into the briefing as an "Attached
	// files" section so the agent can `Read` them on its first turn. No file
	// is read by the daemon — the spawned agent runs as the same user and
	// opens the paths itself — so the paths are only sanitised (control chars
	// rejected, count/length capped), not access-checked. Empty for a spawn
	// with no attachments.
	Attachments []string `json:"attachments,omitempty"`

	// IsOwner, when true, makes the spawned agent a group owner of the target
	// group at birth — the same structural grant the Edit-agent modal's
	// "Group owner" checkbox / `tclaude agent groups owners add` confers,
	// applied during enrollment so the new agent comes up already owning the
	// group (and thus holding its owner-conferred slugs). false (the default)
	// spawns an ordinary member. Mirrors the group-template
	// GroupTemplateAgent.IsOwner field; honoured only for a human (dashboard)
	// caller or a caller holding groups.owners.manage (the daemon rejects an escalation
	// attempt by an unprivileged agent).
	//
	// OMITTING the key is not the same as sending false: the daemon resolves
	// this down the profile tier stack, so an absent is_owner adopts the
	// selected / group default / global default profile's toggle. A client whose
	// dialog shows an owner checkbox should always post the key.
	IsOwner bool `json:"is_owner,omitempty"`

	// WriteProofToken answers a dir write-proof challenge (the daemon's 403
	// with code "write_proof_required"). A sandboxed agent caller must prove
	// it can itself write in the directories the spawned agent would get
	// write access to (Cwd, plus WorktreePath when set): the daemon hands out
	// a single-use token, the caller creates an empty file named after it in
	// each directory, and retries the same request with the token set here.
	// DaemonRequestWithWriteProof runs that dance transparently for the CLI.
	// Empty for the first attempt and for exempt callers (humans, fully-open
	// sandboxes).
	WriteProofToken string `json:"write_proof_token,omitempty"`

	// PermissionOverrides sets the new agent's permanent per-slug permission
	// overrides at birth — the same grant/deny rows the per-agent permission
	// editor writes, applied during enrollment so the agent's first turn sees
	// them. It maps a registered permission slug to its effect: "grant" or
	// "deny" (a slug left out, or mapped to "default"/"", carries no override
	// and inherits the global default). The daemon validates every slug
	// against the registry and every effect against {grant,deny}; an unknown
	// slug or bad effect is a 400. Like IsOwner it is gated on the caller's own
	// authority (permissions.grant), and like IsOwner an OMITTED key adopts the
	// profile tier stack's map while an explicit empty object states "none" — so
	// a client whose dialog has a permission editor should always post the key.
	PermissionOverrides map[string]db.PermissionOverride `json:"permission_overrides,omitempty"`

	// Presence bits preserve an explicit JSON false across profile overlays.
	// They are populated by UnmarshalJSON and intentionally stay off the wire.
	autoReviewSpecified bool
	trustDirSpecified   bool
	// Presence bits for the spawn dialog's identity and birth-time access
	// fields. The daemon resolves each of them down the profile tier stack, so
	// it has to tell "the caller left this to the profile" from "the caller
	// said this, and said empty/false". A client whose form HAS the field posts
	// the key (the dashboard always does); one whose form does not — the agentd
	// TUI has no box for role, descr, owner or permission overrides — omits it
	// and inherits the profile's value. Populated by UnmarshalJSON, off the wire.
	nameSpecified                bool
	roleSpecified                bool
	roleRefSpecified             bool
	roleRefsSpecified            bool
	promptRefsSpecified          bool
	descrSpecified               bool
	initialMessageSpecified      bool
	autoFocusSpecified           bool
	isOwnerSpecified             bool
	permissionOverridesSpecified bool
}

// UnmarshalJSON records which of the fields whose zero value is ambiguous
// appeared on the wire. Their values alone cannot distinguish omitted from an
// explicit false / empty string, but profile precedence must: an explicit
// choice beats every profile, and a higher-tier profile beats a lower one.
func (r *SpawnRequest) UnmarshalJSON(data []byte) error {
	type alias SpawnRequest
	var decoded alias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*r = SpawnRequest(decoded)
	_, r.autoReviewSpecified = fields["auto_review"]
	_, r.trustDirSpecified = fields["trust_dir"]
	_, r.nameSpecified = fields["name"]
	_, r.roleSpecified = fields["role"]
	_, r.roleRefSpecified = fields["role_ref"]
	_, r.roleRefsSpecified = fields["role_refs"]
	_, r.promptRefsSpecified = fields["prompt_refs"]
	_, r.descrSpecified = fields["descr"]
	_, r.initialMessageSpecified = fields["initial_message"]
	_, r.autoFocusSpecified = fields["auto_focus"]
	_, r.isOwnerSpecified = fields["is_owner"]
	_, r.permissionOverridesSpecified = fields["permission_overrides"]
	return nil
}

// MarshalJSON puts an explicitly stated zero value on the wire despite the
// public fields' historical omitempty tags. Without it a Go client physically
// cannot say "false" or "empty": the key would be dropped, and an absent key is
// exactly what invites the daemon's profile tiers to answer instead. Every
// presence bit participates, so a client that States a field gets it sent.
func (r SpawnRequest) MarshalJSON() ([]byte, error) {
	type alias SpawnRequest
	data, err := json.Marshal(alias(r))
	if err != nil {
		return nil, err
	}
	stated := map[string]any{}
	if r.autoReviewSpecified {
		stated["auto_review"] = r.AutoReview
	}
	if r.trustDirSpecified {
		stated["trust_dir"] = r.TrustDir
	}
	if r.nameSpecified {
		stated["name"] = r.Name
	}
	if r.roleSpecified {
		stated["role"] = r.Role
	}
	if r.roleRefSpecified {
		stated["role_ref"] = r.RoleRef
	}
	if r.roleRefsSpecified {
		stated["role_refs"] = r.RoleRefs
	}
	if r.promptRefsSpecified {
		refs := r.PromptRefs
		if refs == nil {
			refs = []string{}
		}
		stated["prompt_refs"] = refs
	}
	if r.descrSpecified {
		stated["descr"] = r.Descr
	}
	if r.initialMessageSpecified {
		stated["initial_message"] = r.InitialMessage
	}
	if r.autoFocusSpecified {
		stated["auto_focus"] = r.AutoFocus
	}
	if r.isOwnerSpecified {
		stated["is_owner"] = r.IsOwner
	}
	if r.permissionOverridesSpecified {
		// A nil map encodes as null, which decodes back to "absent" on the
		// daemon's presence check; an explicit "no overrides" has to be {}.
		overrides := r.PermissionOverrides
		if overrides == nil {
			overrides = map[string]db.PermissionOverride{}
		}
		stated["permission_overrides"] = overrides
	}
	if len(stated) == 0 {
		return data, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	for key, value := range stated {
		raw, mErr := json.Marshal(value)
		if mErr != nil {
			return nil, mErr
		}
		fields[key] = raw
	}
	return json.Marshal(fields)
}

// StateName / StateInitialMessage / StateIsOwner record a field as the CALLER's
// own answer rather than a silence a spawn profile may fill. Use them for
// exactly the fields a client's dialog SHOWS: a box the operator can see and
// empty is an answer, and a checkbox they can see unticked is a "no". A field
// the dialog does not have should be left alone, so the profile tiers speak.
//
// The remaining presence-bearing fields (role, descr, auto_focus,
// permission_overrides) have no Go client that needs to state a zero value yet;
// add the matching State* method beside these when one does.
func (r *SpawnRequest) StateName(v string) { r.Name, r.nameSpecified = v, true }

func (r *SpawnRequest) StateInitialMessage(v string) {
	r.InitialMessage, r.initialMessageSpecified = v, true
}

func (r *SpawnRequest) StateIsOwner(v bool) { r.IsOwner, r.isOwnerSpecified = v, true }

func (r *SpawnRequest) StateAutoReview(v bool) { r.AutoReview, r.autoReviewSpecified = v, true }

func (r *SpawnRequest) StateTrustDir(v bool) { r.TrustDir, r.trustDirSpecified = v, true }

// AutoReviewSpecified reports whether auto_review appeared in decoded JSON.
func (r SpawnRequest) AutoReviewSpecified() bool { return r.autoReviewSpecified }

// TrustDirSpecified reports whether trust_dir appeared in decoded JSON.
func (r SpawnRequest) TrustDirSpecified() bool { return r.trustDirSpecified }

// NameSpecified reports whether name appeared in decoded JSON.
func (r SpawnRequest) NameSpecified() bool { return r.nameSpecified }

// RoleSpecified reports whether role appeared in decoded JSON.
func (r SpawnRequest) RoleSpecified() bool { return r.roleSpecified }

// RoleRefSpecified reports whether role_ref appeared in decoded JSON.
func (r SpawnRequest) RoleRefSpecified() bool { return r.roleRefSpecified }

// RoleRefsSpecified reports whether role_refs appeared in decoded JSON.
func (r SpawnRequest) RoleRefsSpecified() bool { return r.roleRefsSpecified }

// PromptRefsSpecified reports whether prompt_refs appeared in decoded JSON.
func (r SpawnRequest) PromptRefsSpecified() bool { return r.promptRefsSpecified }

// StateRoleRefs records an explicit role set, so it wins over the profiles'
// roles the way a role_refs key on the wire does.
func (r *SpawnRequest) StateRoleRefs(v []string) { r.RoleRefs, r.roleRefsSpecified = v, true }

// StatePromptRefs records an explicit saved-prompt set, so an empty set still
// overrides the profile and group defaults.
func (r *SpawnRequest) StatePromptRefs(v []string) { r.PromptRefs, r.promptRefsSpecified = v, true }

// DescrSpecified reports whether descr appeared in decoded JSON.
func (r SpawnRequest) DescrSpecified() bool { return r.descrSpecified }

// InitialMessageSpecified reports whether initial_message appeared in decoded JSON.
func (r SpawnRequest) InitialMessageSpecified() bool { return r.initialMessageSpecified }

// AutoFocusSpecified reports whether auto_focus appeared in decoded JSON.
func (r SpawnRequest) AutoFocusSpecified() bool { return r.autoFocusSpecified }

// IsOwnerSpecified reports whether is_owner appeared in decoded JSON.
func (r SpawnRequest) IsOwnerSpecified() bool { return r.isOwnerSpecified }

// PermissionOverridesSpecified reports whether permission_overrides appeared in
// decoded JSON.
func (r SpawnRequest) PermissionOverridesSpecified() bool { return r.permissionOverridesSpecified }

// AmbientDecisions reports the echoed fields that a tier NOBODY TYPED at this
// launch decided, as "field: value (tier)" lines — the subset of the echo a
// reader has to see, as opposed to the whole shape a single-agent spawn can
// afford to print in full.
//
// It exists for the multi-agent surfaces: a template deploy that printed all
// seven fields for each of six members would bury the one line that matters
// (say, a member put on the unverified Copilot API drive by a group default
// profile) under forty that do not. An explicit request needs no announcement —
// the caller typed it — and a harness default names no tier anyone can go and
// change, so both are left out and a launch nobody steered prints nothing.
//
// Notes/Info/Warnings are deliberately NOT folded in: those are their own
// channels with their own labels, and a caller that renders them keeps that
// distinction.
func (rl *ResolvedLaunch) AmbientDecisions() []string {
	if rl == nil {
		return nil
	}
	var out []string
	for _, field := range []struct {
		label string
		value ResolvedField
	}{
		{"harness", rl.Harness},
		{"model", rl.Model},
		{"effort", rl.Effort},
		{"context_window_max", rl.ContextWindowMax},
		{"copilot drive", rl.CopilotAPI},
		{"codex drive", rl.CodexAppServer},
		{"fast_mode", rl.FastMode},
		{"sandbox_implementation", rl.SandboxImpl},
	} {
		// A blank value means nothing pinned the field; its source is then the
		// harness default and there is no tier to announce.
		if strings.TrimSpace(field.value.Value) == "" {
			continue
		}
		switch strings.TrimSpace(field.value.Source) {
		case "", ProvExplicit, ProvHarnessDefault:
			continue
		}
		out = append(out, fmt.Sprintf("%s: %s (%s)",
			field.label, field.value.Value, field.value.Source))
	}
	return out
}
