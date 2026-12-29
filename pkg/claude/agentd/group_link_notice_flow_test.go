package agentd_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Scenario: the update opened channels by links that were there. The operator hears of it once,
// when the chat is on, with the links that still open channels then.
func TestGroupLinkNotice_ToldOnce(t *testing.T) {
	h := newChatFlow(t)
	h.F.HaveGroup("gamma")
	there := h.LinkGroups("beta", "alpha", db.LinkModeOwnersToMembers)
	closed := h.LinkGroups("gamma", "alpha", db.LinkModeMembersToMembers)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO agent_group_link_notices (link_id) VALUES (?), (?)`, there, closed)
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE agent_group_links SET channels = 0 WHERE id = ?`, closed)
	require.NoError(t, err)
	h.LinkGroups("alpha", "gamma", db.LinkModeMembersToMembers) // made after the update
	told := func() (bodies []string) {
		rows, err := d.Query(`SELECT body FROM human_messages`)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var body string
			require.NoError(t, rows.Scan(&body))
			bodies = append(bodies, body)
		}
		require.NoError(t, rows.Err())
		return bodies
	}

	require.NoError(t, config.Save(&config.Config{}))
	done, err := agentd.TellOfGroupLinksForTest()
	require.NoError(t, err)
	assert.False(t, done, "the chat is off: it waits")
	assert.Empty(t, told())

	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: new(true)}}))
	for range 2 {
		done, err = agentd.TellOfGroupLinksForTest()
		require.NoError(t, err)
		assert.True(t, done)
	}
	require.Len(t, told(), 1)
	assert.Contains(t, told()[0], "the owners of “beta” in the channels of “alpha”")
	assert.NotContains(t, told()[0], "gamma")

	// A link of an archived group opens nothing. It is told of when the group is back.
	_, err = d.Exec(`INSERT INTO agent_group_link_notices (link_id) VALUES (?)`, there)
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE agent_groups SET archived_at = 1 WHERE name = 'alpha'`)
	require.NoError(t, err)
	done, err = agentd.TellOfGroupLinksForTest()
	require.NoError(t, err)
	assert.False(t, done)
	assert.Len(t, told(), 1)
	_, err = d.Exec(`UPDATE agent_groups SET archived_at = NULL WHERE name = 'alpha'`)
	require.NoError(t, err)
	done, err = agentd.TellOfGroupLinksForTest()
	require.NoError(t, err)
	assert.True(t, done)
	assert.Len(t, told(), 2)
}
