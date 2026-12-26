package db

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The dashboard counts what is new all the time: that must not go through the posts
// that are read, nor fetch the text of those that are not.
func TestChatUnread_GoesThroughNewPostsOnly(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	type step struct {
		id, parent, unused int
		detail             string
	}
	steps, err := queryRows(d, func(s rowScanner) (p step, err error) { return p, s.Scan(&p.id, &p.parent, &p.unused, &p.detail) },
		`EXPLAIN QUERY PLAN `+chatUnreadQuery, ChatOperator, "", 0)
	require.NoError(t, err)
	covered := false
	for _, s := range steps {
		if strings.HasPrefix(s.detail, "SCAN p") || strings.HasPrefix(s.detail, "SEARCH p ") {
			assert.True(t, strings.Contains(s.detail, "seq>?") || strings.Contains(s.detail, "seq=?"), "every post of a channel: %s", s.detail)
			covered = covered || strings.Contains(s.detail, "COVERING INDEX idx_chat_posts_new")
		}
	}
	assert.True(t, covered, "%v", steps)
}

// The operator's counts depend on no message between two agents.
func TestChatOperatorVersions(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	_, err = CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	g, err := GetAgentGroupByName("alpha")
	require.NoError(t, err)
	main, err := ChatMainChannel(g.ID)
	require.NoError(t, err)
	mustExec(t, d, `INSERT INTO chat_channels (id, kind, private, created_at) VALUES ('ch_theirs', 'direct', 1, 1), ('ch_mine', 'direct', 1, 1)`)
	mustExec(t, d, `INSERT INTO chat_members (channel_id, participant, added_at) VALUES
		('ch_theirs', 'agt_1', 1), ('ch_theirs', 'agt_2', 1), ('ch_mine', 'agt_1', 1), ('ch_mine', 'operator', 1)`)
	got, err := ChatOperatorVersions()
	require.NoError(t, err)
	assert.Contains(t, got, main.ID)
	assert.Contains(t, got, "ch_mine")
	assert.NotContains(t, got, "ch_theirs")

	members, err := ListChatDirectMembers("")
	require.NoError(t, err)
	assert.Len(t, members, 2)
	assert.Len(t, members["ch_theirs"], 2)
	members, err = ListChatDirectMembers(ChatOperator)
	require.NoError(t, err)
	assert.Len(t, members, 1)
	assert.Len(t, members["ch_mine"], 2)
}
