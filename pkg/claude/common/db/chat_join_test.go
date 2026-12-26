package db

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What was written before a participant came is not new to them, but for what names
// them. The operator is in every open channel: one that they never opened is new to them
// for 7 days.
func TestChatUnread_FromTheJoin(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	_, err = CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	g, err := GetAgentGroupByName("alpha")
	require.NoError(t, err)
	main, err := ChatMainChannel(g.ID)
	require.NoError(t, err)
	now := time.Now()
	posts := map[int]*ChatPost{}
	post := func(n int, age time.Duration, in NewChatPost) {
		t.Helper()
		in.ChannelID, in.Author, in.Body = main.ID, "agt_bob", fmt.Sprint("post ", n)
		p, _, err := AddChatPost(in)
		require.NoError(t, err)
		require.EqualValues(t, n, p.Seq)
		mustExec(t, d, `UPDATE chat_posts SET created_at = ? WHERE id = ?`, dbTime(now.Add(-age)), p.ID)
		posts[n] = p
	}
	day := 24 * time.Hour
	post(1, 30*day, NewChatPost{})
	post(2, 29*day, NewChatPost{Mentions: []string{"agt_ann"}})
	post(3, 28*day, NewChatPost{Mentions: []string{ChatEveryone}})
	post(4, 27*day, NewChatPost{ReplyTo: posts[1].ID})
	post(5, 2*day, NewChatPost{})
	post(6, day, NewChatPost{ReplyTo: posts[1].ID, Mentions: []string{"agt_ann"}})
	post(7, time.Hour, NewChatPost{ReplyTo: posts[1].ID})
	join := func(age time.Duration) {
		mustExec(t, d, `INSERT INTO agent_group_members (group_id, agent_id, joined_at) VALUES (?, 'agt_ann', ?)
			ON CONFLICT DO UPDATE SET joined_at = excluded.joined_at`, g.ID, dbTime(now.Add(-age)))
	}
	list := func(who string) (seqs []int64, elsewhere int) {
		t.Helper()
		found, _, err := ListChatUnread(t.Context(), who, []string{main.ID}, 100)
		require.NoError(t, err)
		for _, p := range found {
			seqs = append(seqs, p.Seq)
		}
		places, err := ChatUnreadPlaces(t.Context(), who, []string{main.ID})
		require.NoError(t, err)
		for _, p := range places {
			elsewhere += p.Elsewhere
		}
		return seqs, elsewhere
	}
	of := func(who string) ChatUnread {
		t.Helper()
		all, err := ChatUnreadOf(who, nil)
		require.NoError(t, err)
		return *all[main.ID]
	}

	join(10 * day)
	u := of("agt_ann")
	assert.Equal(t, []int64{4, 3, 2}, []int64{u.ReadSeq, int64(u.Posts), int64(u.Named)}, "the mark, 5 to 7, and 2 and 6")
	seqs, elsewhere := list("agt_ann")
	assert.Equal(t, []int64{2, 5, 6, 7}, seqs, "not 3, which named those who were there")
	assert.Zero(t, elsewhere)
	seen, err := ChatUnseenIn("agt_ann", main.ID, posts[1].ID, 0)
	require.NoError(t, err)
	assert.Equal(t, ChatUnseen{Posts: 2, Authors: 1, After: 5, Whole: 4}, seen, "from the post that named her")

	u = of(ChatOperator)
	assert.Equal(t, []int64{4, 3, 0}, []int64{u.ReadSeq, int64(u.Posts), int64(u.Named)})
	seqs, elsewhere = list(ChatOperator)
	assert.Equal(t, []int64{5}, seqs)
	assert.Equal(t, 2, elsewhere, "in a thread that they are not in")

	// Left and joined again: from the new join, though she had read less.
	require.NoError(t, SetChatRead("agt_ann", ChatReading{ChannelID: main.ID, Seq: 2}))
	require.NoError(t, SetChatRead("agt_ann", ChatReading{ChannelID: main.ID, Thread: posts[1].ID, Seq: 4}))
	join(3 * time.Hour)
	seqs, _ = list("agt_ann")
	assert.Equal(t, []int64{6, 7}, seqs, "6 names her")
	seen, err = ChatUnseenIn("agt_ann", main.ID, posts[1].ID, 0)
	require.NoError(t, err)
	assert.Zero(t, seen.Whole, "she has read some of it")

	// Whoever was there from the start has all as before.
	mustExec(t, d, `INSERT INTO agent_group_members (group_id, agent_id, joined_at) VALUES (?, 'agt_dan', 1)`, g.ID)
	assert.Equal(t, 7, of("agt_dan").Posts)
	assert.Equal(t, 1, of("agt_dan").Named)

	// One who may read it without having come to it: the last 7 days.
	assert.Equal(t, 3, of("agt_guest").Posts)

	// @channel starts a thread for those who were there, and what they saw of it is not
	// in front of it.
	post(8, time.Minute, NewChatPost{ReplyTo: posts[5].ID})
	post(9, time.Second, NewChatPost{ReplyTo: posts[5].ID, Mentions: []string{ChatEveryone}})
	seen, err = ChatUnseenIn("agt_dan", main.ID, posts[5].ID, 0)
	require.NoError(t, err)
	assert.Equal(t, ChatUnseen{Posts: 1, Authors: 1, After: 8, Whole: 3}, seen)
	post(10, 0, NewChatPost{})
	require.NoError(t, SetChatRead("agt_dan", ChatReading{ChannelID: main.ID, Seq: 10}))
	post(11, 0, NewChatPost{ReplyTo: posts[10].ID, Mentions: []string{"agt_dan"}})
	seen, err = ChatUnseenIn("agt_dan", main.ID, posts[10].ID, 0)
	require.NoError(t, err)
	assert.Equal(t, ChatUnseen{Posts: 1, Authors: 1, After: 10}, seen, "he saw the post that it starts with")

	seq, err := ChatSeqBefore(main.ID, now.Add(-3*day))
	require.NoError(t, err)
	assert.EqualValues(t, 4, seq)
	first, last, err := ChatSeqRange(main.ID, posts[1].ID)
	require.NoError(t, err)
	assert.Equal(t, []int64{4, 7}, []int64{first, last})
}

// Adding a member again changes the role and not since when they are in.
func TestAddAgentGroupMember_AgainKeepsTheJoin(t *testing.T) {
	setupTestDB(t)
	id, err := CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	joined := time.Now().Add(-time.Hour)
	require.NoError(t, AddAgentGroupMember(&AgentGroupMember{GroupID: id, ConvID: "conv-1", JoinedAt: joined}))
	require.NoError(t, AddAgentGroupMember(&AgentGroupMember{GroupID: id, ConvID: "conv-1", Role: "lead"}))
	members, err := ListAgentGroupMembers(id)
	require.NoError(t, err)
	require.Len(t, members, 1)
	assert.Equal(t, "lead", members[0].Role)
	assert.True(t, members[0].JoinedAt.Equal(joined))
}
