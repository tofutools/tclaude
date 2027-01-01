package agent

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/common"
)

type nonInteractiveSpawnResponse struct {
	Notes    []string `json:"notes,omitempty"`
	Stdout   string   `json:"stdout"`
	Stderr   string   `json:"stderr"`
	ExitCode int      `json:"exit_code"`
}

func nonInteractiveUnsupportedOption(p *SpawnParams) string {
	for _, option := range []struct {
		name string
		set  bool
	}{
		{"--reply-to", p.ReplyTo != ""}, {"--auto-focus", p.AutoFocus},
		{"--ask-user-question-timeout", p.AskUserQuestionTimeout != ""},
		{"--ask-for-approval", p.Approval != ""}, {"--tools", p.ToolGovernance != ""},
		{"--auto-review", p.AutoReview}, {"--remote-control", p.RemoteControl},
		{"--copilot-api", p.CopilotAPI}, {"--pi-drive", p.PiDrive}, {"--codex-app-server", p.CodexAppServer || p.codexAppServerSpecified},
		{"--owner", p.Owner}, {"--no-owner", p.NoOwner},
		{"--role", p.Role != ""},
		{"--role-ref", p.RoleRef != ""}, {"--descr", p.Descr != ""},
		{"--task", p.Task != ""}, {"--task-label", p.TaskLabel != ""},
		{"--peer-messaging", p.PeerMessaging},
		{"--auto-memory", p.AutoMemory},
		{"--context-features", p.ContextFeatures != ""},
		{"--auto-compact-window", p.AutoCompactWindow != ""},
		{"--context-window-max", p.ContextWindowMax != 0},
		{"--fast-mode", p.FastMode != ""},
		{"--trust-dir", p.TrustDir},
		{"--harness-config", p.HarnessConfig != ""},
		{"--usage-profile", len(p.UsageProfiles) > 0},
	} {
		if option.set {
			return option.name
		}
	}
	return ""
}

