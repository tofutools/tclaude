package agentd_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

// Scenario: the operator has a phone subscribed, and agents write in the chat.
// What is meant for the operator reaches the phone, with a link to the post and
// without its text, unless they have seen it by then.
func TestChatPush_WhatIsMeantForTheOperator(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	p := newPushFixtureOn(t, h.f)
	p.svc.subscribe(t, p.dashboard, "phone")
	assert.Equal(t, true, p.pushState(t)["categories"].(map[string]any)["chat_posts"])
	// pushed lets the wait pass, and more than a window of the collapse.
	pushed := func() []fakePush {
		p.advance(2 * time.Minute)
		agentd.DrainPushForTest()
		return p.svc.pushes()
	}

	first := h.send(chatAnn, map[string]any{"channel": main, "body": "just so you all know"})
	assert.Empty(t, pushed(), "not meant for the operator")
	stored, err := db.GetChatPost(first.ID)
	require.NoError(t, err)
	channel := "/chat/" + stored.ChannelID

	h.send(chatAnn, map[string]any{"channel": main, "body": "@operator the secret plan is ready"})
	p.advance(time.Second)
	agentd.DrainPushForTest()
	assert.Empty(t, p.svc.pushes(), "an open page has a moment to show it")
	got := pushed()
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: ann named you", got[0].Payload.Title)
	assert.Equal(t, "# alpha", got[0].Payload.Body)
	assert.Equal(t, channel, got[0].Payload.URL)
	assert.Equal(t, "high", got[0].Header.Get("Urgency"))

	h.send(chatAnn, map[string]any{"thread": first.ID, "body": "which one?", "ask": "operator"})
	got = pushed()
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: ann asks you", got[0].Payload.Title)
	assert.Equal(t, channel+"/"+first.ID, got[0].Payload.URL, "a question opens its thread")

	h.send(chatAnn, map[string]any{"thread": first.ID, "body": "@operator and this?"})
	h.read(map[string]any{"channel": main, "all": true})
	assert.Empty(t, pushed(), "seen before it was sent")

	mine := h.send("", map[string]any{"channel": main, "body": "how far are we?"})
	h.send(chatAnn, map[string]any{"thread": mine.ID, "body": "nearly there"})
	got = pushed()
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: ann answered in your thread", got[0].Payload.Title)
	assert.Equal(t, channel+"/"+mine.ID, got[0].Payload.URL)

	h.mustPost(chatEve, "dm:operator", "psst")
	got = pushed()
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: eve wrote to you", got[0].Payload.Title)
	assert.Equal(t, "direct message", got[0].Payload.Body)

	// Two at once are one notification.
	h.mustPost(chatEve, "dm:operator", "one")
	h.mustPost(chatEve, "dm:operator", "two")
	got = pushed()
	require.Len(t, got, 2)
	assert.Equal(t, got[0].Payload.Tag, got[1].Payload.Tag)
	assert.Equal(t, "tclaude: 2 posts for you, direct message", got[1].Payload.Title)

	h.mustPost("", main, "@operator myself")
	assert.Empty(t, pushed(), "the operator's own post")
	h.mustPost(chatAnn, "dm:bob", "@operator is not here")
	assert.Empty(t, pushed(), "between agents")

	mute := func(muted bool) {
		n, err := db.SetAgentGroupNotifyEnabled("beta", !muted)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	}
	mute(true)
	h.mustPost(chatEve, "dm:operator", "from a muted group")
	assert.Empty(t, pushed(), "muted")
	mute(false)

	rec := testharness.Serve(p.dashboard, testharness.JSONRequest(t, http.MethodPost, "/api/push/config", map[string]any{"categories": map[string]bool{"chat_posts": false}}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	h.mustPost(chatEve, "dm:operator", "psst again")
	assert.Empty(t, pushed(), "switched off")

	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Features.Chat = false
	require.NoError(t, config.Save(cfg))
	assert.NotContains(t, p.pushState(t)["categories"], "chat_posts", "no switch for a chat that is off")
}
