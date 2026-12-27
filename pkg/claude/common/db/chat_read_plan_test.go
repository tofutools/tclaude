package db

import (
	"context"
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
	for name, q := range map[string]struct {
		query string
		args  []any
	}{
		"counts": {chatUnreadQuery, []any{ChatOperator, "", 0}},
		"list":   {chatUnreadList + `SELECT channel, n FROM sorted`, []any{"agt_1", "", 0}},
		"status": {chatFreshThreads, []any{"agt_1", "", 0, 3}},
		"thread": {chatUnseenQuery, []any{"agt_1", "ch_1", "po_1", 0}},
	} {
		steps, err := queryRows(d, func(s rowScanner) (p step, err error) { return p, s.Scan(&p.id, &p.parent, &p.unused, &p.detail) },
			`EXPLAIN QUERY PLAN `+q.query, q.args...)
		require.NoError(t, err, name)
		covered, byTime := false, false
		for _, s := range steps {
			if name != "thread" && (strings.HasPrefix(s.detail, "SCAN p") || strings.HasPrefix(s.detail, "SEARCH p ")) {
				assert.True(t, strings.Contains(s.detail, "seq>?") || strings.Contains(s.detail, "seq=?"), "%s: every post of a channel: %s", name, s.detail)
				covered = covered || strings.Contains(s.detail, "COVERING INDEX idx_chat_posts_new")
			}
			// The last post before somebody came is one step in the index.
			if strings.Contains(s.detail, " b ") {
				byTime = true
				assert.Contains(t, s.detail, "COVERING INDEX idx_chat_posts_time (channel_id=? AND created_at<?)", name)
			}
			assert.NotEqual(t, "SCAN b", s.detail, name)
			assert.NotContains(t, s.detail, "idx_chat_posts_author", "%s: every post of an author", name)
		}
		assert.True(t, byTime, "%s: %v", name, steps)
		assert.True(t, covered || name == "thread", "%s: %v", name, steps)
	}
}

// What is read for each post, or several times, is worked out once. Else the work grows with
// the square of what is new.
func TestChatUnread_WorksOutOnce(t *testing.T) {
	setupTestDB(t)
	plan := strings.Split(queryPlan(t, chatUnreadList+`SELECT channel, n FROM sorted WHERE wanted`, "agt_1", "", 0), "\n")
	for _, table := range []string{"marks", "named_all", "threads"} {
		n := 0
		for _, step := range plan {
			if strings.HasSuffix(step, "MATERIALIZE "+table) {
				n++
			}
			assert.False(t, strings.HasSuffix(step, "CO-ROUTINE "+table), step)
		}
		assert.Equal(t, 1, n, "%s: %v", table, plan)
	}
}

// Who takes part in a thread goes by the thread's posts, not by all that the channel names.
func TestChatThreadParticipants_ReadsTheThreadOnly(t *testing.T) {
	setupTestDB(t)
	plan := queryPlan(t, chatThreadParticipantsQuery, "po_1")
	assert.Contains(t, plan, "SEARCH n USING COVERING INDEX idx_chat_mentions_post (post_id=?)")
	assert.NotContains(t, plan, "SCAN n")
}

// A request that nobody waits for any more ends its query.
func TestListChatUnread_EndsWithItsRequest(t *testing.T) {
	setupTestDB(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err := ListChatUnread(ctx, "agt_1", nil, 10)
	assert.ErrorIs(t, err, context.Canceled)
	_, err = ChatUnreadPlaces(ctx, "agt_1", nil)
	assert.ErrorIs(t, err, context.Canceled)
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