// SpawnParams drives `tclaude agent spawn [group]`. The daemon does
// the actual spawn + group-join; this struct just shapes the request.
type SpawnParams struct {
	Group          string   `pos:"true" optional:"true" help:"Existing group to join the new agent into (optional for an agent in exactly one active group)"`
	Name           string   `long:"name" short:"n" optional:"true" help:"Name for the new agent (e.g. 'reviewer'). Becomes its conversation title via /rename"`
	Role           string   `long:"role" short:"r" optional:"true" help:"Role tag for the new member (e.g. 'tech-lead')"`
	RoleRef        string   `long:"role-ref" optional:"true" help:"Behavioral guidance and default access from a saved role (see 'tclaude agent roles ls'); independent of --role's routing/display label"`
	Descr          string   `long:"descr" short:"d" optional:"true" help:"Short one-line description shown on the dashboard. Keep it terse — use --initial-message for the task brief"`
	InitialMessage string   `long:"initial-message" short:"m" optional:"true" help:"Task brief for an interactive agent; with --non-interactive, the one-shot prompt or shell command"`
	File           string   `long:"file" short:"f" optional:"true" help:"Read --initial-message from this file ('-' reads stdin). Mutually exclusive with --initial-message; same 16384-byte cap"`
	ReplyTo        string   `long:"reply-to" optional:"true" help:"Whom the new agent's reply to its startup brief should reach (conv-id / prefix / title). Defaults to you when you are an agent; empty for a human-initiated spawn"`
	Cwd            string   `long:"cwd" short:"C" optional:"true" help:"Working directory for the new CC session (defaults to the group's default directory, then the caller's cwd)"`
	Timeout        string   `long:"timeout" short:"t" optional:"true" help:"Interactive: conv-id wait (default 30s); non-interactive: entire run (default 1h)"`
	NoQueue        bool     `long:"no-queue" help:"Refuse instead of queueing when this instance is at capacity (capacity.when_full = queue)"`
	NonInteractive bool     `long:"non-interactive" help:"Run one prompt to completion using the resolved launch policy (including private per-run directories and pre-launch scripts); model gateways and managed instructions require an interactive worker"`
	JSON           bool     `long:"json" help:"Print the answer as JSON on stdout; what else there is to say goes to stderr. Not with --non-interactive"`
	GroupContext   bool     `long:"group-context" help:"Include the group's startup context in a non-interactive prompt (off by default)"`
	Environment    []string `long:"env" optional:"true" help:"Process environment NAME=value. Repeatable; later sources override group/profile values. Values may contain '='."`

	// Profile pre-fills the spawn fields from a saved spawn profile (JOH-210),
	// the CLI twin of the dashboard's "Load from profile" picker. An explicit
	// short is pinned so boa's short-flag enricher doesn't hand `-p` elsewhere.
	// Precedence: explicit flags override the profile, which overrides the
	// group / global / harness defaults (see mergeProfileIntoSpawn).
	Profile string `long:"profile" short:"p" optional:"true" help:"RECOMMENDED: pre-fill the launch shape and identity from a spawn profile preconfigured by the operator (see 'tclaude agent profiles ls') — with a profile, usually no other launch flags are needed. Explicit flags override the profile; the profile overrides group/global/harness defaults"`
	// Prompts sits after Profile so the short-flag enricher, which takes the
	// first free letter in field order, never hands it Profile's pinned -p.
	Prompts                   []string `long:"prompt" optional:"true" help:"Saved prompt to compose into the task brief, ahead of --initial-message (see the dashboard's Saved prompts). Repeatable; order is kept. Replaces the profile's and group's default prompts"`
	SandboxProfile            string   `long:"sandbox-profile" optional:"true" help:"Filesystem/environment sandbox profile for this spawn (agent callers may be permission-scoped to named profiles)"`
	SandboxDeny               []string `long:"sandbox-deny" optional:"true" help:"Deny the child a path and everything beneath it, on top of its sandbox profiles (repeatable; ~ is your home). Stored with the child, kept across its relaunches and inherited by its own children. A grant beneath the path is removed, and the launch says what was removed"`
	OmitSandboxProfiles       bool     `long:"omit-sandbox-profiles" help:"Human-only: omit all global, group, and explicit tclaude sandbox-profile values for this launch; mutually exclusive with --sandbox-profile"`
	UsageProfiles             []string `long:"usage-profile" optional:"true" help:"Human-only: usage profile (budget and alerts, see 'tclaude usage rules') for this agent. Repeatable. Replaces the profiles its spawn profile, group or the global default would apply"`
	HarnessConfig             string   `long:"harness-config" optional:"true" help:"Harness-config posture for this spawn: read (pin the read-only floor over the harness's own settings.json, hooks, skills, agents and commands) | write (lift it, letting the agent edit that surface). Unset = the sandbox-profile chain, whose own default is the floor. Needs the sandbox.harness-config permission for an agent caller (not default-granted, not implied by group ownership); sandbox lineage still refuses a posture wider than the parent's"`
	RelaunchPolicy            []string `long:"relaunch-policy" optional:"true" help:"Per-agent relaunch policy row, field=mode (repeatable): what a later resume or reincarnation of this agent re-reads and keeps, over the global table (Config › Launch). Fields: group_env, group_remote_control, sandbox_profile_contents (re-resolve|reuse), harness_config (explicit-wins|tighten-only|chain-wins); mode 'inherit' follows the global table even where the spawn profile sets the row. Precedence: this flag > the spawn profiles' rows > the global table. A mode that applies the operator's current settings (re-resolve, tighten-only, chain-wins, inherit) is free; one that keeps old settings (reuse, explicit-wins), where the agent would not inherit it anyway, needs relaunch-policy.manage for an agent caller"`
	RelaunchPolicyFile        string   `long:"relaunch-policy-file" optional:"true" help:"Per-agent relaunch policy rows from a JSON file in the relaunch-policy shape ({\"rows\":[{\"field\":...,\"mode\":...}]}, as GET /v1/relaunch-policy lists them; scope may be omitted). --relaunch-policy rows override the file's. The same permission rule as --relaunch-policy applies"`
	IUnderstandBreakGlassRisk bool     `long:"i-understand-break-glass-risk" optional:"true" help:"REMOVED: break-glass no longer exists (TCL-791); passing this flag is an error"`

	Worktree     string `long:"worktree" short:"w" optional:"true" help:"Create (or reuse) a git worktree on this branch and spawn the agent into it. The worktree is created in the repo containing --cwd (or the group's default directory, then the caller's cwd), unless --worktree-repo points elsewhere. Mirrors the dashboard spawn modal's worktree picker"`
	WorktreeBase string `long:"worktree-base" optional:"true" help:"Base branch for a newly-created --worktree (default: the repo's default branch). Ignored when the --worktree branch already exists"`
	WorktreeRepo string `long:"worktree-repo" optional:"true" help:"Repo to create the --worktree in when it differs from --cwd (the monorepo sub-repo case): the agent still launches in --cwd and the worktree path/branch ride into its welcome. Default: the repo containing --cwd, with the agent launched inside the worktree"`

	// AskHuman keeps its -a short pinned explicitly and is declared
	// before --auto-focus: boa's short-flag enricher assigns the first
	// free letter in field order, so without this --auto-focus would
	// otherwise grab -a.
	AskHuman string `long:"ask-human" short:"a" optional:"true" help:"On permission denial, ask the human via popup with this timeout. Capped at 300s. Timeout = deny."`

	AutoFocus      bool `long:"auto-focus" help:"Open a terminal window attached to the new agent once it spawns (default: off — CLI spawns are usually programmatic; the dashboard's modal defaults this on)"`
	NoGroupContext bool `long:"no-group-context" help:"Do not deliver the group's shared startup context (the default with --non-interactive)"`

	// Task and TaskLabel take no short and are declared here — after every
	// explicit-short field — for the same reason as Effort/Model/Harness
	// below: boa's short-flag enricher assigns the first free letter in field
	// order, so a no-short `--task` declared earlier would grab `-t` and then
	// collide with `--timeout`'s explicit `-t` (a pflag duplicate-shorthand
	// panic at command construction — the whole CLI, not just spawn). Declared
	// after `--timeout` claims `-t`, both simply get no short.
	// TestCommandTreeConstructs guards this class of regression.
	Task string `long:"task" optional:"true" help:"Task-reference link (http(s)) for the new agent — e.g. its Linear issue or GitHub PR. Rendered as a clickable label in the dashboard's Task column"`
	// ThreadIn and Thread are down here for the same reason.
	ThreadIn string `long:"thread-in" optional:"true" help:"With the chat on: the channel in which the task (--initial-message) becomes a thread that the new agent reads and answers in: ch:name, ch:group/name, an id, or 'none' to give it the text directly. Default: the group's setting (tclaude agent groups set-task-channel), else its main channel"`
	Thread   string `long:"thread" optional:"true" help:"Start the agent in a chat thread that is there already (po_…): it reads all of it as its task. An --initial-message becomes a post in it"`

	TaskLabel string `long:"task-label" optional:"true" help:"Optional display label overriding the auto-derived one for --task (Linear/AWB->issue id, GitHub->repo/#nnn, else host)"`

	// Effort and Model are declared last so boa's short-flag enricher
	// (which assigns the first free letter in field order) cannot steal
	// a short from any existing field. No explicit shorts — `--effort`
	// and `--model` only.
	Effort     string `long:"effort" optional:"true" help:"Reasoning effort for the new agent (per-harness; Copilot also accepts none|minimal). Unset = filled by the default-profile chain, then the harness's own default. See 'Default resolution' in the command help"`
	ModelProxy string `long:"model-proxy" optional:"true" help:"Model gateway <name>@<trusted peer>, for Claude Code, Codex, Copilot, pi or Vibe; fail closed when unavailable"`
	Model      string `long:"model" optional:"true" help:"Model for the new agent. Claude: fable|fable[1m]|opus|opus[1m]|sonnet|sonnet[1m]|haiku|opusplan or a full model ID. Codex: a codex model name. Unset = filled by the default-profile chain, then the harness's own default. See 'Default resolution' in the command help"`

	// Harness picks the coding harness the new agent runs. Declared last
	// (no explicit short) for the same reason as Effort/Model — boa's
	// short-flag enricher must not steal a letter from an existing field.
	Harness string `long:"harness" optional:"true" help:"Coding harness: claude | codex | opencode | opencode2 | agy | copilot | gemini | shell | pi | vibe. Other launch flags never infer or pin it. Unset resolves from --profile, the group default profile, the global default profile, then claude, or the first installed one where Claude Code is not. Shell treats a non-interactive prompt as a command"`

	// Sandbox is the launch-time harness-builtin sandbox mode for the new agent. Codex takes
	// a native --sandbox enum; Claude Code has no launch flag, so its
	// inherit/on/off modes are delivered as a `--settings` override (see
	// harness.claudeSandbox). Declared last (no explicit short) for the same
	// reason as the fields above.
	Sandbox string `long:"sandbox" optional:"true" help:"The new agent's HARNESS-BUILTIN sandbox mode: what its harness does about sandboxing, not who enforces containment (that is --sandbox-impl). Codex: tclaude-agent (managed profile, keeps agentd reachable) | workspace-write | read-only | danger-full-access. Claude Code: inherit (use settings.json as-is) | on (force the OS sandbox on via --settings, agentd reachable) | off. OpenCode: access-control | tclaude-layer | off. Copilot: inherit | off. Gemini CLI: inherit | off, and seatbelt on macOS. pi: off. Unset = filled by the default-profile chain, then the harness default (Codex: tclaude-agent; Claude: inherit). See 'Default resolution' in the command help"`

	// AskUserQuestionTimeout is the Claude Code AskUserQuestion idle-timeout
	// override for the new agent, delivered via `--settings`. Declared last (no
	// explicit short) like the fields above. Unset = inherit (no override).
	AskUserQuestionTimeout string `long:"ask-user-question-timeout" optional:"true" help:"Claude Code AskUserQuestion idle-timeout for the new agent: inherit (use settings.json as-is) | never (wait for a human) | 60s | 5m | 10m (auto-continue with the default answer after the interval — keeps an unattended agent moving). Unset = inherit. Not applicable to codex"`

	// Approval is the launch-time approval/permission posture for the new
	// agent. Codex takes an --ask-for-approval policy; Claude Code's approval
	// posture is its --permission-mode, carried through this same field (the
	// spawner emits the harness-appropriate flag). Declared last (no explicit
	// short) for the same reason as the fields above. Unset resolves through the
	// profile chain and then to each harness's safe default (Codex: never;
	// Claude: auto; Vibe: smart-approve). For an agent caller, a bare harness default is narrowed to
	// the caller's own same-harness posture when the caller cannot grant it.
	Approval string `long:"ask-for-approval" optional:"true" help:"Launch approval/permission posture for the new agent (per-harness). Codex policy: untrusted|on-failure|on-request|never. Claude Code permission mode: inherit|plan|acceptEdits|default|auto|dontAsk|bypassPermissions. Gemini CLI approval mode: yolo|auto_edit|default|plan|inherit. pi: auto|ask|read-only. OpenCode: deny|ask|allow-tools. Copilot: inherit|allow-tools|yolo. Vibe: smart-approve|auto-approve|accept-edits|ask|inherit. Unset = filled by the profile chain, then the harness default (Codex: never; Claude: auto; Vibe: smart-approve); an agent caller that cannot grant that default gets its own same-harness posture instead (disclosed in the resolved launch notes)"`

	// ToolGovernance is the independent launch-time tool policy.
	ToolGovernance string `long:"tools" optional:"true" help:"pi: allow keeps the approval posture, ask confirms every call including reads, deny disables all model tools. Vibe: allow|deny, deny refuses every tool. OpenCode tool governance: allow | ask | deny for bash/glob/grep/lsp/skill, with other tools and sub-agents (task) off; or all, which allows every OpenCode tool, sub-agents included, with optional per-tool entries all,question=deny,plan=deny,env=allow (.env reads are denied under all unless env=allow). all needs sandbox-impl tclaude-layer or off and approval deny or allow-tools. Unset = filled by the profile chain, then allow. Not applicable to claude/codex"`

	// AutoReview is a bool flag declared last (no explicit short) for the same
	// reason as the fields above — boa's short-flag enricher must not steal a
	// letter. Experimental opt-in (off by default). See JOH-200 part 2.
	AutoReview bool `long:"auto-review" help:"EXPERIMENTAL: route the new agent's Codex approval prompts to the guardian subagent (auto-decides in your place) instead of asking you. Off by default. Not applicable to claude"`
	TrustDir   bool `long:"trust-dir" help:"Pre-trust the launch directory before starting the agent. Off by default; applicable only to harnesses with a directory-trust dialog"`

	RemoteControl bool `long:"remote-control" help:"Start the new agent with Claude Code Remote Access ON (claude --remote-control), so it is reachable from the Claude app. Off by default. Requires a claude.ai login to pair. Not applicable to codex"`

	// AutoMemory opts the new agent back INTO Claude Code's auto memory,
	// which tclaude disables by default. Opt-in only on the CLI, like
	// --remote-control: the flag sends &true and its absence leaves the
	// pointer nil so a profile default can still speak.
	AutoMemory bool `long:"auto-memory" help:"Keep Claude Code's built-in auto memory ON for the new agent. Off by default: tclaude disables it because agents sharing a checkout cross-pollute one project memory store. Does not affect CLAUDE.md. Not applicable to codex"`

	// PeerMessaging opts the new agent back INTO Claude Code's own
	// cross-session messaging, which tclaude disables by default. Opt-in only on
	// the CLI, like --auto-memory: the flag sends &true and its absence leaves
	// the pointer nil so a profile default can still speak.
	PeerMessaging bool `long:"peer-messaging" help:"Keep Claude Code's built-in cross-session messaging ON for the new agent. Off by default: tclaude closes it because it is a second coordination channel outside tclaude's groups, permissions and audit trail. Use 'tclaude agent send' instead. Does not affect in-harness subagents. Not applicable to codex"`

	// ContextFeatures trims the new agent's Claude Code startup context. Unset
	// leaves the pointer nil so a profile default can still speak, matching
	// --auto-memory's opt-in-only CLI shape; an explicit "none" is how the CLI
	// says "trim nothing, ignore the profile".
	// The catalog listing lives on `tclaude session new`; the help below
	// points there rather than shipping a second flag for the same catalog.
	ContextFeatures string `long:"context-features" optional:"true" help:"Trim the new agent's Claude Code startup context: comma-separated <feature>[=on|off] (a bare feature means off), or 'none' to override a profile and trim nothing. E.g. bundled-skills,artifact,workflows. Unset = filled by the profile chain. Run 'tclaude session new --help-context-features' for the catalog. Not applicable to codex"`

	// AutoCompactWindow pins where Claude Code auto-compacts for the new agent.
	// A plain string flag (unlike the opt-in-only bools above), so a blank still
	// defers to the profile chain and an explicit value overrides it.
	AutoCompactWindow string `long:"auto-compact-window" optional:"true" help:"Context capacity in tokens for the new agent's Claude Code auto-compaction (CLAUDE_CODE_AUTO_COMPACT_WINDOW). Accepts 450000, 450k or 0.5M. Pin it below a 1M model's real window so a long-lived agent compacts while it is still sharp. Capped at the model's actual window. Unset = filled by the profile chain, then the model default. Not applicable to codex"`

	// ContextWindowMax is a Copilot-only tclaude meter cap. It is not forwarded
	// to Copilot CLI, which does not report or accept this intent.
	ContextWindowMax int64 `long:"context-window-max" optional:"true" help:"Configured Copilot context cap in tokens for the context meter. Unset = filled by the profile chain, then the observed model's static assumption. Copilot only; not a harness-reported value"`

	// CopilotAPI opts the new agent into the API-backed Copilot drive. Opt-in
	// only on the CLI, like --auto-memory and --remote-control: the flag sends
	// &true and its absence leaves the pointer nil so a profile default can still
	// speak (and, unset everywhere, resolve to the send-keys default).
	CopilotAPI     bool `long:"copilot-api" help:"EXPERIMENTAL: drive the new Copilot agent over its embedded JSON-RPC API (copilot --ui-server) instead of tmux send-keys — messages, rename and compaction become typed calls, context is read live, and an agent blocked on a permission prompt becomes visible; soft exit uses keystrokes because the API cannot exit the CLI. Refuses unless the launch dir is already trusted (or --trust-dir) and the pane shares host loopback. The endpoint is unauthenticated and loopback-bound. Off by default; unset = filled by the profile chain, then off. Copilot only"`
	PiDrive        bool `long:"pi-drive" help:"EXPERIMENTAL: drive the new pi agent through tclaude's pi extension instead of tmux send-keys: messages, rename, compaction and soft exit go over the extension's channel to agentd, and wait while that channel is down. Off by default. pi only"`
	CodexAppServer bool `long:"codex-app-server" help:"EXPERIMENTAL: drive the new Codex agent through a private per-agent app-server while keeping the normal TUI attached. Requires Codex 0.147.0 or newer. Off by default; unset = profile chain, then legacy send-keys. Pass --codex-app-server=false to override an opted-in profile for deliberate A/B testing. Codex only"`
	// codexAppServerSpecified distinguishes an omitted bool flag (profile tiers
	// may speak) from --codex-app-server=false (authoritative send-keys). Cobra
	// tracks that distinction even though the decoded Go bool cannot.
	codexAppServerSpecified bool

	FastMode string `long:"fast-mode" optional:"true" help:"Codex request speed: inherit (use config.toml) | on (fast, higher credit cost) | off (standard tier). Unset = filled by the profile chain, then inherit. Codex only"`

	// SandboxImpl picks WHO OWNS OS-level containment for the new agent — an axis
	// independent of --sandbox, which picks a mode WITHIN whatever sandbox is in
	// force. Blank defers to the profile chain and then to the harness's
	// historical behavior, so an unpassed flag launches exactly as it did
	// before this flag existed.
	SandboxImpl string `long:"sandbox-impl" optional:"true" help:"OS containment: off | resource-only (Linux only; no access confinement, but the launch gets a per-launch cgroup: the profile's CPU/memory limits if it authored any, otherwise accounting and OOM attribution only; no bwrap or namespaces) | harness-builtin (only for a harness with a real built-in OS sandbox) | tclaude-layer (tclaude’s built-in sandbox, inner OS sandbox off). Copilot children spawned by an agent are admitted in exactly one topology: tclaude’s built-in sandbox (tclaude-layer). Unavailable implementations refuse naming the missing capability and never fall back. Unset = profile chain, then historical harness behavior; for OpenCode that is a command filter, not confinement"`

	Owner bool `long:"owner" help:"Make the new agent a group owner (requires groups.owners.manage authority)"`
	// NoOwner declines group ownership for the new agent whatever the profile
	// chain says. It is the explicit-false twin of --owner.
	NoOwner bool `long:"no-owner" help:"Do not make the new agent a group owner, whatever the selected or a default spawn profile says (default: the profile chain decides, and unset everywhere spawns an ordinary member)"`

	// FromSnapshot instantiates the agent from a snapshot in the local
	// library instead of a fresh launch (see 'tclaude agent snapshot').
	FromSnapshot string `long:"from-snapshot" optional:"true" help:"Instantiate new agents from this snapshot: its definition, launch shape and conversation, each with a new identity. Combines with --name, --cwd, --harness, --model and --count only"`
	Count        int    `long:"count" optional:"true" help:"With --from-snapshot: how many independent agents to create (1-20; names get a -N suffix)"`
	// ConfirmHistoryLoss accepts a snapshot landing that cuts much of the
	// conversation to fit the landing model.
	ConfirmHistoryLoss bool `long:"confirm-history-loss" help:"With --from-snapshot: accept a landing that cuts 25% or more of the conversation to fit the landing model"`
}

