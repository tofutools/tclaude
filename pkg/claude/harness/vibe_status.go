package harness

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/common"
)

// Vibe's live status comes from tclaude's own Vibe plugin (vibeplugin/), the
// way pi's comes from its extension: Vibe has no per-launch plugin flag, and
// tclaude never writes into $VIBE_HOME. The plugin is embedded in the binary
// and written read-only under ~/.tclaude/vibe-plugin/<hash>/.vibe/plugins,
// checked byte-for-byte before every launch. The spawner names <hash> with
// `--add-dir`: Vibe loads the plugins under an added directory's .vibe/ as
// project plugins, whether or not the directory is trusted. The plugin's
// hooks run the hook callback named by VibeHookBinEnvVar.
//
// Not under the private data directory: tclaude's sandbox hides that from the
// pane, and the pane is where Vibe loads the plugin. Vibe does not run under
// tclaude's sandbox yet, so the read-only files guard against accidents, not
// against a process running as the same user: such a process can replace the
// directory, but it can also write ~/.vibe/hooks.toml, which every Vibe
// session loads. When Vibe joins the sandbox, the hash directory must be
// mounted read-only into the pane, as pi's is.

//go:embed vibeplugin/plugin.json
var vibePluginManifest []byte

//go:embed vibeplugin/ai.mistral.vibe/hooks.toml
var vibePluginHooks []byte

// vibeCopyProgram is how a copy made in Vibe gets out of tmux. It lies beside
// .vibe, not in it: Vibe loads what is in there.
//
//go:embed vibeplugin/wl-copy
var vibeCopyProgram []byte

const (
	// VibeHookBinEnvVar carries the absolute tclaude path the plugin's hooks
	// run. Outside a tclaude launch it is unset and every hook is a no-op.
	VibeHookBinEnvVar = "TCLAUDE_VIBE_HOOK_BIN"
	vibePluginDir     = ".vibe/plugins/tclaude-status"
	vibeProgramDir    = "bin"
)

func vibePluginFiles() map[string][]byte {
	return map[string][]byte{
		vibePluginDir + "/plugin.json":                vibePluginManifest,
		vibePluginDir + "/ai.mistral.vibe/hooks.toml": vibePluginHooks,
		vibeProgramDir + "/wl-copy":                   vibeCopyProgram,
	}
}

// vibePluginCacheDir is a variable so tests can point it at a temp dir.
var vibePluginCacheDir = func() (string, error) {
	dir := common.TclaudeDir()
	if dir == "" {
		return "", errors.New("cannot resolve tclaude's directory")
	}
	return filepath.Join(dir, "vibe-plugin"), nil
}

// MaterializeVibeStatusPlugin writes the embedded status plugin and returns
// the .vibe directory that holds it. Its parent is the directory a launch
// adds with `--add-dir` (VibeStatusAddDir).
func MaterializeVibeStatusPlugin() (string, error) {
	root, err := vibePluginCacheDir()
	if err != nil {
		return "", fmt.Errorf("vibe status plugin: %w", err)
	}
	files := vibePluginFiles()
	dir, err := materializeHashedFiles(root, files)
	if err != nil {
		return "", fmt.Errorf("vibe status plugin: %w", err)
	}
	// Vibe loads everything under the added directory, so a launch that
	// cannot remove a planted file must not start.
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	if err := pruneHashedDir(dir, names); err != nil {
		return "", fmt.Errorf("vibe status plugin: %w", err)
	}
	return filepath.Join(dir, ".vibe"), nil
}

// VibeStatusAddDir is the directory a launch passes to `--add-dir` for the
// plugin MaterializeVibeStatusPlugin returned.
func VibeStatusAddDir(statusExtensionPath string) string {
	return filepath.Dir(statusExtensionPath)
}

// vibeProgramPath puts tclaude's wl-copy (vibeplugin/wl-copy) before the
// operator's for one launch.
func vibeProgramPath(statusExtensionPath string) string {
	return "PATH=" + clcommon.ShellQuoteArg(filepath.Join(VibeStatusAddDir(statusExtensionPath), vibeProgramDir)) + `:"$PATH" `
}

// vibeSessionIDRe is the shape of a Vibe session id: a UUID, which is also
// the name of the session's directory in the store.
var vibeSessionIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// vibeGenerationRe is a snapshot generation in a session's CURRENT pointer.
var vibeGenerationRe = regexp.MustCompile(`^[0-9]{1,20}$`)

