package db

import (
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"os"
	"path/filepath"
	"testing"
)

func TestStewardChatAgents(t *testing.T) {
	setupTestDB(t)
	id, _, err := EnsureAgentForConv("active-chat-fixture", "test")
	require.NoError(t, err)
	require.NoError(t, SetActiveSteward(id, "operator"))
	ids, err := StewardChatAgents()
	require.NoError(t, err)
	require.True(t, ids[id])
	path := filepath.Join(config.DataDir(), "steward-alternatives.json")
	require.NoError(t, os.WriteFile(path, []byte(`[{"agent_id":"agt_saved"},{"name":"unbound"}]`), 0600))
	ids, err = StewardChatAgents()
	require.NoError(t, err)
	require.Equal(t, map[string]bool{id: true, "agt_saved": true}, ids)
	active, err := ActiveStewardAgent()
	require.NoError(t, err)
	require.Equal(t, id, active)
}