// spawnCmd starts a fresh CC session and registers it in an existing
// group in one shot. Useful for "I want to delegate this in parallel"
// flows where you want the new agent to be reachable by name from the
// existing team without manually wiring up membership after the fact.
func spawnCmd() *cobra.Command {
	return boa.CmdT[SpawnParams]{
		Use:   "spawn",
		Short: "Spawn a fresh agent session and add it to an existing group",
		Long: "Prefer a spawn profile preconfigured by the operator: with --profile <name> " +
			"(see `tclaude agent profiles ls`) or a group/global default profile, usually " +
			"no other launch flags are needed. " +
			"\n\n" +
			"Launches `tclaude session new -d --global` with a generated label, " +
			"waits for the new conv-id to materialise, and adds the new conv to the selected group " +
			"with the given role/descr. An agent in exactly one active group may omit " +
			"<group>; human callers and agents in zero or multiple active groups must " +
			"name it. --name becomes the new agent's conversation title (injected as " +
			"/rename on its pane). Prints the attach command for the " +
			"new session. --descr is the short dashboard label; pass --initial-message to " +
			"deliver the new agent its first task brief to its inbox (newlines preserved). " +
			"For a long or multi-line brief, prefer --file <path> (or --file - to read " +
			"stdin) — it reads the brief from a file and so sidesteps shell quoting, " +
			"including backticks the shell would otherwise eat from an inline string. " +
			"\n\n" +
			"With --non-interactive, --initial-message or --file is required and becomes " +
			"a one-shot initial prompt (a command with --harness shell). The command " +
			"waits for completion, prints the result, and returns the child exit status. " +
			"It uses group launch settings without registering a persistent member. " +
			"--timeout covers the run (default 1h), and group startup context is " +
			"excluded unless --group-context is passed. --name is optional and names the " +
			"one-shot's tmux session (Linux). An interactive --harness shell " +
			"spawn accepts neither --initial-message nor --file. " +
			"Sandbox-profile agent directories are private per-run trees; scripts run " +
			"at the same boundary as interactive launches. Cleanup waits for proven " +
			"termination; without a delegated cgroup, retained directories are swept " +
			"after reboot. Named HTTP proxy URLs are omitted with a notice, and model " +
			"gateways require an interactive worker. " +
			"\n\n" +
			"--worktree <branch> creates (or reuses) a git worktree on that branch and " +
			"spawns the agent into it — the CLI equivalent of the dashboard spawn modal's " +
			"worktree picker. The worktree is created in the repo containing --cwd; pass " +
			"--worktree-base to pick the branch it is cut from. For a monorepo launch dir " +
			"whose code work belongs in a nested sub-repo, point --worktree-repo at the " +
			"sub-repo: the agent then launches in --cwd and the worktree rides into its " +
			"welcome message. The checkout itself runs in the daemon, outside your " +
			"sandbox — a sandboxed caller proves it can write the repo instead, and " +
			"need not be able to write the folder holding the repo. " +
			"\n\n" +
			"Default resolution. Each launch field (--harness, --model, --effort, " +
			"--sandbox, --sandbox-impl, --ask-for-approval, --ask-user-question-timeout) is resolved " +
			"independently through this precedence, highest first:\n" +
			"  1. the explicit flag\n" +
			"  2. --profile (a saved spawn profile you name)\n" +
			"  3. the group's default spawn profile\n" +
			"  4. the global (dashboard) default spawn profile\n" +
			"  5. the harness's own default\n" +
			"For an agent caller, a posture left unset through the profile chain may be " +
			"narrowed from the harness default to the caller's own same-harness posture; " +
			"the resolved launch notes disclose that adjustment. Explicit and profile-set " +
			"postures are never silently narrowed. " +
			"The harness is resolved through that full chain FIRST; model and other " +
			"launch fields are then validated against it. An incompatible explicit " +
			"flag is a loud error with matching --harness/--model guidance. An " +
			"incompatible field from a lower profile tier is ignored, falls through " +
			"to the next tier/default, and is disclosed in the resolved-shape echo. " +
			"A spawn profile carries its OWN harness, so an unset --harness is NOT the " +
			"same as claude: if a default profile at tier 3 or 4 selects codex, a " +
			"no-flag spawn lands on codex (and that profile's model). When a policy " +
			"requires a specific vendor/model, pass explicit --harness + --model (or a " +
			"--profile that pins them) rather than relying on the default. The spawn " +
			"output echoes the resolved Harness/Model/Effort and where each came from; " +
			"inspect the defaults up front with `tclaude agent profiles default show` " +
			"and `tclaude agent groups ls` (PROFILE column). " +
			"\n\n" +
			"Requires `agent.spawn`, or `groups.members.spawn` for the group (default: human-only).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *SpawnParams, cmd *cobra.Command) error {
			// Environment is a non-splitting StringArray: values may contain commas.
			boa.GetParamT(ctx, &p.Environment).SetNoFlag(true)
			cmd.Flags().StringArrayVar(&p.Environment, "env", nil, "Process environment NAME=value. Repeatable; values may contain commas or '='. Explicit values override profile and group values.")
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			boa.GetParamT(ctx, &p.Profile).SetAlternativesFunc(completeSpawnProfileNames)
			return nil
		},
		RunFunc: func(p *SpawnParams, cmd *cobra.Command, _ []string) {
			// Boa initializes parameters before Cobra finishes parsing flags.
			// Presence must therefore be sampled here, after parsing, so an
			// explicit false remains distinguishable from omission.
			recordSpawnFlagPresence(p, cmd)
			if p.FromSnapshot != "" || cmd.Flags().Changed("count") {
				os.Exit(runSpawnFromSnapshot(p, cmd, cliStdout, cliStderr))
			}
			_, rc := RunSpawn(p, cliStdout, cliStderr, os.Stdin)
			os.Exit(rc)
		},
	}.ToCobra()
}

func recordSpawnFlagPresence(p *SpawnParams, cmd *cobra.Command) {
	if p == nil || cmd == nil {
		return
	}
	p.codexAppServerSpecified = cmd.Flags().Changed("codex-app-server")
}

// resolvedSpawnFields holds the per-field spawn values after a --profile has
// been folded under the CLI's explicit flags. It is the CLI-side twin of the
// dashboard's applyProfileToSpawnForm: an explicit flag wins; a field the flag
// left blank takes the profile's value; a field neither sets stays blank, for
// the daemon to fill from the group default profile, global default profile,
// then the harness default.
// Pure data — RunSpawn validates these against the resolved harness and builds
// the agentwire.SpawnRequest from them.
type resolvedSpawnFields struct {
	Harness                string
	Model                  string
	ModelProxy             string
	Effort                 string
	Sandbox                string
	SandboxImpl            string
	AskUserQuestionTimeout string
	AutoCompactWindow      string
	ContextWindowMax       int64
	Approval               string
	ToolGovernance         string

	Name           string
	Role           string
	RoleRef        string
	RoleRefs       []string
	Descr          string
	InitialMessage string

	AutoReview bool
	TrustDir   bool
	AutoFocus  bool

	IsOwner             bool
	PermissionOverrides map[string]db.PermissionOverride
	// Deliberately NO ContextFeatures here. The CLI does not fold a --profile's
	// trims into the request: it sends its own map or nothing, and lets the
	// daemon's tier stack resolve the named profile (the same reason
	// remote_control is not folded in). A field here would imply otherwise.

	// IncludeGroupContext is tri-state on the wire: nil = default (the daemon
	// includes the group context), &false = exclude. --no-group-context forces
	// &false; else the profile's value; else nil.
	IncludeGroupContext *bool
}

// harnessEquivalent reports whether two explicit harness names refer to the
// same harness. Callers handle a blank profile harness separately: it is
// harness-neutral and its fields are validated against the harness selected by
// a lower resolution tier at spawn time.
func harnessEquivalent(a, b string) bool {
	return strings.TrimSpace(a) == strings.TrimSpace(b)
}

