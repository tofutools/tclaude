package startupctx

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
)

// An agent of a group is told about the chat, in the one line that it gets at
// its start and after every compaction or /clear, and only while the chat is on.
func TestIdentityPrefix_TellsOfTheChatWhileItIsOn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	line := func(group string) string { return IdentityPrefix("spawned by the human", "ann", "", "", group, "", "") }

	assert.NotContains(t, line("web"), "chat")
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: true}}))
	assert.Contains(t, line("web"), "tclaude agent chat channels")
	assert.NotContains(t, line("web"), "\n")
	assert.NotContains(t, line(""), "chat", "no group, no channels")
}
