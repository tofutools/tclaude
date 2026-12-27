package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What was in the chat before there were marks counts as read, what comes
// after does not.
func TestMigrateV360toV361_OldPostsAreRead(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	_, err = CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	g, err := GetAgentGroupByName("alpha")
	require.NoError(t, err)
	main, err := ChatMainChannel(g.ID)
	require.NoError(t, err)
	post := func(in NewChatPost) *ChatPost {
		t.Helper()
		in.ChannelID, in.Author, in.Body = main.ID, "agt_1", "hello"
		p, _, err := AddChatPost(in)
		require.NoError(t, err)
		return p
	}
	unread := func() ChatUnread {
		t.Helper()
		all, err := ChatUnreadOf(ChatOperator, nil)
		require.NoError(t, err)
		require.Contains(t, all, main.ID)
		return *all[main.ID]
	}
	first := post(NewChatPost{})
	post(NewChatPost{ReplyTo: first.ID, Mentions: []string{ChatOperator}})
	require.Equal(t, 1, unread().Named)

	require.NoError(t, migrateV360toV361(d))
	assert.Equal(t, ChatUnread{ReadSeq: 2, Threads: map[string]ChatUnreadThread{}}, unread())

	post(NewChatPost{ReplyTo: first.ID, Mentions: []string{ChatOperator}})
	assert.Equal(t, ChatUnread{ReadSeq: 2, Posts: 1, Named: 1,
		Threads: map[string]ChatUnreadThread{first.ID: {ReadSeq: 2, Named: 1, LastSeq: 3, Seq: first.Seq}}}, unread())
}
