package setup

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
)

func TestInstallAgentSkills_TheChatsOnlyWhileItIsOn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	claude := filepath.Join(home, ".claude", "skills")

	require.NoError(t, installAgentSkills())
	assert.FileExists(t, filepath.Join(claude, "agent-coord", "SKILL.md"))
	assert.NoDirExists(t, filepath.Join(claude, "agent-chat"))

	assert.Empty(t, agent.ChatSkillHint(), "the chat is off")

	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: true}}))
	assert.Contains(t, agent.ChatSkillHint(), "tclaude setup --install-agent-skills")
	require.NoError(t, installAgentSkills())
	assert.FileExists(t, filepath.Join(claude, "agent-chat", "SKILL.md"))
	assert.Empty(t, agent.ChatSkillHint())
	assert.FileExists(t, filepath.Join(home, ".agents", "skills", "agent-chat", "SKILL.md"))
}
