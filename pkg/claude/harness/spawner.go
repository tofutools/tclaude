package harness

// SpawnSpec is a harness-agnostic description of a session launch. The
// caller (e.g. `tclaude session new`) owns the env and resolves the
// resume id; the Spawner turns this into the concrete shell command the
// tmux pane runs. Fields left at their zero value are omitted from the
// command, so "unset" reliably means "let the harness use its own
// default".
type SpawnSpec struct {
	// OpenCode2PrivatePort pins the standalone server behind Seatbelt's proxy.
	OpenCode2PrivatePort int
	// ModelProxy is a non-secret named gateway reference; only the launch bridge consumes it.
	ModelProxy string
	// ClaudeSubscription runs Claude Code on a peer operator's subscription
	// token, handed over by the launch wrapper through a pipe.
	ClaudeSubscription bool
	// ExecutablePath pins the exact harness executable selected and verified by
	// a capability boundary. Empty uses the adapter's ordinary PATH lookup.
	// Codex strict-Home launches set this to the binary whose split-policy
	// behavior and identity were probed, preventing a later PATH substitution.
	ExecutablePath string
	// ExecutableInterpreter, when set, starts ExecutablePath through this
	// absolute interpreter instead of through the file's own `#!` line. Gemini
	// sets it for a constructed root, where its `#!/usr/bin/env node` PATH
	// lookup cannot see a Node installed under the home directory.
	ExecutableInterpreter string
	// CodexAppServerSocket selects the opt-in Codex app-server drive. The
	// adapter starts a private app-server in the same launch envelope, points
	// the normal TUI at it with --remote, and records the server pid for agentd.
	CodexAppServerSocket       string
	CodexAppServerURL          string
	CodexAppServerTokenSHA256  string
	CodexAppServerTokenHandoff string
	TclaudeExecutable          string
	CodexAppServerPIDFile      string
	CodexAppServerLogFile      string
	// CodexAppServerProfileOverrides is the complete managed permission profile
	// rendered as app-server-supported `-c key=value` overrides. App-server does
	// not accept Codex's runtime-only `-p` selector, even though its model tools
	// execute under the server process and need the same resolved posture.
	CodexAppServerProfileOverrides []string
	// Cwd is the resolved absolute launch directory. Most harnesses inherit it
	// from tmux's `new-session -c`; a server-attached client may also need to
	// forward it explicitly to the remote server (OpenCode's `attach --dir`).
	Cwd string
	// ServerURL is the authenticated, agentd-owned server endpoint for a
	// server-authoritative harness. It is intentionally endpoint-only: the
	// credential stays in the process environment and must never enter the
	// shell command or argv.
	ServerURL                   string
	OpenCodeTransport           string
	OpenCodeControlSocketPath   string
	OpenCodeControlSocketDevice int64
	OpenCodeControlSocketInode  int64
	OpenCodeServerPID           int
	// UploadDir is the session's own folder for pasted files, set when the
	// harness declares OwnUploadDir and the folder could be made.
	UploadDir string
	// StatusExtensionPath is the harness's materialized tclaude status
	// extension (Harness.StatusExtension). Empty launches without it, and
	// therefore without live status.
	StatusExtensionPath string
	// ManagedInstructionsRoot is the launch's verified managed-instructions
	// directory (managedinstructions.Materialize), for a harness that
	// registers its skills and rules natively. Only pi reads it; Claude Code
	// gets `--plugin-dir` from the launcher, and the rest use the briefing.
	ManagedInstructionsRoot string
	// EnvExports is a pre-built `export K=V; …` prefix prepended verbatim
	// to the command. The caller assembles it (tclaude identity env +
	// any pass-through), so the Spawner stays agnostic about which vars
	// matter to which harness.
	EnvExports string
	// PreLaunchScript is operator-authored shell from the sandbox profile's
	// pre_launch blocks, already rendered by the caller. Every adapter emits it
	// AFTER EnvExports and BEFORE the binary, and nowhere else.
	//
	// The order is load-bearing in both directions. EnvExports forwards the
	// daemon's whole environment, so a block placed before it would have the
	// values it just set overwritten by ambient ones — which is the entire
	// point of the field for names like XDG_CONFIG_HOME and PATH. And it must
	// precede the binary because the harness has to inherit what the block set.
	//
	// Empty for a profile with no blocks, so the rendered command is unchanged
	// from before the field existed.
	PreLaunchScript string
	// ShellEnvironment contains environment values that must remain authoritative
	// in commands the harness launches after startup. Codex can initialize tool
	// commands from a saved user-shell snapshot, which may otherwise replace an
	// EnvExports value (for example GOBIN). Its adapter renders these entries as
	// per-launch shell_environment_policy.set overrides. Other harnesses ignore
	// the field because their command environments inherit EnvExports directly.
	ShellEnvironment map[string]string
	// NetworkFiltered reports a launch under a filtered network. A harness
	// that would otherwise start traffic of its own outside the model route
	// (version checks, telemetry, tool downloads) turns it off; pi exports
	// PiFilteredNetworkEnv.
	NetworkFiltered bool

	// HarnessStateDir is the harness state directory a launch inside
	// tclaude's sandbox runs against instead of the operator's own. pi
	// exports it as PI_CODING_AGENT_DIR (pi_walled_agent.go); "" leaves the
	// harness's own default.
	HarnessStateDir string
	// RuntimeHTTPProxyEnvironment emits compile-time Codex argument slots which
	// the gateway bootstrap fills after binding its per-launch endpoints.
	RuntimeHTTPProxyEnvironment bool
	// ResumeID is the full conversation id to resume, or "" to start a
	// fresh session. The flag/sub-command form is harness-specific
	// (`claude --resume <id>` vs `codex resume <id>`).
	ResumeID          string
	ExplicitResumeDir bool
	// SessionID is the conversation id known before a FRESH pane launch.
	// Claude Code receives a caller-chosen UUID through `--session-id`;
	// OpenCode receives the `ses_…` id its agentd-owned server already minted
	// through POST /session and attaches that session. It lets the daemon
	// enroll the agent before the pane starts. Mutually exclusive with
	// ResumeID. Harnesses that cannot know an id before launch (Codex) ignore
	// it. The harness owns the id's shape.
	SessionID string
	// Name is a display name applied at launch, realised as `claude --name
	// <name>` — Claude Code writes it into the conversation's `.jsonl` as a
	// `custom-title` turn (byte-identical to what its `/rename` slash command
	// writes), so tclaude's conv-index picks it up as the title with no
	// post-launch `/rename` injection. "" omits the flag. Harnesses with no
	// launch-name flag (Codex renames out of band) ignore it. The value flows
	// into the launch command, so the Spawner shell-quotes it.
	Name string
	// Effort is a validated, normalized reasoning-effort token, or "" to
	// omit the flag entirely. Validate via ModelCatalog.ValidateEffort
	// before building the spec.
	Effort string
	// Model is a validated, normalized model token, or "" to omit the
	// flag entirely. Validate via ModelCatalog.ValidateModel first.
	Model string
	// ExtraArgs are post-`--` pass-through args, appended last and
	// shell-quoted individually by the Spawner.
	ExtraArgs []string
	// BypassHookTrust, when true, asks the harness to run its configured
	// hooks without requiring persisted hook trust for this invocation —
	// a headless escape hatch for automation that already vets its hook
	// sources. Codex maps this to `--dangerously-bypass-hook-trust`;
	// harnesses without the concept ignore it. Defaults to false (trust is
	// enforced); it is a deliberate supply-chain trade-off (repo-local
	// `./.codex` hooks become trusted), so callers opt in explicitly.
	BypassHookTrust bool
	// HarnessBuiltinMode names the launch-time harness-builtin sandbox mode for harnesses that
	// take one (Codex's `--sandbox {read-only|workspace-write|
	// danger-full-access}`). "" omits the flag entirely; the Spawner emits
	// `--sandbox <mode>` per-spawn so the user's config.toml/profiles stay
	// untouched. Harnesses without a launch sandbox flag (Claude Code —
	// settings.json-driven) ignore it. Validate via Harness.Sandbox /
	// ResolveHarnessBuiltinMode before building the spec. See JOH-192.
	HarnessBuiltinMode string
	// SandboxWriteDirs are daemon-resolved, proof-pinned repository paths that
	// Claude Code's per-session sandbox should add through
	// sandbox.filesystem.allowWrite. They let a sandboxed agent update the
	// original worktree/shared Git metadata (the folder holding the repository
	// is never included; agentd creates sibling worktrees itself).
	// Empty leaves the operator's filesystem allow-list unchanged. Codex uses
	// its managed permission-profile file for the same grants and ignores this
	// field.
	SandboxWriteDirs []string
	// SandboxReadDirs are canonical additive read-only roots from an effective
	// sandbox profile. Harness adapters must either render them or reject the
	// launch before BuildCommand; silently dropping them is not allowed.
	SandboxReadDirs []string
	// SandboxDenyDirs are canonical paths denied all filesystem access. Most
	// come from the directory sandbox-profile rows (a file row rides the
	// tclaude-layer mount plan instead); Claude launch preparation
	// also adds tclaude's exact tmux server socket as a non-profile host-control
	// boundary. Claude renders both denyRead and denyWrite; Codex renders
	// permission-profile "none" entries.
	SandboxDenyDirs []string
	// SandboxReadBaseline is the effective profile's opt-in read posture
	// (sandboxpolicy.ReadBaseline). "" keeps each harness's existing broad,
	// denylist-shaped read default — today's behavior. "minimal" requests an
	// allowlist-shaped read posture; an adapter that cannot faithfully enforce
	// it must reject the launch with a typed capability error rather than
	// approximate it, because a fake strict posture is worse than none.
	SandboxReadBaseline string
	// AskUserQuestionTimeout is the per-session Claude Code AskUserQuestion
	// idle-timeout override (`never|60s|5m|10m`), delivered as part of the SAME
	// `--settings` payload as HarnessBuiltinMode (both are settings.json overrides, and
	// the spawner emits `--settings` at most once — see claudeSettingsJSON). ""
	// omits it, so the agent uses the operator's own settings.json value (Claude
	// Code's default when the key is absent is "never" — wait for a human). The
	// explicit values make an UNATTENDED agent auto-continue a question with its
	// default answer after the idle interval instead of stalling. Validate via
	// Harness.AskTimeout / ResolveAskTimeoutMode before building the spec.
	// Harnesses with no AskUserQuestion dialog (Codex) ignore it.
	AskUserQuestionTimeout string
	// ContextFeatures is the resolved per-agent startup-context trim map (slug →
	// "on"|"off"; absent = leave alone), validated through
	// ResolveContextFeatures before the spec is built. See context_features.go
	// for the catalog and why tclaude steers these at all.
	//
	// It is delivered along TWO paths, because Claude Code splits the switches
	// that way: env-backed entries ride the launch environment
	// (ApplyContextFeaturesEnv, so tclaude never edits the operator's
	// settings.json), and the handful with no env twin join the SAME `--settings`
	// payload as HarnessBuiltinMode and AskUserQuestionTimeout. nil / empty injects
	// nothing. Harnesses with no steerable startup-context surface (Codex,
	// OpenCode) ignore it.
	ContextFeatures map[string]string
	// PeerMessaging keeps Claude Code's own cross-session messaging mesh
	// available to the launch, resolved through ResolvePeerMessaging before the
	// spec is built. See peer_messaging.go for why tclaude closes that channel
	// by default and exactly how far "off" reaches.
	//
	// The ZERO VALUE IS LOAD-BEARING AND MEANS OFF, unlike every other optional
	// field on this spec: a spec built without touching it injects the refusal,
	// which is the intended default for every Claude Code session tclaude
	// launches. Opting in (true) injects nothing at all. Delivered through the
	// SAME `--settings` payload as HarnessBuiltinMode, AskUserQuestionTimeout
	// and the settings-only context trims. Harnesses with no cross-session
	// messaging system (Codex, OpenCode, Copilot) ignore it.
	PeerMessaging bool
	// PermissionProfile names a tclaude-managed Codex permission profile to run
	// under, realised as `codex -p <name>` (a layered config-profile file whose
	// default_permissions activates the profile for this spawn only). It is the
	// path the daemon uses to keep a sandboxed Codex agent able to reach the
	// agentd socket (JOH-207): unlike `--sandbox`, a permission profile can
	// allowlist that one Unix socket. It is MUTUALLY EXCLUSIVE with HarnessBuiltinMode
	// — Codex ignores permission profiles whenever a `--sandbox`/sandbox_mode is
	// present — so the spec builder sets one or the other; the Spawner emits
	// `-p` and omits `--sandbox` when this is set. "" omits it. Harnesses with
	// no permission-profile concept (Claude Code) ignore it. See JOH-207 +
	// harness.CodexAgentProfile.
	PermissionProfile string
	// ApprovalPolicy names the launch-time approval policy for harnesses that
	// take one (Codex's `--ask-for-approval {untrusted|on-failure|on-request|
	// never}`). "" omits the flag entirely; the Spawner emits
	// `--ask-for-approval <policy>` per-spawn so the user's config.toml/
	// profiles stay untouched. The daemon spawn path resolves it to the
	// harness's non-escalating default (Codex: `never`) so an unattended pane
	// can't deadlock on an approval prompt; harnesses without a launch
	// approval flag (Claude Code) ignore it. Validate via Harness.Approval /
	// ResolveApprovalPolicy before building the spec. See JOH-200.
	ApprovalPolicy string
	// ToolGovernance independently narrows which tool calls may proceed.
	ToolGovernance string
	// AutoReview, when true, asks the harness to route approval prompts to its
	// guardian subagent (which auto-decides in the human's place) instead of
	// the human. Codex maps this to `-c approvals_reviewer=auto_review`;
	// harnesses without a guardian (Claude Code) ignore it. It is an
	// orthogonal axis to ApprovalPolicy — that decides WHEN Codex asks, this
	// decides WHO answers — so the two compose. Defaults to false (the human,
	// Codex's `user` default); it is an experimental, undocumented-upstream
	// opt-in, so callers enable it explicitly. Gate via Harness.Approval /
	// ResolveAutoReview before building the spec. See JOH-200 part 2.
	AutoReview bool
	// FastMode is Codex's per-launch service-tier override: "on" forces the
	// fast tier, "off" forces the standard tier, and "" inherits config.toml.
	FastMode string
	// RemoteControl, when true, asks the harness to launch with its built-in
	// Remote Access already ON — Claude Code's `--remote-control` flag, which
	// exposes the session to claude.ai/code + the Claude mobile app from the
	// first turn (JOH-258). Zero-value (false) omits the flag, leaving the
	// session local. Harnesses with no built-in remote access (Codex) ignore
	// it. Gate via Harness.CanRemoteControl() before setting it. The daemon
	// spawn path also tags sessions.remote_control=1 out-of-band after the
	// row materialises (JOH-256), so the toggle's direction logic + the
	// dashboard indicator start from the armed state.
	RemoteControl bool
	// CopilotAPIPort is the loopback TCP port an API-backed Copilot pane must
	// bind for its embedded JSON-RPC server, realised as
	// `copilot --ui-server --host 127.0.0.1 --port <n>`.
	//
	// Zero omits the whole embedded-server spelling, which is what every
	// send-keys Copilot launch and every other harness passes. The port is
	// chosen upstream — by agentd, or by `session new` for a launch no daemon
	// started — never here: the whole point is that the number is known before
	// the process exists. See TCL-1054.
	//
	// Harnesses with no embedded server ignore it. Copilot's descriptor is the
	// only adapter that renders it, and the resolvers refuse an explicit value
	// for any other harness long before a spec reaches a Spawner.
	CopilotAPIPort int
	// InitialPrompt is an optional first-turn prompt the harness submits
	// ITSELF at launch (the harness's own positional [PROMPT] arg) — not a
	// tclaude send-keys injection. It exists for a harness whose conv-id is
	// only knowable after the first turn (Codex generates the id at launch
	// but persists/exposes it — rollout file, threads row, hooks — only once
	// a turn runs; see JOH-205): seeding a turn at launch lets the conv-id
	// materialise without a human typing the first message, while keeping
	// tclaude hands-off the pane until a hook/file confirms the session is
	// past its startup gates (dir-trust / hooks-config / auth prompts). The
	// harness self-submits, so the seed safely queues behind those modals.
	// "" omits it; harnesses that report their conv-id at launch (Claude
	// Code's SessionStart hook) ignore it. Emitted only for a fresh launch,
	// never a resume.
	InitialPrompt string
}

// Spawner builds the in-tmux launch command for a harness from a
// SpawnSpec, and names the harness binary for the pass-through path
// (`--help`/`--version`, run directly without tmux).
type Spawner interface {
	// Binary is the executable name (e.g. "claude", "codex").
	Binary() string
	// BuildCommand returns the shell command string the tmux pane runs
	// under `sh -c`. The result must be safe to hand to `sh -c`: any
	// value that could carry shell metacharacters (model aliases with
	// `[1m]` brackets, pass-through args) is shell-quoted by the
	// implementation.
	BuildCommand(spec SpawnSpec) string
}