// mergeProfileIntoSpawn folds a spawn profile's fields under the CLI's explicit
// flags, mirroring the dashboard's client-side pre-fill (JOH-210). Precedence,
// per field: explicit flag > profile > blank. The daemon then fills a still-
// blank field from the group's default profile, then the global profile, then
// the harness default — so the intended order is flag > --profile > group >
// global > harness. This holds for sandbox/approval too: the CLI VALIDATES those without
// applying the harness default (see RunSpawn), so an omitted flag reaches the
// daemon still blank and the group-default-profile layer applies uniformly
// across all launch fields, not just harness/model/effort. An explicit
// `inherit` is carried through as a first-class value the daemon won't override.
//
// The launch fields (harness/model/effort/sandbox/approval/auto_review/
// trust_dir) are inherited ONLY when the effective harness matches the
// profile's — the same gate handleGroupSpawn applies to a group default
// profile. A spawn that pins a *different* --harness brings its own launch
// config (validated against that harness); copying the profile's foreign model/
// sandbox over it would just 400 at validation. A blank --harness adopts the
// profile's. Identity fields (name/role/role_ref/descr/initial_message) and the harness-
// agnostic toggles (auto_focus, include_group_context, is_owner,
// permission_overrides) are inherited regardless of harness.
//
// Those last two groups are now belt AND braces: the daemon resolves identity,
// auto_focus, is_owner and permission_overrides down the same tier stack, so a
// caller that only names a profile gets them too. Merging them here still
// matters, because it is what lets an explicit CLI flag outrank them — a field
// this merge leaves blank is omitted from the request, and an omitted field is
// exactly what invites the daemon's lower tiers to speak.
//
// Three profile fields are deliberately NOT applied here:
//   - remote_control: the CLI can't see the group's remote-control policy, which
//     must win over a profile default (JOH-262), and the wire carries
//     RemoteControl as an authoritative *bool with no "soft default" channel.
//     Leaving it nil is what lets the daemon resolve it under that policy; use
//     the explicit --remote-control flag to arm it regardless.
//   - auto_memory: likewise carried as an authoritative *bool. Leaving it nil
//     here is what lets the daemon's profile tiers resolve it; the CLI's
//     --auto-memory flag sets it explicitly when the caller wants to force it.
//   - sync_worktree: CLI worktrees are flag-driven (--worktree <branch>) and a
//     profile carries no branch, so the toggle has nothing to act on here.
//
// The bool toggles (auto_review, auto_focus) are opt-in-only on the CLI: a
// profile's true is honoured, but a plain-bool flag can't distinguish "unset"
// from an explicit false, so there is no CLI way to force a profile's true back
// off. That asymmetry mirrors the plain-flag surface, not a precedence bug.
//
// explicitMessage is the already-resolved --initial-message / --file body (the
// profile fills it only when the caller passed none). prof may be nil (no
// --profile), making this a faithful pass-through of the flags.
func mergeProfileIntoSpawn(p *SpawnParams, explicitMessage string, prof *profileJSON) resolvedSpawnFields {
	// pick returns the explicit flag when set, else the profile's value (only
	// when a profile is present), else blank.
	pick := func(flag, profile string) string {
		if v := strings.TrimSpace(flag); v != "" {
			return v
		}
		if prof != nil {
			return strings.TrimSpace(profile)
		}
		return ""
	}

	out := resolvedSpawnFields{
		AutoReview:     p.AutoReview,
		TrustDir:       p.TrustDir,
		AutoFocus:      p.AutoFocus,
		InitialMessage: explicitMessage,
	}

	// Identity fields — harness-agnostic, always inherited (flag wins).
	out.Name = pick(p.Name, profStr(prof, func(pf *profileJSON) string { return pf.AgentName }))
	out.Role = pick(p.Role, profStr(prof, func(pf *profileJSON) string { return pf.Role }))
	if strings.TrimSpace(p.RoleRef) != "" {
		out.RoleRefs = []string{strings.TrimSpace(p.RoleRef)}
	} else if prof != nil {
		out.RoleRefs = append([]string(nil), prof.RoleRefs...)
		if len(out.RoleRefs) == 0 && strings.TrimSpace(prof.RoleRef) != "" {
			out.RoleRefs = []string{strings.TrimSpace(prof.RoleRef)}
		}
	}
	if len(out.RoleRefs) > 0 {
		out.RoleRef = out.RoleRefs[0]
	}
	out.Descr = pick(p.Descr, profStr(prof, func(pf *profileJSON) string { return pf.Descr }))
	if out.InitialMessage == "" && prof != nil {
		out.InitialMessage = strings.TrimSpace(prof.InitialMessage)
	}

	// Launch fields — inherited only when the effective harness matches the
	// profile's (or the caller pinned no --harness, adopting the profile's).
	profLaunch := prof != nil && (strings.TrimSpace(p.Harness) == "" ||
		strings.TrimSpace(prof.Harness) == "" || harnessEquivalent(p.Harness, prof.Harness))
	if profLaunch {
		out.Harness = pick(p.Harness, prof.Harness)
		out.Model = pick(p.Model, prof.Model)
		out.Effort = pick(p.Effort, prof.Effort)
		out.Sandbox = pick(p.Sandbox, prof.Sandbox)
		out.AskUserQuestionTimeout = pick(p.AskUserQuestionTimeout, prof.AskUserQuestionTimeout)
		out.AutoCompactWindow = pick(p.AutoCompactWindow, prof.AutoCompactWindow)
		out.ContextWindowMax = p.ContextWindowMax
		if out.ContextWindowMax == 0 {
			out.ContextWindowMax = prof.ContextWindowMax
		}
		out.SandboxImpl = pick(p.SandboxImpl, prof.SandboxImplementation)
		out.Approval = pick(p.Approval, prof.Approval)
		out.ToolGovernance = pick(p.ToolGovernance, prof.ToolGovernance)
		if !out.AutoReview && prof.AutoReview != nil {
			out.AutoReview = *prof.AutoReview
		}
		if !out.TrustDir && prof.TrustDir != nil {
			out.TrustDir = *prof.TrustDir
		}
	} else {
		out.Harness = strings.TrimSpace(p.Harness)
		out.Model = strings.TrimSpace(p.Model)
		out.Effort = strings.TrimSpace(p.Effort)
		out.Sandbox = strings.TrimSpace(p.Sandbox)
		out.AskUserQuestionTimeout = strings.TrimSpace(p.AskUserQuestionTimeout)
		out.AutoCompactWindow = strings.TrimSpace(p.AutoCompactWindow)
		out.ContextWindowMax = p.ContextWindowMax
		out.SandboxImpl = strings.TrimSpace(p.SandboxImpl)
		out.Approval = strings.TrimSpace(p.Approval)
		out.ToolGovernance = strings.TrimSpace(p.ToolGovernance)
	}

	// Harness-agnostic toggles / access — inherited from the profile regardless
	// of harness (flag / presence wins).
	if prof != nil {
		if !out.AutoFocus && prof.AutoFocus != nil {
			out.AutoFocus = *prof.AutoFocus
		}
		if prof.IsOwner != nil {
			out.IsOwner = *prof.IsOwner
		}
		if len(prof.PermissionOverrides) > 0 {
			out.PermissionOverrides = prof.PermissionOverrides
		}
	}

	// Group context: --no-group-context forces exclude; else the profile's
	// include/exclude default; else nil (the daemon includes by default).
	switch {
	case p.NoGroupContext:
		no := false
		out.IncludeGroupContext = &no
	case prof != nil && prof.IncludeGroupDefaultContext != nil:
		v := *prof.IncludeGroupDefaultContext
		out.IncludeGroupContext = &v
	}

	return out
}

// profStr safely reads a string field from a possibly-nil profile.
func profStr(prof *profileJSON, get func(*profileJSON) string) string {
	if prof == nil {
		return ""
	}
	return get(prof)
}

// validateSpawnModel adds the resolved harness and an actionable correction to
// the catalog's detailed error. Spawn callers should never have to infer that
// an unset harness resolved through a profile chain before rejecting a model.
func validateSpawnModel(h *harness.Harness, model string) (string, error) {
	validated, err := h.Models.ValidateModel(model)
	if err == nil {
		return validated, nil
	}
	other := "codex"
	if h.Name == "codex" {
		other = harness.DefaultName
	}
	return "", fmt.Errorf("model %q is not valid for %s; pass --harness %s or a matching --model: %w",
		strings.TrimSpace(model), h.Name, other, err)
}

// RunSpawn drives `tclaude agent spawn`. Returns the daemon's response
// (nil on failure) alongside an exit code for the CLI wrapper. Flow
// tests use the returned response to assert what the user would see
// printed; the CLI wrapper just propagates the exit code. stdin backs
// `--file -` (read the brief from a pipe).
func RunSpawn(p *SpawnParams, stdout, stderr io.Writer, stdin io.Reader) (*agentwire.SpawnResponse, int) {
	r := &spawnRun{p: p, stdout: stdout, stderr: stderr, stdin: stdin}
	if p.JSON {
		r.jsonOut, r.stdout = stdout, stderr
	}
	if !r.refuseFlagConflicts() {
		return r.spawned, r.exitCode
	}
	if !r.readBrief() {
		return r.spawned, r.exitCode
	}
	if !r.resolveTimeouts() {
		return r.spawned, r.exitCode
	}
	if !r.requireDaemonAndGroup() {
		return r.spawned, r.exitCode
	}
	if !r.foldProfile() {
		return r.spawned, r.exitCode
	}
	if !r.collectLaunchFields() {
		return r.spawned, r.exitCode
	}
	if !r.checkLaunchModes() {
		return r.spawned, r.exitCode
	}
	if !r.gateHarnessFeatures() {
		return r.spawned, r.exitCode
	}
	if !r.buildRequest() {
		return r.spawned, r.exitCode
	}
	if !r.applyFlagOverrides() {
		return r.spawned, r.exitCode
	}
	if !r.prepareWorktree() {
		return r.spawned, r.exitCode
	}
	if !r.runNonInteractive() {
		return r.spawned, r.exitCode
	}
	if !r.send() {
		return r.spawned, r.exitCode
	}
	r.report()
	return r.spawned, r.exitCode
}

// spawnRun is one `tclaude agent spawn`, built up step by step by RunSpawn.
// Each step that ends the spawn sets its answer and returns false.
type spawnRun struct {
	p                     *SpawnParams
	stdout                io.Writer
	stderr                io.Writer
	stdin                 io.Reader
	explicitMessage       string
	timeoutSeconds        int
	runTimeoutSeconds     int64
	sandboxDeny           []string
	prof                  *profileJSON
	merged                resolvedSpawnFields
	initialMessage        string
	name                  string
	ask                   time.Duration
	effort                string
	model                 string
	harnessBuiltinMode    string
	approvalPolicy        string
	toolGovernance        string
	askTimeout            string
	autoCompactWindow     string
	contextWindowMax      int64
	sandboxImpl           string
	autoReview            bool
	trustDir              bool
	remoteControl         bool
	autoMemory            bool
	peerMessaging         bool
	copilotAPI            bool
	codexAppServer        bool
	fastMode              string
	contextFeatures       map[string]string
	contextFeaturesSet    bool
	relaunchPolicy        map[string]string
	clientHarness         string
	validationHarness     string
	validateMergedProfile bool
	// h is the catalog a known harness's flags are checked against, and
	// validationFields the fields checked: the flags, or the merged profile.
	h                *harness.Harness
	validationFields resolvedSpawnFields
	callerCwd        string
	cwd              string
	jsonOut          io.Writer // for --json; stdout is stderr then
	req              agentwire.SpawnRequest
	createdWorktree  string
	gitOutcome       agentwire.GitOutcome // what did not run or failed when the worktree was made
	discardWorktree  string
	resp             agentwire.SpawnResponse
	// spawned and exitCode are RunSpawn's answer: the daemon's response, nil on
	// failure, and the CLI's exit code.
	spawned  *agentwire.SpawnResponse
	exitCode int
}

