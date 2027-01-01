package harness

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestVibeDescriptor pins Vibe's capability surface. The
// negative half matters as much as the positive one: a contract that quietly
// appeared here would make callers act on a capability nobody backed.
func TestVibeDescriptor(t *testing.T) {
	h, ok := Get(VibeName)
	require.True(t, ok, "vibe harness is not registered")
	assert.Equal(t, "Mistral Vibe", h.DisplayName)
	require.NotNil(t, h.Spawn)
	require.NotNil(t, h.Models)
	require.NotNil(t, h.Life)

	_, err := ResolveSpawnable(VibeName)
	require.NoError(t, err)
	assert.Equal(t, "vibe", h.Spawn.Binary())
	assert.True(t, slices.Contains(SpawnBinaries(), "vibe"))
	assert.True(t, slices.Contains(SpawnBinaries(), "vibe-rs"), "the exec'd native TUI must be recognised as the harness process")

	assert.True(t, h.SupportsLaunchEnrollment(), "--session-id makes the conv-id knowable before launch")
	assert.False(t, h.NeedsSpawnSeed())
	assert.True(t, h.TmuxScrollback, "Vibe scrolls through the terminal")

	assert.True(t, h.SupportsRename())
	assert.True(t, h.SupportsCompact())
	assert.True(t, h.SupportsSoftExit())
	assert.False(t, h.SupportsRemoteControl())
	assert.NotEmpty(t, h.SignalExitKeys())

	require.NotNil(t, h.StatusExtension, "live status comes from tclaude's Vibe plugin")
	assert.True(t, h.SessionEndBestEffort, "a killed Vibe never reports session_end")

	assert.True(t, h.SupportsAsk())
	assert.True(t, h.CanReplayOneShotLaunchPosture(), "a séance continues a copy")
	assert.False(t, h.SupportsHooks())
	assert.True(t, h.SupportsConvs())
	require.NotNil(t, h.Sandbox)
	assert.Equal(t, []string{VibeSandboxOff}, h.Sandbox.Modes(), "Vibe confines nothing itself")
	assert.Equal(t, VibeSandboxOff, h.TclaudeLayerMode, "tclaude's sandbox is the boundary")
	assert.False(t, h.SupportsBuiltinOSSandbox())
	require.NotNil(t, h.Approval)
	assert.Equal(t, VibeApprovalSmartApprove, h.Approval.DefaultPolicy())
	assert.Equal(t, []string{VibeApprovalAutoApprove}, h.ConfinedApprovals,
		"Vibe has no sandbox: only an ungated posture needs tclaude's")
}

func TestVibeLifecycleTokensAreConstants(t *testing.T) {
	life := vibeLifecycle{}
	assert.Equal(t, "/rename", life.RenameCommand())
	assert.Equal(t, "/compact", life.CompactCommand())
	assert.Equal(t, "/exit", life.SoftExitCommand())
	assert.Equal(t, "", life.RemoteControlCommand())
	assert.Equal(t, "", life.FastModeCommand())
	assert.Equal(t, []string{"C-c"}, life.SoftExitPrefixKeys())
	assert.Equal(t, []string{"Escape", "C-c", "C-c", "C-c"}, life.SignalExitKeys())
}

func TestVibeSpawnerFreshLaunch(t *testing.T) {
	cmd := vibeSpawner{}.BuildCommand(SpawnSpec{
		EnvExports:    "export A=1; ",
		SessionID:     "8d3c0d5e-6f1a-4b8e-9a51-2f6f0e2c1a11",
		Name:          "ignored name",
		Model:         "mistral-large-4",
		Effort:        "high",
		ExtraArgs:     []string{"--add-dir", "it's"},
		InitialPrompt: "- hello 'world'",
	})
	assert.Equal(t, "export A=1; VIBE_EXPERIMENTAL_SHARED_APP_SERVER=0 vibe"+
		" --session-id 8d3c0d5e-6f1a-4b8e-9a51-2f6f0e2c1a11"+
		" --model mistral-large-4"+
		" --thinking high"+
		" --add-dir 'it'\\''s'"+
		" -- '- hello '\\''world'\\'''", cmd)
	assert.NotContains(t, cmd, "ignored name", "Vibe has no launch-name flag; the name must not leak into argv")
}

func TestVibeSpawnerMinimalAndResume(t *testing.T) {
	assert.Equal(t, "VIBE_EXPERIMENTAL_SHARED_APP_SERVER=0 vibe", vibeSpawner{}.BuildCommand(SpawnSpec{}))

	cmd := vibeSpawner{}.BuildCommand(SpawnSpec{
		ResumeID:      "8d3c0d5e-6f1a-4b8e-9a51-2f6f0e2c1a11",
		SessionID:     "must-not-appear",
		Model:         "mistral-5-nano",
		Effort:        "off",
		InitialPrompt: "welcome back",
	})
	assert.Equal(t, "VIBE_EXPERIMENTAL_SHARED_APP_SERVER=0 vibe --resume 8d3c0d5e-6f1a-4b8e-9a51-2f6f0e2c1a11 -- 'welcome back'", cmd)
	assert.NotContains(t, cmd, "--session-id")
	assert.NotContains(t, cmd, "--model", "Vibe applies --model to new sessions only")
	assert.NotContains(t, cmd, "--thinking", "Vibe applies --thinking to new sessions only")
}

