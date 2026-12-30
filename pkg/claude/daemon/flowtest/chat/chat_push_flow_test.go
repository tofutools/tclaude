package chat_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: the operator has a phone subscribed, and agents write in the chat.
// What is meant for the operator reaches the phone, with a link to the post and
// without its text, unless they have seen it by then.
func TestChatPush_WhatIsMeantForTheOperator(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	p := flowtest.NewPushFixtureOn(t, h.F)
	p.Svc.Subscribe(t, p.Dashboard, "phone")
	assert.Equal(t, true, p.PushState(t)["categories"].(map[string]any)["chat_posts"])
	// pushed lets the wait pass, and more than a window of the collapse.
	pushed := func() []flowtest.FakePush {
		p.Advance(2 * time.Minute)
		agentd.DrainPushForTest()
		return p.Svc.Pushes()
	}

	first := h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "just so you all know"})
	assert.Empty(t, pushed(), "not meant for the operator")
	stored, err := db.GetChatPost(first.ID)
	require.NoError(t, err)
	channel := "/chat/" + stored.ChannelID

	h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "@operator the secret plan is ready"})
	p.Advance(time.Second)
	agentd.DrainPushForTest()
	assert.Empty(t, p.Svc.Pushes(), "an open page has a moment to show it")
	got := pushed()
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: ann named you", got[0].Payload.Title)
	assert.Equal(t, "# alpha", got[0].Payload.Body)
	assert.Equal(t, channel, got[0].Payload.URL)
	assert.Equal(t, "high", got[0].Header.Get("Urgency"))

	h.Send(flowtest.ChatAnn, map[string]any{"thread": first.ID, "body": "which one?", "ask": "operator"})
	got = pushed()
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: ann asks you", got[0].Payload.Title)
	assert.Equal(t, channel+"/"+first.ID, got[0].Payload.URL, "a question opens its thread")

	h.Send(flowtest.ChatAnn, map[string]any{"thread": first.ID, "body": "@operator and this?"})
	h.Read(map[string]any{"channel": main, "all": true})
	assert.Empty(t, pushed(), "seen before it was sent")

	mine := h.Send("", map[string]any{"channel": main, "body": "how far are we?"})
	h.Send(flowtest.ChatAnn, map[string]any{"thread": mine.ID, "body": "nearly there"})
	got = pushed()
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: ann answered in your thread", got[0].Payload.Title)
	assert.Equal(t, channel+"/"+mine.ID, got[0].Payload.URL)

	h.MustPost(flowtest.ChatEve, "dm:operator", "psst")
	got = pushed()
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: eve wrote to you", got[0].Payload.Title)
	assert.Equal(t, "direct message", got[0].Payload.Body)

	// Two at once are one notification.
	h.MustPost(flowtest.ChatEve, "dm:operator", "one")
	h.MustPost(flowtest.ChatEve, "dm:operator", "two")
	got = pushed()
	require.Len(t, got, 2)
	assert.Equal(t, got[0].Payload.Tag, got[1].Payload.Tag)
	assert.Equal(t, "tclaude: 2 posts for you, direct message", got[1].Payload.Title)

	h.MustPost("", main, "@operator myself")
	assert.Empty(t, pushed(), "the operator's own post")
	h.MustPost(flowtest.ChatAnn, "dm:bob", "@operator is not here")
	assert.Empty(t, pushed(), "between agents")

	mute := func(muted bool) {
		n, err := db.SetAgentGroupNotifyEnabled("beta", !muted)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	}
	mute(true)
	h.MustPost(flowtest.ChatEve, "dm:operator", "from a muted group")
	assert.Empty(t, pushed(), "muted")
	mute(false)

	rec := testharness.Serve(p.Dashboard, testharness.JSONRequest(t, http.MethodPost, "/api/push/config", map[string]any{"categories": map[string]bool{"chat_posts": false}}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	h.MustPost(flowtest.ChatEve, "dm:operator", "psst again")
	assert.Empty(t, pushed(), "switched off")

	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Features.Chat = new(false)
	require.NoError(t, config.Save(cfg))
	assert.NotContains(t, p.PushState(t)["categories"], "chat_posts", "no switch for a chat that is off")
}

// Scenario: an agent that nobody named writes to the operator. The push says that
// it did, and nothing of what the agent's conversation is about.
func TestChatPush_AnAgentWithoutAName(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	p := flowtest.NewPushFixtureOn(t, h.F)
	p.Svc.Subscribe(t, p.Dashboard, "phone")
	require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{ConvID: flowtest.ChatEve, FirstPrompt: "the quincunx plan", Summary: "All about quincunx", IndexedAt: time.Now()}))
	h.MustPost(flowtest.ChatEve, "dm:operator", "quincunx")
	h.Send(flowtest.ChatEve, map[string]any{"channel": "ch:beta/main", "body": "quincunx?", "ask": "operator"})
	p.Advance(2 * time.Minute)
	got := flowtest.DrainPushes(t, p.Svc, 2)
	require.Len(t, got, 2)
	for _, push := range got {
		assert.Regexp(t, "^tclaude: .+ (wrote to you|asks you)$", push.Payload.Title)
		assert.NotContains(t, push.Payload.Title+push.Payload.Body, "quincunx")
	}
}

// Scenario: an agent writes to the operator and is deleted before the push goes out.
func TestChatPush_AnAgentDeletedSince(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	p := flowtest.NewPushFixtureOn(t, h.F)
	p.Svc.Subscribe(t, p.Dashboard, "phone")
	require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{ConvID: flowtest.ChatEve, FirstPrompt: "the quincunx plan", IndexedAt: time.Now()}))
	h.MustPost(flowtest.ChatEve, "dm:operator", "hello")
	_, err := db.DeleteAgentByConvID(flowtest.ChatEve)
	require.NoError(t, err)
	p.Advance(2 * time.Minute)
	got := flowtest.DrainPushes(t, p.Svc, 1)
	require.Len(t, got, 1)
	assert.Equal(t, "tclaude: An agent wrote to you", got[0].Payload.Title)
}
