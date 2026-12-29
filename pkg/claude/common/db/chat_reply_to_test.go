package db

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The line of the post that is answered is what it says now, and whoever polls for changes gets the
// answers to it again.
func TestChatRepliedOf(t *testing.T) {
	setupTestDB(t)
	_, c := chatGroup(t, "alpha")
	add := func(in NewChatPost) *ChatPost {
		t.Helper()
		in.ChannelID, in.Author = c.ID, ChatOperator
		p, _, err := AddChatPost(in)
		require.NoError(t, err)
		return p
	}
	root := add(NewChatPost{Body: "the plan"})
	one := add(NewChatPost{ReplyTo: root.ID, Body: "```\n\nfmt.Println()\n```"})
	to := add(NewChatPost{ReplyTo: root.ID, InReplyTo: one.ID, Body: "why?"})
	first := add(NewChatPost{ReplyTo: root.ID, InReplyTo: root.ID, Body: "yes"})
	line := func(id string) ChatReplied {
		t.Helper()
		out, err := ChatRepliedOf([]*ChatPost{root, to, first})
		require.NoError(t, err)
		require.Len(t, out, 2)
		return out[id]
	}
	assert.Equal(t, "fmt.Println()", line(one.ID).Line)
	assert.Equal(t, "the plan", line(root.ID).Line)

	changed, err := EditChatPost(one.ID, "print it", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "print it", line(one.ID).Line)
	now, err := GetChatPost(to.ID)
	require.NoError(t, err)
	assert.Equal(t, changed.Version, now.Version)
	_, err = DeleteChatPost(one.ID, ChatOperator)
	require.NoError(t, err)
	assert.False(t, line(one.ID).DeletedAt.IsZero())
	assert.Empty(t, line(one.ID).Line)

	for body, want := range map[string]string{"@only @ann\nTake plan B": "Take plan B", "@only @ann\n> which?\n\nplan B": "plan B", "@ann": "@ann", "@ann yes": "@ann yes", "> which?": "> which?",
		"@only @Front End (dev), @ann\nTake plan B": "Take plan B", "@front end (dev) yes": "@front end (dev) yes"} {
		assert.Equal(t, want, strings.TrimSpace(chatSaidLine(body, []ChatMention{{Name: "front"}, {Name: "front end (dev)"}, {Name: ""}})), body)
	}

	other := add(NewChatPost{Body: "something else"})
	for _, in := range []NewChatPost{{ReplyTo: root.ID, InReplyTo: other.ID}, {InReplyTo: root.ID}, {ReplyTo: root.ID, InReplyTo: "po_000000000000"}} {
		in.ChannelID, in.Author, in.Body = c.ID, ChatOperator, "no"
		_, _, err := AddChatPost(in)
		assert.Error(t, err)
	}
}
