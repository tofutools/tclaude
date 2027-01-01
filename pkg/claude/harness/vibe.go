package harness

import (
	"os"
	"path/filepath"
	"strings"
)

// VibeName is the stable identifier persisted for Mistral Vibe sessions and
// accepted by `--harness vibe`.
const VibeName = "vibe"

// VibePinnedVersion is the Mistral Vibe release every claim in this adapter
// was checked against. Each one was observed against that binary: its
// `--help` output, its `/help` command table, and a live pane in tmux (a
// fresh launch under a preset `--session-id`, a resume carrying a first turn,
// `/rename <title>`, `/exit`, and the Ctrl+C quit window).
const VibePinnedVersion = "3.2.9"

// VibeBuiltinOSSandboxAbsenceReason is the harness-builtin refusal for Vibe.
const VibeBuiltinOSSandboxAbsenceReason = "Mistral Vibe has no sandbox of its own; its " +
	"approval policies decide only what runs unasked. Use --sandbox-impl tclaude-layer for an OS sandbox"

// vibeRuntimeProcess is the name the running Vibe TUI has in the process
// table. `vibe` on PATH is a Python launcher that execs the bundled native
// binary (`vibe/_bin/vibe-rs`), so after the exec both the process name and
// the executable's basename are `vibe-rs`; only argv[0] still reads `vibe`.
const vibeRuntimeProcess = "vibe-rs"

// The first Vibe wave was the MINIMUM BAR from docs/adding-a-harness.md: a
// Spawner, a ModelCatalog and the lifecycle tokens, plus LaunchEnrollment.
// Live status followed as tclaude's own Vibe plugin (vibe_status.go).
// The conversation list reads its session store (vibe_convstore.go).
// One-shot questions are vibe_asker.go. Sandbox stays nil until backed by its
// own fixture-backed slice.
func init() {
	Register(&Harness{
		Name:                      VibeName,
		ToolGovernance:            vibeToolGovernance{},
		DisplayName:               "Mistral Vibe",
		Backup:                    vibeBackup,
		AvailabilityCredentialEnv: []string{"MISTRAL_API_KEY"},
		Spawn:                     vibeSpawner{},
		Convs:                     vibeConvStore{},
		History:                   vibeHistory{},
		Transcript:                vibeTranscript{},
		Ask:                       vibeAsker{},
		// A generation recorded under tclaude's sandbox replays inside it.
		OneShotReplay: OneShotReplayTclaudeLayer,
		Models:        vibeModels{},
		// The endpoint is what Vibe's settings give the model's provider
		// (vibe_model_transport.go).
		ModelTransport:      vibeModelTransport{},
		ModelProxyProtocol:  "openai-responses-v1",
		Life:                vibeLifecycle{},
		RuntimeProcessNames: []string{vibeRuntimeProcess},
		ResumeKeepsModel:    true,
		DirTrust:            true,
		Approval:            vibeApproval{},
		ConfinedApprovals:   []string{VibeApprovalAutoApprove},
		// Live status, model and context use come from tclaude's Vibe plugin,
		// loaded per launch with --add-dir. See vibe_status.go.
		StatusExtension: MaterializeVibeStatusPlugin,
		// Vibe runs session_end in the background as a session closes, and
		// waits at most two seconds for hooks when its server shuts down; a
		// killed process never reports it. Exit detection stays with the
		// reaper.
		SessionEndBestEffort: true,
		// Vibe has no sandbox of any kind, which the catalog's one mode
		// records. tclaude's own layer is the boundary: Vibe's home is its
		// state root, with what Vibe loads as settings or code read-only
		// (harnessConfigFloorCatalog), and the plugin is mounted read-only.
		Sandbox:                       vibeSandbox{},
		TclaudeLayerMode:              VibeSandboxOff,
		BuiltinOSSandboxAbsenceReason: VibeBuiltinOSSandboxAbsenceReason,

		// `--session-id <uuid>` starts a NEW session under a caller-chosen id
		// and refuses one that already exists ("Session already exists"), and
		// the session's store directory is named after that id. The conv-id is
		// therefore known before the pane starts, which is the Claude Code
		// shape. Nothing reports the id Vibe would mint for itself before
		// hooks exist, so `session new` mints one for every fresh launch.
		LaunchEnrollment:   true,
		PresetSessionID:    PresetSessionIDUUID,
		MintFreshSessionID: true,
		// `vibe --resume <uuid>` finds the session by full id from any
		// directory, so a managed relaunch needs no ConvStore lookup first.
		ResumeFullIDWithoutStore: true,

		// Vibe renders its conversation into the terminal's own scroll-back
		// and, inside tmux with mouse mode off, warns that the wheel scrolls
		// the terminal rather than the conversation and asks for
		// `set -g mouse on`. That is the Codex shape.
		TmuxScrollback: true,
	})
}