// refuseFlagConflicts refuses, before the daemon is asked, flags that
// contradict each other or need another, the first one tripped answering.
func (r *spawnRun) refuseFlagConflicts() bool {
	if r.p.JSON && r.p.NonInteractive {
		fmt.Fprintln(r.stderr, "Error: --json is not supported with --non-interactive")
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}
	if r.p.GroupContext && !r.p.NonInteractive {
		fmt.Fprintln(r.stderr, "Error: --group-context requires --non-interactive")
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}
	if r.p.GroupContext && r.p.NoGroupContext {
		fmt.Fprintln(r.stderr, "Error: --group-context and --no-group-context are mutually exclusive")
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}
	if !r.p.NonInteractive && strings.TrimSpace(r.p.Harness) == harness.ShellName &&
		(r.p.InitialMessage != "" || r.p.File != "") {
		fmt.Fprintln(r.stderr, "Error: --harness shell requires --non-interactive with --initial-message or --file")
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}
	if r.p.NonInteractive {
		if strings.TrimSpace(r.p.InitialMessage) == "" && strings.TrimSpace(r.p.File) == "" && len(r.p.Prompts) == 0 {
			fmt.Fprintln(r.stderr, "Error: --non-interactive requires --initial-message, --file or --prompt")
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		if invalid := nonInteractiveUnsupportedOption(r.p); invalid != "" {
			fmt.Fprintf(r.stderr, "Error: %s is not supported with --non-interactive\n", invalid)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
	}
	if r.p.IUnderstandBreakGlassRisk {
		fmt.Fprintln(r.stderr, "Error:", breakGlassFlagRemoved())
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}
	if r.p.OmitSandboxProfiles && strings.TrimSpace(r.p.SandboxProfile) != "" {
		fmt.Fprintln(r.stderr, "Error: --omit-sandbox-profiles and --sandbox-profile are mutually exclusive")
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}
	if r.p.OmitSandboxProfiles && len(r.p.SandboxDeny) > 0 {
		fmt.Fprintln(r.stderr, "Error: --sandbox-deny needs the sandbox profiles --omit-sandbox-profiles leaves out")
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}
	deny, err := absoluteSandboxDenyPaths(r.p.SandboxDeny)
	if err != nil {
		fmt.Fprintln(r.stderr, "Error:", err)
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}
	r.sandboxDeny = deny
	if r.p.Owner && r.p.NoOwner {
		fmt.Fprintln(r.stderr, "Error: --owner and --no-owner are mutually exclusive")
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}
	// --worktree-base / --worktree-repo are modifiers of --worktree;
	// rejecting them up front beats silently ignoring a flag the user
	// expected to take effect.
	if strings.TrimSpace(r.p.Worktree) == "" {
		if strings.TrimSpace(r.p.WorktreeBase) != "" {
			fmt.Fprintln(r.stderr, "Error: --worktree-base requires --worktree")
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		if strings.TrimSpace(r.p.WorktreeRepo) != "" {
			fmt.Fprintln(r.stderr, "Error: --worktree-repo requires --worktree")
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
	}
	return true
}

// readBrief reads --initial-message or --file (from stdin for -), with the
// size cap on an explicit brief.
func (r *spawnRun) readBrief() bool {
	rawMessage, rc := resolveBodyInput(r.p.InitialMessage, r.p.File, "--initial-message", r.stdin, r.stderr)
	if rc != rcOK {
		r.spawned, r.exitCode = nil, rc
		return false
	}
	// Cap-check the explicitly-provided brief up front (fail-fast, no daemon
	// needed). A profile-sourced brief was validated at save; the merged result
	// is re-checked below once the profile is folded in.
	r.explicitMessage = strings.TrimSpace(rawMessage)
	if !isValidInitialMessage(r.explicitMessage) {
		fmt.Fprintf(r.stderr, "Error: REJECTED. --initial-message must be at most %d characters.\n", agentwire.MaxInitialMessageBytes)
		fmt.Fprintln(r.stderr, "Newlines and tabs are allowed (the brief is delivered to the agent's")
		fmt.Fprintln(r.stderr, "inbox, not typed into its pane), but other control characters are not.")
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}
	return true
}

// resolveTimeouts reads --timeout into the startup budget, and for a
// non-interactive spawn the run budget.
func (r *spawnRun) resolveTimeouts() bool {
	r.timeoutSeconds = 30
	r.runTimeoutSeconds = int64(0)
	if r.p.NonInteractive {
		r.runTimeoutSeconds = 3600
	}
	if r.p.Timeout != "" {
		d, err := parseDurationDays(r.p.Timeout)
		if err != nil || d <= 0 {
			fmt.Fprintf(r.stderr, "Error: invalid --timeout %q\n", r.p.Timeout)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		if r.p.NonInteractive {
			r.runTimeoutSeconds = int64(d.Seconds())
			if r.runTimeoutSeconds < 1 {
				r.runTimeoutSeconds = 1
			}
		} else {
			// Cap mirrors the daemon's 5-minute hard limit.
			secs := int(d.Seconds())
			if secs > 300 {
				secs = 300
			}
			r.timeoutSeconds = secs
		}
	}
	return true
}

// requireDaemonAndGroup needs a reachable daemon and a group to spawn into.
func (r *spawnRun) requireDaemonAndGroup() bool {
	if rc := RequireDaemonOrExit(r.stderr); rc != rcOK {
		r.spawned, r.exitCode = nil, rc
		return false
	}
	if r.p.Group == "" {
		group, rc := implicitSpawnGroup(r.stderr)
		if rc != rcOK {
			r.spawned, r.exitCode = nil, rc
			return false
		}
		r.p.Group = group
	}

	return true
}

// foldProfile fetches a named --profile and folds it under the flags, then
// checks the merged brief and validates or normalizes --name.
func (r *spawnRun) foldProfile() bool {
	// Fetch the named --profile (reads are open on the daemon) so its saved
	// fields can pre-fill any blank the flags left. Only when --profile is set.
	if strings.TrimSpace(r.p.Profile) != "" {
		var frc int
		if r.prof, frc = fetchSpawnProfile(strings.TrimSpace(r.p.Profile), r.stderr); frc != rcOK {
			r.spawned, r.exitCode = nil, frc
			return false
		}
		if profileDisabledValue(r.prof) {
			fmt.Fprintf(r.stderr, "Error: spawn profile %q is disabled: %s\n", r.prof.Name, r.prof.DisabledReason)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
	}
	// Fold the profile under the explicit flags (flag > profile > blank). The
	// daemon then fills any still-blank launch field from the group's default
	// profile, global default profile, then the harness default.
	r.merged = mergeProfileIntoSpawn(r.p, r.explicitMessage, r.prof)

	// Effective brief: an explicit one was cap-checked above; a profile one was
	// validated at save (buildProfileFromJSON runs the same isValidInitialMessage
	// gate), so this re-check is belt-and-suspenders — it defends any future
	// profile-sourced brief that reaches here unvalidated.
	r.initialMessage = r.merged.InitialMessage
	if !isValidInitialMessage(r.initialMessage) {
		fmt.Fprintf(r.stderr, "Error: REJECTED. the profile's initial message must be at most %d characters, "+
			"with no control characters other than newlines and tabs.\n", agentwire.MaxInitialMessageBytes)
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}

	// Validate the effective --name (the flag, else the profile's agent_name)
	// client-side so a bad name fails fast with a clear message. An empty name
	// is fine (the agent gets an auto-generated label); a non-empty one must be
	// a safe token. When config's agent.spawn_name_normalize is on (the default)
	// a bad name is coerced to the safe charset — the same way the dashboard
	// modal does — else it is rejected. The daemon re-validates/normalizes
	// server-side (handleGroupSpawn) as the authoritative backstop.
	r.name = strings.TrimSpace(r.merged.Name)
	if r.p.NonInteractive {
		// A profile's agent_name has no one-shot recipient; only an explicit
		// --name applies, and it names the one-shot's tmux session.
		r.name = strings.TrimSpace(r.p.Name)
	}
	if !agentwire.IsValidSpawnName(r.name) {
		if cfg, _ := config.Load(); cfg.SpawnNameNormalizeEnabled() {
			r.name = agentwire.NormalizeSpawnName(r.name)
		}
	}
	if !agentwire.IsValidSpawnName(r.name) {
		fmt.Fprintf(r.stderr, "Error: REJECTED. --name must be 1-%d characters from [A-Za-z0-9_-]\n", agentwire.MaxSpawnNameLen)
		fmt.Fprintln(r.stderr, "(letters, digits, underscore, dash) — no spaces, punctuation, or unicode.")
		fmt.Fprintln(r.stderr, "Pick a name that uses only the allowed characters.")
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}

	return true
}

// collectLaunchFields reads --ask-human and the raw launch flags, parses
// --context-features and the relaunch policy, and picks the harness the flags
// are checked against, if one is known.
func (r *spawnRun) collectLaunchFields() bool {
	var err error
	r.ask, err = ParseAskHuman(r.p.AskHuman)
	if err != nil {
		fmt.Fprintf(r.stderr, "Error: %v\n", err)
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}
	// Harness-dependent validation is fail-fast only when the client knows the
	// harness: an explicit --harness, or a named --profile that carries one.
	// Otherwise group/global defaults can still select the vendor, so keep the
	// raw launch fields on the wire and let the authoritative daemon resolve the
	// full chain before validating them against the selected catalog.
	r.effort = strings.TrimSpace(r.p.Effort)
	r.model = strings.TrimSpace(r.p.Model)
	r.harnessBuiltinMode = strings.TrimSpace(r.p.Sandbox)
	r.approvalPolicy = strings.TrimSpace(r.p.Approval)
	r.toolGovernance = strings.TrimSpace(r.p.ToolGovernance)
	r.askTimeout = strings.TrimSpace(r.p.AskUserQuestionTimeout)
	r.autoCompactWindow = strings.TrimSpace(r.p.AutoCompactWindow)
	// Like every launch field above, only the flag goes on the wire: the
	// daemon resolves the named --profile itself, and a value folded in here
	// would be recorded as the caller's explicit choice.
	r.contextWindowMax = r.p.ContextWindowMax
	r.sandboxImpl = strings.TrimSpace(r.p.SandboxImpl)
	r.autoReview = r.p.AutoReview
	r.trustDir = r.p.TrustDir
	r.remoteControl = r.p.RemoteControl
	r.autoMemory = r.p.AutoMemory
	r.peerMessaging = r.p.PeerMessaging
	r.copilotAPI = r.p.CopilotAPI
	r.codexAppServer = r.p.CodexAppServer
	r.fastMode = strings.TrimSpace(r.p.FastMode)
	// --context-features is tri-state on the wire: unset leaves the map nil so the
	// daemon's profile tier stack still speaks, while an explicit `none` sends an
	// empty (non-nil) map, which is how the CLI says "ignore the profile, trim
	// nothing". Everything else parses as a slug list.
	r.contextFeaturesSet = strings.TrimSpace(r.p.ContextFeatures) != ""
	if r.contextFeaturesSet {
		if strings.EqualFold(strings.TrimSpace(r.p.ContextFeatures), "none") {
			r.contextFeatures = map[string]string{}
		} else {
			parsed, parseErr := harness.ParseContextFeatures(r.p.ContextFeatures)
			if parseErr != nil {
				fmt.Fprintf(r.stderr, "Error: %v\n", parseErr)
				r.spawned, r.exitCode = nil, rcInvalidArg
				return false
			}
			if parsed == nil {
				parsed = map[string]string{}
			}
			r.contextFeatures = parsed
		}
	}
	var relaunchErr error
	r.relaunchPolicy, relaunchErr = relaunchPolicyFromFlags(r.p.RelaunchPolicy, r.p.RelaunchPolicyFile)
	if relaunchErr != nil {
		fmt.Fprintf(r.stderr, "Error: %v\n", relaunchErr)
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}
	r.clientHarness = strings.TrimSpace(r.p.Harness)
	r.validationHarness = r.clientHarness
	r.validateMergedProfile = false
	if r.validationHarness == "" && r.prof != nil && strings.TrimSpace(r.prof.Harness) != "" {
		r.validationHarness = strings.TrimSpace(r.prof.Harness)
		r.validateMergedProfile = true
	}
	return true
}

// checkLaunchModes checks the launch modes against a known harness's
// catalog: effort, model, sandbox, approval, tools, the ask timeout,
// auto-compact, the context window and the sandbox implementation.
func (r *spawnRun) checkLaunchModes() bool {
	var err error
	if r.validationHarness != "" {
		// The daemon enforces the experimental opt-in; this process may not
		// see the operator's config from inside a sandbox.
		var resolveErr error
		r.h, resolveErr = harness.ResolveSpawnCatalog(r.validationHarness)
		if resolveErr != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", resolveErr)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		r.validationFields = resolvedSpawnFields{
			ModelProxy: r.p.ModelProxy, Model: r.p.Model, Effort: r.p.Effort, Sandbox: r.p.Sandbox,
			Approval: r.p.Approval, ToolGovernance: r.p.ToolGovernance,
			AskUserQuestionTimeout: r.p.AskUserQuestionTimeout,
			AutoCompactWindow:      r.p.AutoCompactWindow,
			ContextWindowMax:       r.p.ContextWindowMax,
			SandboxImpl:            r.p.SandboxImpl,
			AutoReview:             r.p.AutoReview,
			TrustDir:               r.p.TrustDir,
		}
		if r.validateMergedProfile {
			r.validationFields = r.merged
		}
		if _, err = r.h.Models.ValidateEffort(r.validationFields.Effort); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		if _, err = validateSpawnModel(r.h, r.validationFields.Model); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		// Validate --sandbox (an explicit value / an inherited profile value) but do
		// NOT apply the harness default here: a blank stays blank so the daemon's
		// group-default-profile overlay can still fill it before the daemon applies
		// the secure default (harness.ResolveHarnessBuiltinMode) + the cwd-safety guard
		// server-side. Applying the default client-side would resolve an omitted
		// --sandbox to a concrete mode and pre-empt that overlay, so an agent spawned
		// into a group whose default profile sets a sandbox would silently ignore it.
		// An explicit `inherit` is carried through verbatim (a first-class sentinel)
		// so the daemon won't let a profile override it. A mode for a harness with no
		// launch sandbox flag is still rejected fast here.
		if _, err = harness.ValidateHarnessBuiltinMode(r.h, r.validationFields.Sandbox); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		// Validate --ask-for-approval the same way, and for the same reason: a blank
		// defers to the daemon's group-default overlay + non-escalating default
		// (Codex: never — what keeps the detached, unattended pane from deadlocking on
		// an approval prompt, JOH-200), applied server-side by ResolveApprovalPolicy;
		// an explicit `inherit` is preserved; a policy for a harness with no launch
		// approval flag is rejected fast here.
		if _, err = harness.ValidateApprovalPolicy(r.h, r.validationFields.Approval); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		if _, err = harness.ValidateToolGovernance(r.h, r.validationFields.ToolGovernance); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		// Resolve --ask-user-question-timeout: a Claude-Code-only settings.json
		// override (never|60s|5m|10m), so a value for a harness with no
		// AskUserQuestion dialog (Codex) fails fast here. inherit/blank → "" (no
		// override). The daemon re-validates server-side.
		if _, err = harness.ResolveAskTimeoutMode(r.h, r.validationFields.AskUserQuestionTimeout); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		// Resolve --auto-compact-window the same way: a Claude-Code-only env knob,
		// so a value for a harness without it fails fast here, as does an
		// unparseable or out-of-range token count. The daemon re-validates and
		// re-normalizes server-side.
		if _, err = harness.ResolveAutoCompactWindow(r.h, r.validationFields.AutoCompactWindow); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		if _, err = harness.ResolveCopilotContextWindow(r.h, r.validationFields.ContextWindowMax); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		// Fail fast on a --sandbox-impl the value enum or this harness rejects.
		// Only those two: whether the HOST can run tclaude-layer is deliberately
		// not asked here. The daemon owns that gate, runs it live at the spawn
		// boundary, and refuses naming the missing capability — a client-side
		// probe would answer for a machine that need not be this one, and a
		// second opinion that can disagree with the authority is worse than none.
		if _, err = session.ValidateSandboxImplementation(r.h, r.validationFields.SandboxImpl); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
	}
	return true
}

// gateHarnessFeatures gates the opt-in features against a known harness,
// keeping what each gate answers, and the context features.
func (r *spawnRun) gateHarnessFeatures() bool {
	var err error
	if r.validationHarness != "" {
		// Gate the experimental --auto-review opt-in: allowed only for a harness
		// with an approvals subsystem (Codex); requesting it for claude fails fast
		// here with a clear message. The daemon re-gates server-side.
		if _, err = harness.ResolveAutoReview(r.h, r.validationFields.AutoReview); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		// Resolve the effective trust-dir (explicit --trust-dir, then a named
		// profile). false for any harness is always fine; a true for a harness
		// with no trust dialog fails fast here. The daemon re-gates server-side.
		if _, err = harness.ResolveTrustDir(r.h, r.validationFields.TrustDir); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		// Gate --remote-control: arming Remote Access at launch is a Claude Code
		// feature, so requesting it for a harness without it (Codex) fails fast here
		// with a clear message. The daemon re-gates server-side. See JOH-258.
		if r.remoteControl, err = harness.ResolveRemoteControl(r.h, r.p.RemoteControl); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		// Gate --auto-memory the same way: only a harness with an auto-memory
		// system (Claude Code) can be asked to keep it on. The daemon re-gates
		// server-side.
		if r.autoMemory, err = harness.ResolveAutoMemory(r.h, &r.p.AutoMemory); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		// Gate --peer-messaging the same way: only a harness with a
		// cross-session messaging system (Claude Code) can be asked to keep it
		// on. The daemon re-gates server-side.
		if r.peerMessaging, err = harness.ResolvePeerMessaging(r.h, &r.p.PeerMessaging); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		// Gate --copilot-api the same way: only a harness with an API-backed mode
		// (Copilot) can be asked for one. The daemon re-gates server-side.
		if r.copilotAPI, err = harness.ResolveCopilotAPI(r.h, &r.p.CopilotAPI); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		if r.codexAppServer, err = harness.ResolveCodexAppServer(r.h, &r.p.CodexAppServer); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		if r.fastMode, err = harness.ResolveFastModeFlag(r.h, r.fastMode); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
		// Gate --context-features the same way: unknown slugs, bad states, and
		// trims asked of a harness with no steerable startup context all fail fast
		// here with a clear message. The daemon re-gates server-side. When the flag
		// is absent, validate the profile's map instead (the profile is what would
		// then decide) so a bad saved profile is caught here too.
		featuresToCheck := r.contextFeatures
		if !r.contextFeaturesSet && r.validateMergedProfile && r.prof != nil {
			featuresToCheck = r.prof.ContextFeatures
		}
		if _, err = harness.ResolveContextFeatures(r.h, featuresToCheck); err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			r.spawned, r.exitCode = nil, rcInvalidArg
			return false
		}
	}
	return true
}

// buildRequest builds the spawn request from the flags, the caller's
// directory and the environment.
func (r *spawnRun) buildRequest() bool {
	var err error
	// A blank cwd stays blank: only the daemon can see the group's default.
	r.callerCwd, _ = os.Getwd()
	r.cwd = callerRelativePath(r.p.Cwd, r.callerCwd)

	environment, err := parseEnvironmentFlags(r.p.Environment)
	if err != nil {
		fmt.Fprintf(r.stderr, "Error: %v\n", err)
		r.spawned, r.exitCode = nil, rcInvalidArg
		return false
	}

	r.req = agentwire.SpawnRequest{
		NoQueue:             r.p.NoQueue,
		NonInteractive:      r.p.NonInteractive,
		RunTimeoutSeconds:   r.runTimeoutSeconds,
		Environment:         environment,
		Profile:             strings.TrimSpace(r.p.Profile),
		SandboxProfile:      strings.TrimSpace(r.p.SandboxProfile),
		OmitSandboxProfiles: r.p.OmitSandboxProfiles,
		SandboxDeny:         r.sandboxDeny,
		UsageProfiles:       trimmedNonEmpty(r.p.UsageProfiles),
		HarnessConfig:       strings.TrimSpace(r.p.HarnessConfig),
		Name:                r.name,
		// Roles are launch fields: the flags only, as above.
		Role:                   strings.TrimSpace(r.p.Role),
		RoleRef:                strings.TrimSpace(r.p.RoleRef),
		RoleRefs:               trimmedNonEmpty([]string{r.p.RoleRef}),
		Descr:                  r.merged.Descr,
		TaskURL:                strings.TrimSpace(r.p.Task),
		TaskLabel:              strings.TrimSpace(r.p.TaskLabel),
		ChatChannel:            strings.TrimSpace(r.p.ThreadIn),
		ChatThread:             strings.TrimSpace(r.p.Thread),
		InitialMessage:         r.initialMessage,
		ReplyTo:                strings.TrimSpace(r.p.ReplyTo),
		Cwd:                    r.cwd,
		CallerCwd:              r.callerCwd,
		TimeoutSeconds:         r.timeoutSeconds,
		AutoFocus:              r.merged.AutoFocus,
		Effort:                 r.effort,
		Model:                  r.model,
		ModelProxy:             r.p.ModelProxy,
		Harness:                r.clientHarness,
		HarnessBuiltinMode:     r.harnessBuiltinMode,
		SandboxImplementation:  r.sandboxImpl,
		AskUserQuestionTimeout: r.askTimeout,
		AutoCompactWindow:      r.autoCompactWindow,
		ContextWindowMax:       r.contextWindowMax,
		ApprovalPolicy:         r.approvalPolicy,
		ToolGovernance:         r.toolGovernance,
		AutoReview:             r.autoReview,
		TrustDir:               r.trustDir,
		IsOwner:                r.merged.IsOwner,
		PermissionOverrides:    r.merged.PermissionOverrides,
	}
	if r.p.NonInteractive {
		// Identity defaults on a selected profile have no one-shot recipient.
		r.req.Role, r.req.RoleRef, r.req.Descr = "", "", ""
		r.req.RoleRefs = nil
		r.req.PermissionOverrides = nil
		r.req.IsOwner = false
		r.req.AutoFocus = false
		r.req.AutoReview = false
	}
	return true
}

// applyFlagOverrides puts on the request only what a flag said: prompts,
// the owner choice, context features, the relaunch policy, the opt-in-only
// switches, fast mode and the group-context opt-out.
func (r *spawnRun) applyFlagOverrides() bool {
	// An explicit owner choice outranks the profile stack in either direction;
	// omission leaves the daemon free to resolve group/global defaults.
	if len(r.p.Prompts) > 0 {
		r.req.StatePromptRefs(r.p.Prompts)
	}
	if r.p.Owner {
		r.req.StateIsOwner(true)
	} else if r.p.NoOwner {
		r.req.StateIsOwner(false)
	}
	// Send the map only when the flag spoke. An empty-but-non-nil map is a real
	// instruction ("trim nothing") and must survive JSON, so it is set explicitly
	// rather than left to omitempty.
	if r.contextFeaturesSet {
		r.req.ContextFeatures = &r.contextFeatures
	}
	r.req.RelaunchPolicy = r.relaunchPolicy
	// The flags count as said also where the value was taken back above.
	if r.p.AutoReview {
		r.req.StateAutoReview(r.req.AutoReview)
	}
	if r.p.TrustDir {
		r.req.StateTrustDir(r.req.TrustDir)
	}
	// --remote-control is opt-in only on the CLI: send &true when the flag is set,
	// and leave the pointer nil otherwise so the daemon's group/profile
	// remote-control policy fills it (the dashboard form is the surface that sends
	// an explicit false to override an inherited default). See agentwire.SpawnRequest.RemoteControl.
	// A --profile's remote_control is deliberately NOT applied here — the CLI can't
	// see the group's remote-control policy, which must win (see mergeProfileIntoSpawn).
	if r.remoteControl {
		on := true
		r.req.RemoteControl = &on
	}
	// --auto-memory follows the same opt-in-only discipline: send &true when the
	// flag is set, leave nil otherwise so a profile default can still speak. The
	// nil case resolves to off server-side, which is the recommended posture.
	if r.autoMemory {
		on := true
		r.req.AutoMemory = &on
	}
	// --peer-messaging follows the same opt-in-only discipline, and for the same
	// reason: leaving the pointer nil is what lets a profile tier speak, and the
	// nil case resolves server-side to off — the recommended posture.
	if r.peerMessaging {
		on := true
		r.req.PeerMessaging = &on
	}
	// --copilot-api follows the same opt-in-only discipline, and for the same
	// reason: leaving the pointer nil is what lets a profile tier speak, and the
	// nil case resolves server-side to off — the unchanged send-keys path.
	if r.copilotAPI {
		on := true
		r.req.CopilotAPI = &on
	}
	if r.p.codexAppServerSpecified || r.codexAppServer {
		selected := r.codexAppServer
		r.req.CodexAppServer = &selected
	}
	if r.p.PiDrive {
		on := true
		r.req.PiDrive = &on
	}
	if r.p.NonInteractive {
		r.req.CodexAppServer = nil
		r.req.CopilotAPI = nil
	}
	if strings.TrimSpace(r.p.FastMode) != "" {
		r.req.FastMode = r.fastMode
		if r.req.FastMode == harness.FastModeInherit {
			// ResolveFastModeFlag normalizes inherit to the launch-layer empty
			// sentinel. The daemon wire must retain the literal so an explicit
			// CLI choice suppresses profile tiers rather than looking omitted.
			r.req.FastMode = "inherit"
		}
	}
	// Group context: --no-group-context forces exclude. Otherwise the pointer
	// stays nil and the daemon resolves it, from the --profile and the default
	// tiers, then includes the group context by default (every other spawn path
	// does). Only the flag goes on the wire, as for every launch field.
	if r.p.NoGroupContext {
		no := false
		r.req.IncludeGroupContext = &no
	}
	if r.p.NonInteractive {
		r.req.IncludeGroupContext = &r.p.GroupContext
	}

	return true
}

// prepareWorktree has the daemon make or reuse --worktree, and places the
// agent in it or, for a sub-repo of a monorepo, beside it.
func (r *spawnRun) prepareWorktree() bool {
	// Worktree handling. The daemon resolves the worktree — the same git
	// operation the dashboard's worktree picker performs server-side, run
	// outside the caller's sandbox (see spawn_worktree.go) — and the
	// resolved cwd / worktree_path / worktree_branch then ride the spawn
	// in the identical wire shape the dashboard sends. createdWorktree is
	// non-empty only when a fresh worktree was made (vs an existing one
	// reused), so a failed spawn can tear it back down rather than
	// leaking an orphan.
	r.createdWorktree, r.discardWorktree = "", ""
	if wt := strings.TrimSpace(r.p.Worktree); wt != "" {
		worktreeRepo := callerRelativePath(strings.TrimSpace(r.p.WorktreeRepo), r.callerCwd)
		if worktreeRepo == "" {
			worktreeRepo = r.cwd
		}
		prepared, wtErr := resolveSpawnWorktree(r.p.Group, worktreeRepo, r.callerCwd, wt, r.p.WorktreeBase, r.ask)
		if wtErr != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", wtErr)
			// The failure now comes off the wire, so it carries the
			// daemon's own classification: a permission refusal exits as
			// an auth failure, an unreachable daemon as an I/O one, and
			// only a genuinely bad branch/repo as a usage error.
			r.spawned, r.exitCode = nil, MapDaemonErrorToRC(wtErr)
			return false
		}
		wtPath := prepared.Path
		r.gitOutcome = prepared.GitOutcome
		if prepared.Created {
			r.createdWorktree, r.discardWorktree = wtPath, prepared.DiscardToken
		}
		// Clean both sides before comparing: a trailing slash or "/."
		// on --worktree-repo must not mis-classify an in-place worktree
		// (worktree-repo == cwd) as the monorepo case. A blank repo is the
		// daemon's choice of launch dir, so that is in-place too. A blank cwd
		// lands where the daemon says: this process cannot see the group's
		// default, and an older daemon does not say.
		launchDir := cmp.Or(r.cwd, prepared.LaunchDir, r.callerCwd)
		if worktreeRepo != "" && filepath.Clean(worktreeRepo) != filepath.Clean(launchDir) {
			// Monorepo sub-repo case: the agent launches in --cwd (the
			// parent) and the worktree path/branch ride into its welcome.
			r.req.WorktreePath = wtPath
			r.req.WorktreeBranch = wt
		} else {
			// Common case: the agent launches inside the worktree.
			r.req.Cwd = wtPath
		}
	}

	return true
}

// runNonInteractive runs a non-interactive spawn to its end, tearing down a
// worktree made for it if it fails, and relays what it printed.
func (r *spawnRun) runNonInteractive() bool {
	if r.p.NonInteractive {
		var result nonInteractiveSpawnResponse
		err := DaemonRequestWithWriteProof(http.MethodPost, "/v1/groups/"+r.p.Group+"/spawn",
			func(token string) any { r.req.WriteProofToken = token; return r.req }, &result,
			agentwire.DaemonOpts{Timeout: time.Duration(r.runTimeoutSeconds+30) * time.Second, AskHuman: r.ask})
		if err != nil {
			fmt.Fprintf(r.stderr, "Error: %v\n", err)
			if r.createdWorktree != "" {
				undoSpawnWorktree(r.stderr, r.createdWorktree, r.discardWorktree, "spawn", r.ask)
			}
			r.spawned, r.exitCode = nil, MapDaemonErrorToRC(err)
			return false
		}
		_, _ = io.WriteString(r.stdout, result.Stdout)
		_, _ = io.WriteString(r.stderr, result.Stderr)
		for _, note := range result.Notes {
			fmt.Fprintf(r.stderr, "Note: %s\n", note)
		}
		r.spawned, r.exitCode = nil, result.ExitCode
		return false
	}
	return true
}

// send asks the daemon for the spawn, answering its write-proof challenge,
// and on a failure tears down a worktree made for it unless the session may
// still be coming up in it.
func (r *spawnRun) send() bool {
	if r.ask > 0 {
		// --ask-human is an authorization fallback, not a blanket trust-root
		// override. An owner/already-granted caller may reach a later lineage
		// denial without any popup being opened, so do not claim a human request
		// is pending before the daemon has actually needed one.
		fmt.Fprintf(r.stdout, "Human approval may be requested if authorization is needed (timeout %s).\n", r.ask)
	}
	path := "/v1/groups/" + r.p.Group + "/spawn"
	// DaemonRequestWithWriteProof transparently answers the daemon's dir
	// write-proof challenge (see writeproof.go): when the caller is a
	// sandboxed agent, the daemon requires proof that this process can itself
	// write in the spawn dirs before it launches an agent with write access
	// there. The proof file creation runs inside the caller's own sandbox,
	// which is exactly the capability being proven.
	spawnReq := func(writeProofToken string) any {
		r.req.WriteProofToken = writeProofToken
		return r.req
	}
	if err := DaemonRequestWithWriteProof(http.MethodPost, path, spawnReq, &r.resp, agentwire.DaemonOpts{AskHuman: r.ask}); err != nil {
		fmt.Fprintf(r.stderr, "Error: %v\n", err)
		if thread := threadOfFailedSpawn(err); thread != "" {
			fmt.Fprintf(r.stderr, "Note: the task stays in the thread %s. To try again, start an agent in it with --thread %s and no message.\n", thread, thread)
		}
		// The spawn failed after we created a worktree for it. Remove the
		// now-orphaned worktree so a retry starts clean — except on a 504
		// conv-id-poll timeout: there the spawn subprocess DID launch and
		// the new CC may still be coming up inside the worktree, so
		// force-removing the dir would yank it out from under a
		// recovering session. Every other failure (guardrail rejection,
		// launch failure, bad arg) happens before any CC runs there, so
		// the worktree is a guaranteed orphan. A branch the daemon cut
		// for this worktree goes with it, so a retry cuts a fresh one
		// from --worktree-base instead of silently reusing a branch left
		// over from the failed attempt; a branch that already existed
		// survives the teardown. The teardown is itself a daemon call
		// now, so a spawn that failed BECAUSE the daemon went away cannot
		// clean up either: it says so on stderr and leaves the worktree
		// for the operator, rather than the CLI reaching into a directory
		// its own sandbox may not be able to finish removing.
		if r.createdWorktree != "" {
			if de, ok := err.(*agentwire.DaemonError); ok && de.Status == http.StatusGatewayTimeout {
				fmt.Fprintf(r.stderr, "Note: kept the worktree %s — the session may still be coming up.\n",
					r.createdWorktree)
			} else {
				undoSpawnWorktree(r.stderr, r.createdWorktree, r.discardWorktree, "spawn", r.ask)
			}
		}
		r.spawned, r.exitCode = nil, MapDaemonErrorToRC(err)
		return false
	}
	return true
}

// threadOfFailedSpawn is the thread that a failed spawn left its task in, "" for none.
func threadOfFailedSpawn(err error) string {
	var de *agentwire.DaemonError
	var refusal agentwire.SpawnRefusal
	if !errors.As(err, &de) || json.Unmarshal(de.Raw, &refusal) != nil || refusal.Chat == nil {
		return ""
	}
	return refusal.Chat.Thread
}

// report prints the queued or launched agent, and where it landed.
func (r *spawnRun) report() bool {
	r.resp.GitOutcome = r.gitOutcome
	if r.jsonOut != nil {
		r.spawned, r.exitCode = &r.resp, rcOK
		if err := json.NewEncoder(r.jsonOut).Encode(r.resp); err != nil {
			fmt.Fprintf(r.stderr, "Error: write the answer: %v\n", err)
			r.exitCode = rcIOFailure
		}
		return false
	}
	defer printGitOutcome(r.stdout, r.gitOutcome)
	if r.resp.Queued {
		// The agent launches later from the queue, in the worktree made above.
		fmt.Fprintf(r.stdout, "Queued spawn #%d in group %q at position %d (no ETA): %s\n",
			r.resp.QueueID, r.resp.Group, r.resp.Position, r.resp.QueueReason)
		fmt.Fprintf(r.stdout, "  It starts when capacity frees; you are told when it launches or fails.\n")
		fmt.Fprintf(r.stdout, "  Inspect: tclaude agent queue ls   Cancel: tclaude agent queue rm %d\n", r.resp.QueueID)
		r.spawned, r.exitCode = &r.resp, rcOK
		return false
	}
	fmt.Fprintf(r.stdout, "Spawned %s in group %q\n", agentwire.ShortAgentID(r.resp.AgentID, r.resp.ConvID), r.resp.Group)
	if r.resp.Label != "" {
		fmt.Fprintf(r.stdout, "  Label:   %s\n", r.resp.Label)
	}
	if r.resp.TmuxSession != "" {
		fmt.Fprintf(r.stdout, "  Tmux:    %s\n", r.resp.TmuxSession)
	}
	if r.resp.AttachCmd != "" {
		fmt.Fprintf(r.stdout, "  Attach:  %s\n", r.resp.AttachCmd)
	}
	// Report the task link honestly (TCL-568): only a daemon-verified binding
	// prints as a plain fact; a pending spawn's link is announced as deferred
	// so the caller never reads success into a write that hasn't happened yet.
	if r.resp.TaskRefURL != "" {
		if r.resp.TaskRefState == "bound" {
			fmt.Fprintf(r.stdout, "  Task:    %s\n", r.resp.TaskRefURL)
		} else {
			fmt.Fprintf(r.stdout, "  Task:    %s (pending — binds when the agent finishes registering)\n", r.resp.TaskRefURL)
		}
	}
	if c := r.resp.Chat; c != nil {
		if c.State == agentwire.SpawnChatPosted {
			fmt.Fprintf(r.stdout, "  Thread:  %s in %s (read it: tclaude agent chat thread %s)\n", c.Thread, agentwire.ChatLine(c.Channel), c.Thread)
		} else {
			fmt.Fprintf(r.stdout, "  Thread:  none, the agent has its task directly: %s\n", agentwire.ChatLine(c.Reason))
		}
	}
	// Echo the resolved launch shape + provenance so a spawn that inherited a
	// default profile's harness/model (the TCL-304 incident) is visible at a
	// glance instead of needing `profiles default show` to reverse-engineer.
	if r.resp.Resolved != nil {
		printResolvedLaunch(r.stdout, r.resp.Resolved)
	}
	// Surface the worktree so the user can see where the agent landed
	// (or, in the monorepo case, where its code work belongs).
	if wt := strings.TrimSpace(r.p.Worktree); wt != "" {
		wtPath := r.req.WorktreePath
		if wtPath == "" {
			wtPath = r.req.Cwd
		}
		fmt.Fprintf(r.stdout, "  Worktree: %s (branch %s)\n", wtPath, wt)
	}
	r.spawned, r.exitCode = &r.resp, rcOK
	return false
}

// callerRelativePath anchors a relative path flag on the caller's directory,
// which the daemon would otherwise read against its own. Blank and "~" paths
// stay as they are: the daemon gives those their meaning.
func callerRelativePath(path, callerCwd string) string {
	if path == "" || filepath.IsAbs(path) || strings.HasPrefix(path, "~") {
		return path
	}
	return filepath.Join(callerCwd, path)
}

func implicitSpawnGroup(stderr io.Writer) (string, int) {
	var caller struct {
		IsHuman      bool     `json:"is_human"`
		ConvID       string   `json:"conv_id"`
		ActiveGroups []string `json:"active_groups"`
	}
	if err := DaemonGet("/v1/whoami", &caller); err != nil {
		fmt.Fprintf(stderr, "Error: resolve caller group: %v\n", err)
		return "", MapDaemonErrorToRC(err)
	}
	if caller.IsHuman || caller.ConvID == "" || len(caller.ActiveGroups) == 0 {
		fmt.Fprintln(stderr, "Error: group is required unless the caller is an agent in exactly one active group")
		return "", rcInvalidArg
	}
	if len(caller.ActiveGroups) > 1 {
		fmt.Fprintf(stderr, "Error: group is ambiguous (%s); name one explicitly\n", strings.Join(caller.ActiveGroups, ", "))
		return "", rcInvalidArg
	}
	return caller.ActiveGroups[0], rcOK
}

func parseEnvironmentFlags(values []string) ([]sandboxpolicy.EnvironmentEntry, error) {
	entries := make([]sandboxpolicy.EnvironmentEntry, 0, len(values))
	for _, raw := range values {
		name, value, ok := strings.Cut(raw, "=")
		if !ok {
			return nil, fmt.Errorf("--env %q must use NAME=value", raw)
		}
		entries = append(entries, sandboxpolicy.EnvironmentEntry{Name: name, Value: value})
	}
	normalized, err := sandboxpolicy.NormalizeEnvironment(entries)
	if err != nil {
		return nil, fmt.Errorf("--env: %w", err)
	}
	return normalized, nil
}

// printResolvedLaunch prints the resolved harness/model/effort with provenance,
// aligned with the existing Label/Tmux/Attach lines. Harness always carries a
// value (the default harness at minimum); a model/effort left unpinned prints as
// "(harness default)" so the reader sees the harness decides, not a blank line.
func printResolvedLaunch(stdout io.Writer, rl *agentwire.ResolvedLaunch) {
	if rl == nil {
		return
	}
	fmt.Fprintf(stdout, "  Harness: %s\n", formatResolvedField(rl.Harness))
	fmt.Fprintf(stdout, "  Model:   %s\n", formatResolvedField(rl.Model))
	fmt.Fprintf(stdout, "  Effort:  %s\n", formatResolvedField(rl.Effort))
	if strings.TrimSpace(rl.ContextWindowMax.Value) != "" {
		fmt.Fprintf(stdout, "  Context max: %s\n", formatResolvedField(rl.ContextWindowMax))
	}
	// Only the API drive is announced. A blank value is the send-keys default
	// every Copilot agent has always had, and printing a line for it on every
	// spawn — including the two harnesses the field cannot apply to — would be
	// noise rather than the debugging aid this echo exists to be.
	if strings.TrimSpace(rl.CopilotAPI.Value) != "" {
		fmt.Fprintf(stdout, "  Copilot drive: %s\n", formatResolvedField(rl.CopilotAPI))
	}
	if strings.TrimSpace(rl.CodexAppServer.Value) != "" {
		fmt.Fprintf(stdout, "  Codex drive: %s\n", formatResolvedField(rl.CodexAppServer))
	}
	if strings.TrimSpace(rl.FastMode.Value) != "" {
		fmt.Fprintf(stdout, "  Fast mode: %s\n", formatResolvedField(rl.FastMode))
	}
	// Echoed only when something actually pinned it, so a default-off launch
	// prints exactly the three lines it printed before this field existed.
	if strings.TrimSpace(rl.SandboxImpl.Value) != "" {
		fmt.Fprintf(stdout, "  Sandbox impl: %s\n", formatResolvedField(rl.SandboxImpl))
	}
	if policy := rl.SandboxPolicy; policy != nil {
		profiles := make([]string, 0, len(policy.Applied))
		for _, applied := range policy.Applied {
			profiles = append(profiles, fmt.Sprintf("%s %q", applied.Scope, applied.Name))
		}
		chain := "no sandbox profiles"
		if len(profiles) > 0 {
			chain = strings.Join(profiles, " → ")
		}
		environment := "none"
		if len(policy.Environment) > 0 {
			environment = strings.Join(policy.Environment, ",")
		}
		fmt.Fprintf(stdout, "  Policy:  v%d %s (%d filesystem rules; env: %s)\n",
			policy.Version, chain, len(policy.Filesystem), environment)
	}
	for _, note := range rl.Notes {
		fmt.Fprintf(stdout, "  Note:    %s\n", note)
	}
	for _, info := range rl.Info {
		fmt.Fprintf(stdout, "  Info:    %s\n", info)
	}
	// Warnings print after the notes so the last thing on screen is the thing
	// most worth acting on, and under their own label so they are not read as
	// one more provenance footnote.
	for _, warning := range rl.Warnings {
		fmt.Fprintf(stdout, "  Warning: %s\n", warning)
	}
}

// formatResolvedField renders one resolved field as "value (source)", or just
// "(harness default)" when nothing pinned a value (an empty value only ever
// pairs with the harness-default tier — a profile that set the field would have
// produced a non-empty value).
func formatResolvedField(f agentwire.ResolvedField) string {
	var rendered string
	if strings.TrimSpace(f.Value) == "" {
		rendered = "(" + agentwire.ProvHarnessDefault + ")"
	} else {
		rendered = fmt.Sprintf("%s (%s)", f.Value, f.Source)
	}
	if f.Note != "" {
		rendered += " — " + f.Note
	}
	return rendered
}

// trimmedNonEmpty trims each value and drops the blank ones.
func trimmedNonEmpty(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// absoluteSandboxDenyPaths makes each --sandbox-deny path absolute where the
// caller typed it: "~" is the caller's home, and a relative path is taken from
// the current directory. The daemon canonicalizes them.
func absoluteSandboxDenyPaths(paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		path := strings.TrimSpace(raw)
		if path == "" {
			return nil, fmt.Errorf("--sandbox-deny needs a path")
		}
		if path == "~" || strings.HasPrefix(path, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, fmt.Errorf("--sandbox-deny %s: %w", raw, err)
			}
			path = filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("--sandbox-deny %s: %w", raw, err)
		}
		out = append(out, abs)
	}
	return out, nil
}