func TestVibeSpawnerExecutablePathIsQuoted(t *testing.T) {
	cmd := vibeSpawner{}.BuildCommand(SpawnSpec{ExecutablePath: "/opt/my tools/vibe"})
	assert.Equal(t, "VIBE_EXPERIMENTAL_SHARED_APP_SERVER=0 '/opt/my tools/vibe'", cmd)
	cmd = vibeSpawner{}.BuildCommand(SpawnSpec{ExecutablePath: "/opt/vibe", ExecutableInterpreter: "/usr/bin/python3"})
	assert.Equal(t, "VIBE_EXPERIMENTAL_SHARED_APP_SERVER=0 /usr/bin/python3 /opt/vibe", cmd)
}

func TestVibeModelCatalog(t *testing.T) {
	m := vibeModels{}
	for _, ok := range []string{"mistral-large-4", "mistral-medium-3.5", "glm-5-3", "my-local-Model", "gpt-5.4"} {
		got, err := m.ValidateModel("  " + ok + " ")
		require.NoError(t, err, ok)
		assert.Equal(t, ok, got, "case and bytes are preserved")
	}
	got, err := m.ValidateModel("")
	require.NoError(t, err)
	assert.Equal(t, "", got)

	for _, bad := range []string{"opus", "Sonnet", "fable[1m]", "two words", "-x", strings.Repeat("x", 129)} {
		_, err := m.ValidateModel(bad)
		assert.Error(t, err, bad)
	}
	assert.Contains(t, m.Models(), "mistral-large-4")

	for _, level := range []string{"off", "low", "medium", "high", "xhigh", "max"} {
		got, err := m.ValidateEffort(" " + strings.ToUpper(level) + " ")
		require.NoError(t, err, level)
		assert.Equal(t, level, got)
	}
	got, err = m.ValidateEffort("")
	require.NoError(t, err)
	assert.Equal(t, "", got)
	_, err = m.ValidateEffort("extreme")
	assert.ErrorContains(t, err, "--thinking")
	assert.Equal(t, vibeThinkingLevels, m.EffortLevels())
}

func TestVibeExtraArgsAudit(t *testing.T) {
	h, ok := Get(VibeName)
	require.True(t, ok)

	for _, allowed := range [][]string{
		{"--trust"},
		{"--add-dir", "../shared"},
		{"--add-dir=../shared"},
		{"--enabled-tools", "grep", "--disabled-tools", "bash"},
		{"--output-dir", "/tmp/out"},
	} {
		assert.NoError(t, ValidateLaunchExtraArgs(h, allowed), "%v", allowed)
	}

	for _, refused := range [][]string{
		{"some positional text"},
		{"mcp"},
		{"--"},
		{"--resume"},
		{"--resume", "abc"},
		{"--resume=abc"},
		{"-c"},
		{"--continue"},
		{"--session-id", "x"},
		{"--workdir", "/tmp"},
		{"--worktree"},
		{"-p", "hi"},
		{"-phi"},
		{"--prompt=hi"},
		{"--prompt-file", "p.txt"},
		{"--max-turns", "3"},
		{"--model", "mistral-large-4"},
		{"--thinking=high"},
		{"--approval-policy", "auto-approve"},
		{"--auto-approve"},
		{"--yolo"},
		{"--smart-approve"},
		{"--agent", "reviewer"},
		{"-v"},
		{"--setup"},
		{"--check-upgrade"},
		{"--add-dir", "a", "stray"},
	} {
		err := ValidateLaunchExtraArgs(h, refused)
		assert.Error(t, err, "%v", refused)
	}
	err := ValidateLaunchExtraArgs(h, []string{"--yolo"})
	assert.ErrorContains(t, err, "the approval policy")
	assert.ErrorContains(t, err, "--ask-for-approval")
}

func TestVibeHomeAndBackup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VIBE_HOME", "")
	assert.Equal(t, home+"/.vibe", vibeHome())
	t.Setenv("VIBE_HOME", "~/custom-vibe/")
	assert.Equal(t, home+"/custom-vibe", vibeHome())
	t.Setenv("VIBE_HOME", "relative/vibe")
	assert.Equal(t, "", vibeHome(), "a relative VIBE_HOME cannot be resolved safely")
	t.Setenv("VIBE_HOME", "/srv/vibe")
	assert.Equal(t, "/srv/vibe", vibeHome())

	h := MustGet(VibeName)
	require.NotNil(t, h.Backup)
	assert.ElementsMatch(t, []string{"oidc_tokens.json"}, h.Backup.LoginFiles)
	assert.NotContains(t, h.Backup.LoginFiles, ".env", "login names apply under every root, not only Vibe's")
	stores := h.Backup.Stores()
	require.Len(t, stores, 1)
	assert.Equal(t, "/srv/vibe", stores[0].Dir)
	assert.Equal(t, ".vibe", stores[0].Default)
	assert.Contains(t, stores[0].Include, "logs/session/unified")
	assert.NotContains(t, stores[0].Include, "logs", "logs beyond the session store are not backed up")
	assert.NotContains(t, stores[0].Include, ".env", "Vibe's API key stays out of the backup")
	assert.Contains(t, stores[0].Exclude, ".env", "excluded at the store path even when a broader root holds it")
}
