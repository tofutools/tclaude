package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An agent that never marks a channel has all since it came as new. Its count ends at
// ChatUnreadMax; the operator's, which the dashboard sums up, does not.
func TestChatUnread_CountsForAnAgentEnd(t *testing.T) {
	setupTestDB(t)
	id, err := CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	d, err := Open()
	require.NoError(t, err)
	mustExec(t, d, `INSERT INTO agent_group_members (group_id, agent_id, joined_at) VALUES (?, 'agt_ann', 1)`, id)
	main, err := ChatMainChannel(id)
	require.NoError(t, err)
	posts := func(who string) int {
		t.Helper()
		all, err := ChatUnreadOf(who, nil)
		require.NoError(t, err)
		require.Contains(t, all, main.ID)
		return all[main.ID].Posts
	}
	for n := 1; n <= ChatUnreadMax+3; n++ {
		_, _, err := AddChatPost(NewChatPost{ChannelID: main.ID, Author: "agt_bob", Body: "x"})
		require.NoError(t, err)
		if n == 7 {
			assert.Equal(t, 7, posts("agt_ann"))
		}
	}
	assert.Equal(t, ChatUnreadMax, posts("agt_ann"))
	assert.Equal(t, ChatUnreadMax+3, posts(ChatOperator))
}