// vibeLifecycle names Vibe's in-pane control commands. They are compile-time
// constants because tclaude types them into a tmux pane (an injection sink);
// never interpolate user input into them. Every token was read from Vibe's
// `/help` command table at VibePinnedVersion.
type vibeLifecycle struct{}

// `/rename <title>` renames the current session ("Session renamed to …").
func (vibeLifecycle) RenameCommand() string { return "/rename" }

// `/compact` summarizes the conversation history in place.
func (vibeLifecycle) CompactCommand() string { return "/compact" }

// `/exit` (aliases `:q`, `:quit`, `exit`, `quit`) exits the application.
func (vibeLifecycle) SoftExitCommand() string { return "/exit" }

// `/teleport` moves a session to Vibe Code Web; it is a one-way hand-off, not
// a toggle of remote access to the running pane.
func (vibeLifecycle) RemoteControlCommand() string { return "" }
func (vibeLifecycle) FastModeCommand() string      { return "" }

// Ctrl+C clears the input line when it holds text ("Quit (or clear input if
// text present)"), so one press puts the typed `/exit` on an empty prompt. On
// an empty prompt the same press only arms the quit ("Press Ctrl+C again to
// quit"), and the typed command still runs.
func (vibeLifecycle) SoftExitPrefixKeys() []string { return []string{"C-c"} }

// Vibe's keystroke-free exit, observed in a pane: Escape interrupts the agent
// or closes a dialog, the first Ctrl+C clears any half-typed input, and on an
// empty prompt a Ctrl+C arms the quit and a second one inside the window
// exits. A single Escape is deliberate: Esc Esc on an empty prompt opens the
// rewind picker. The third Ctrl+C is margin for an input line that held text;
// a surplus press on a pane that already exited is tolerated by the injector.
func (vibeLifecycle) SignalExitKeys() []string {
	return []string{"Escape", "C-c", "C-c", "C-c"}
}

// vibeHome resolves VIBE_HOME the way Vibe does (expanded and resolved), with
// the default ~/.vibe. Empty means it cannot be determined.
func vibeHome() string { return vibeHomeFrom(os.Getenv) }

// VibeHome is Vibe's home directory, $VIBE_HOME or ~/.vibe; "" when it cannot
// be told.
func VibeHome() string { return vibeHome() }

// vibeHomeFrom is vibeHome in a launch's environment.
func vibeHomeFrom(getenv func(string) string) string {
	if dir := strings.TrimSpace(getenv("VIBE_HOME")); dir != "" {
		if strings.HasPrefix(dir, "~/") {
			if home := backupHome(); home != "" {
				dir = filepath.Join(home, dir[2:])
			}
		}
		if !filepath.IsAbs(dir) {
			return ""
		}
		return filepath.Clean(dir)
	}
	if home := backupHome(); home != "" {
		return filepath.Join(home, ".vibe")
	}
	return ""
}

// vibeBackup keeps Vibe's settings, custom agents, prompts and skills, and its
// session store. The Mistral sign-in is oidc_tokens.json. The API key lives in
// .env, excluded at the store's own path: it is not named a login file because
// login names are excluded under every backed-up root, and a generic .env
// elsewhere must stay in the backup. Include alone would not keep it out when
// VIBE_HOME sits inside another backed-up folder. Caches, logs, locks and
// plugin packages are left out too.
// Session meta.json records the working directory, but each session's store
// is checksummed, so its paths are not rewritten on restore; `vibe --resume`
// finds a session by id from any directory.
var vibeBackup = &BackupContract{
	LoginFiles: []string{"oidc_tokens.json"},
	Paths: map[string]BackupPaths{".vibe": {
		Settings: []string{"config.toml", "trusted_folders.toml", "local_projects.toml"},
	}},
	Stores: func() []BackupStore {
		return backupStoreAt(vibeHome(), BackupStore{Default: ".vibe", Include: []string{
			"config.toml", "AGENTS.md", "agents", "prompts", "skills", "trusted_folders.toml",
			"local_projects.toml", "vibehistory", "logs/session/unified",
		}, Exclude: []string{".env"}})
	},
}
