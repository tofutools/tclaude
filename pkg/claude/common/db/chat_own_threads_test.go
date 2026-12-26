package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Answers that were in the operator's threads before the update are no news after it; the
// next ones are.
func TestMigrateV373toV374_OnlyWhatComesLater(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	group, err := CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	main, err := ChatMainChannel(group)
	require.NoError(t, err)
	add := func(by, thread string) *ChatPost {
		t.Helper()
		p, _, err := AddChatPost(NewChatPost{ChannelID: main.ID, ReplyTo: thread, Author: by, Body: "x"})
		require.NoError(t, err)
		return p
	}
	named := func() int {
		t.Helper()
		unread, err := ChatUnreadOf(ChatOperator, nil)
		require.NoError(t, err)
		return unread[main.ID].Named
	}
	began, theirs, other := add(ChatOperator, ""), add("agt_1", ""), add("agt_1", "")
	add(ChatOperator, theirs.ID)
	for _, root := range []*ChatPost{began, theirs, other} {
		add("agt_1", root.ID)
	}
	// As it was before.
	mustExec(t, d, `UPDATE chat_read SET follows = 0`)
	mustExec(t, d, `DELETE FROM chat_read WHERE root_id = ?`, began.ID)
	require.NoError(t, migrateV373toV374(d))
	assert.Zero(t, named())
	for _, root := range []*ChatPost{began, theirs, other} {
		add("agt_1", root.ID)
	}
	assert.Equal(t, 2, named())
}