// vibeStateFileLimit bounds what is read from a session's store. A runtime
// state is tens of kilobytes.
const vibeStateFileLimit = 8 << 20

// vibeCheckpointLimit bounds a checkpoint.json, which a hook reads.
const vibeCheckpointLimit = 64 << 10

// VibeSnapshot is what tclaude reads from a Vibe session's latest saved
// snapshot: the context window of its model, the point at which Vibe compacts
// it automatically, and the model itself.
type VibeSnapshot struct {
	ContextWindow int64
	CompactAt     int64
	Model         string
}

// ReadVibeSnapshot reads a session's latest snapshot in
// $VIBE_HOME/logs/session/unified (CURRENT names it; its runtime-state.json
// carries core_settings.context.model_facts and session_metadata). Hooks carry
// token counts but neither limit. A session has no snapshot until its first
// turn is saved.
func ReadVibeSnapshot(sessionID string) (VibeSnapshot, error) {
	dir, err := vibeGenerationDir(sessionID)
	if err != nil {
		return VibeSnapshot{}, err
	}
	raw, err := readRegularFile(filepath.Join(dir, "runtime-state.json"), false, vibeStateFileLimit)
	if err != nil {
		return VibeSnapshot{}, err
	}
	var state struct {
		CoreSettings struct {
			Context struct {
				ModelFacts struct {
					ContextWindow       int64 `json:"context_window"`
					CompactionThreshold int64 `json:"compaction_threshold"`
				} `json:"model_facts"`
			} `json:"context"`
		} `json:"core_settings"`
		SessionMetadata struct {
			ActiveModel string `json:"active_model"`
		} `json:"session_metadata"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return VibeSnapshot{}, fmt.Errorf("vibe session %s: runtime state: %w", sessionID, err)
	}
	facts := state.CoreSettings.Context.ModelFacts
	return VibeSnapshot{
		ContextWindow: max(facts.ContextWindow, 0),
		CompactAt:     max(facts.CompactionThreshold, 0),
		Model:         state.SessionMetadata.ActiveModel,
	}, nil
}

// vibeGenerationDir is the folder of a session's latest snapshot.
func vibeGenerationDir(sessionID string) (string, error) {
	if !vibeSessionIDRe.MatchString(sessionID) {
		return "", fmt.Errorf("invalid Vibe session id %q", sessionID)
	}
	home := vibeHome()
	if home == "" {
		return "", errors.New("cannot resolve VIBE_HOME")
	}
	dir := filepath.Join(home, "logs", "session", "unified", sessionID)
	raw, err := readRegularFile(filepath.Join(dir, "CURRENT"), false, 64<<10)
	if err != nil {
		return "", err
	}
	var current struct {
		Generation string `json:"generation"`
		SessionID  string `json:"session_id"`
	}
	if err := json.Unmarshal(raw, &current); err != nil {
		return "", fmt.Errorf("vibe session %s: CURRENT: %w", sessionID, err)
	}
	if current.SessionID != sessionID || !vibeGenerationRe.MatchString(current.Generation) {
		return "", fmt.Errorf("vibe session %s: CURRENT does not name a generation of this session", sessionID)
	}
	return filepath.Join(dir, "generations", current.Generation), nil
}

// ReadVibeCompactions reads how often Vibe has compacted a session, manually
// or by itself. Vibe has no hook for it, but counts in the snapshot's
// checkpoint.json, which is under 1 KB: the messages are elsewhere. It is zero
// for a session with no snapshot yet.
func ReadVibeCompactions(sessionID string) (int, error) {
	dir, err := vibeGenerationDir(sessionID)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	raw, err := readRegularFile(filepath.Join(dir, "checkpoint.json"), false, vibeCheckpointLimit)
	if err != nil {
		return 0, err
	}
	var checkpoint struct {
		Count *int `json:"compaction_count"`
	}
	if err := json.Unmarshal(raw, &checkpoint); err != nil {
		return 0, fmt.Errorf("vibe session %s: checkpoint: %w", sessionID, err)
	}
	if checkpoint.Count == nil {
		return 0, fmt.Errorf("vibe session %s: the checkpoint has no compaction count", sessionID)
	}
	return *checkpoint.Count, nil
}
