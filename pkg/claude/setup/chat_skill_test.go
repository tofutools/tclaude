package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
)

// chatSkillHome is a home of its own, and where the chat's skill goes in it.
func chatSkillHome(t *testing.T) (claude, shared string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	return filepath.Join(home, ".claude", "skills", "agent-chat", "SKILL.md"), filepath.Join(home, ".agents", "skills", "agent-chat", "SKILL.md")
}

func chatSkillState(t *testing.T) string {
	t.Helper()
	state, err := agent.ChatSkillState()
	require.NoError(t, err)
	return state
}

func TestInstallAgentSkills_TheChatsNotWhileItIsOff(t *testing.T) {
	claude, shared := chatSkillHome(t)
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: new(false)}}))

	out := captureStdout(t, func() { require.NoError(t, installExtras(&Params{InstallAgentSkills: true})) })
	assert.FileExists(t, filepath.Join(filepath.Dir(filepath.Dir(claude)), "agent-coord", "SKILL.md"))
	assert.NoFileExists(t, claude)
	assert.Contains(t, out, "tclaude setup --install-chat-skills", "says what it left out")
	assert.Equal(t, agent.ChatSkillMissing, chatSkillState(t))
	assert.Empty(t, agent.ChatSkillHint(), "the chat is off")

	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: new(true)}}))
	assert.Contains(t, agent.ChatSkillHint(), "tclaude setup --install-chat-skills")
	out = captureStdout(t, func() { require.NoError(t, installExtras(&Params{InstallAll: true})) })
	assert.NotContains(t, out, "Left out")
	assert.FileExists(t, claude)
	assert.FileExists(t, shared)
	assert.Empty(t, agent.ChatSkillHint())
	assert.Equal(t, agent.ChatSkillInstalled, chatSkillState(t))
}

// Scenario: setup runs once in an empty home, with no daemon, database or config. The chat's skill is
// there wherever the other skills are. Only a chat that was switched off has it left out.
func TestInstallSkills_HaveTheChatsUnlessItIsOff(t *testing.T) {
	for flag, params := range map[string]Params{"--install-all": {InstallAll: true}, "--install-agent-skills": {InstallAgentSkills: true}} {
		for name, says := range map[string]*bool{"empty home": nil, "on": new(true), "off": new(false)} {
			t.Run(flag+", "+name, func(t *testing.T) {
				claude, _ := chatSkillHome(t)
				home := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(claude))))
				if says != nil {
					require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: says}}))
				}
				out := captureStdout(t, func() { require.NoError(t, installExtras(&params)) })
				var others, chats []string
				require.NoError(t, filepath.WalkDir(home, func(path string, _ os.DirEntry, err error) error {
					if root, ok := strings.CutSuffix(path, "/agent-coord/SKILL.md"); ok {
						others = append(others, root)
					} else if root, ok := strings.CutSuffix(path, "/agent-chat/SKILL.md"); ok {
						chats = append(chats, root)
					}
					return err
				}))
				require.Len(t, others, 3, "Claude Code, the shared folder and Codex")
				if says != nil && !*says {
					assert.Empty(t, chats)
					assert.Contains(t, out, "tclaude setup --install-chat-skills", "says what it left out")
				} else {
					assert.ElementsMatch(t, others, chats)
				}
				cfg, err := config.Load()
				require.NoError(t, err)
				if says == nil {
					assert.False(t, cfg.ChatDecided(), "setup decides nothing")
				} else {
					assert.Equal(t, says, cfg.Features.Chat)
				}
			})
		}
	}
}

func TestInstallChatSkills_BeforeTheChatIsOn(t *testing.T) {
	claude, shared := chatSkillHome(t)

	out := captureStdout(t, func() {
		require.NoError(t, installExtras(&Params{InstallAgentSkills: true, InstallChatSkills: true}))
	})
	assert.NotContains(t, out, "Left out")
	assert.FileExists(t, claude)
	assert.FileExists(t, shared)
	assert.NoFileExists(t, config.ConfigPath(), "it turns nothing on")
	assert.Equal(t, agent.ChatSkillInstalled, chatSkillState(t))

	// An old one does not stay, also while the chat is off.
	require.NoError(t, os.WriteFile(claude, []byte("old"), 0o644))
	assert.Equal(t, agent.ChatSkillOutdated, chatSkillState(t))
	require.NoError(t, installExtras(&Params{InstallAgentSkills: true}))
	assert.Equal(t, agent.ChatSkillInstalled, chatSkillState(t))

	require.NoError(t, os.Remove(shared))
	assert.Equal(t, agent.ChatSkillOutdated, chatSkillState(t), "a harness has none")

	// One that cannot be read does not stop the other extras while the chat is off.
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: new(false)}}))
	require.NoError(t, os.Remove(claude))
	require.NoError(t, os.Mkdir(claude, 0o755))
	out = captureStdout(t, func() { require.NoError(t, installExtras(&Params{InstallAgentSkills: true})) })
	assert.Contains(t, out, "Left the chat's skill as it is")
}
