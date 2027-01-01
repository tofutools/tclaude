package agentd_test

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// Scenario: a Vibe agent that has talked is cloned with its conversation.
// Expected: the clone is a new agent that resumes a copy under an id of its
// own, and the source's conversation is as it was.
func TestClone_VibeCopiesTheConversation(t *testing.T) {
	home := testutil.CanonicalTempDir(t)
	t.Setenv("VIBE_HOME", home)
	f := newFlow(t)
	f.HaveGroup("crew")
	resp := f.AsHuman().SpawnWith("crew", map[string]any{"name": "mistral", "harness": "vibe"})
	require.Equalf(t, http.StatusOK, resp.Code, "body=%s", resp.Raw)

	history := harness.MustGet(harness.VibeName).History
	const sent = "7bc02c1f-1c72-422a-9238-8851afe83eb4"
	source, _, err := history.Import([]byte(`{"format":"vibe-session-json","id":"`+sent+`","model":"lab","title":"Birds","preview":"one","created":1,
"checkpoint":{"checkpoint_version":1,"context":{"messages":[]},"turn":{"type":"terminal"}},
"messages":[[{"message":{"role":"user","content":[{"type":"text","text":"remember PELICAN"}]}}]],"entries":[],
"sparse_history":{},"history_positions":{},"turn_outcomes":{},"latest_turn":null,"last_input_id":1,"snapshot_sequence":3,"watermark":1}`), sent, t.TempDir())
	require.NoError(t, err)
	// The pane moves to that conversation, as with Vibe's own /resume.
	vibeHook(t, resp.Label, map[string]any{"hook_event_name": "session_start", "session_id": source, "source": "resume", "cwd": t.TempDir()})
	before, err := history.Export(source, "")
	require.NoError(t, err)

	cloned := f.AsHuman().CloneWith(source, map[string]any{"follow_up": "go on"})
	require.Equalf(t, http.StatusOK, cloned.Code, "clone body=%s", cloned.Raw)
	require.NotEqual(t, source, cloned.NewConv)
	assert.DirExists(t, filepath.Join(home, "logs", "session", "unified", cloned.NewConv))
	copied, err := history.Export(cloned.NewConv, "")
	require.NoError(t, err)
	var got struct {
		Messages json.RawMessage `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(copied, &got))
	assert.Contains(t, string(got.Messages), "remember PELICAN")
	after, err := history.Export(source, "")
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))

	agent, err := db.AgentIDForConv(cloned.NewConv)
	require.NoError(t, err)
	assert.NotEmpty(t, agent)
	assert.NotEqual(t, resp.AgentID, agent, "a clone is a new agent")
}
