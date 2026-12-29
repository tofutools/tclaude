package chat_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// Scenario: the operator mutes a channel, a direct message and a thread. Only what names
// them counts there, and afterwards everything that came meanwhile is new.
func TestChatMute_WhatCounts(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	alpha, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(alpha.ID, flowtest.ChatAnn, "test"), "who may name everybody")
	mine := h.Send("", map[string]any{"channel": main, "body": "how far?"})
	h.MustPost(flowtest.ChatAnn, main, "before")
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": main}))
	assert.Equal(t, &flowtest.ChatMuteRow{From: "channel"}, h.Muted(main))
	assert.Empty(t, h.Unread(main))
	h.Send(flowtest.ChatAnn, map[string]any{"thread": mine.ID, "body": "nearly"})
	h.MustPost(flowtest.ChatAnn, main, "@channel lunch")
	assert.Empty(t, h.Unread(main), "neither an answer in their thread nor what names everybody")
	assert.Empty(t, h.Marks().Groups)
	assert.Zero(t, h.Marks().ForYou)
	h.MustPost(flowtest.ChatAnn, main, "@operator look")
	h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "which?", "ask": "operator"})
	assert.Equal(t, "0 2", h.Unread(main))
	assert.Equal(t, []int{1, 2}, []int{h.Marks().Waiting, h.Marks().ForYou})
	assert.NotContains(t, h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/channels", nil).Body.String(), "mute", "an agent hears nothing of it")
	h.Unmute("channel", main)
	assert.Nil(t, h.Muted(main))
	assert.Equal(t, "5 4 threads 1", h.Unread(main), "all that came meanwhile, and what was new before")
	h.Read(map[string]any{"channel": main, "all": true})

	h.MustPost(flowtest.ChatAnn, "dm:operator", "psst")
	dm := "dm:" + flowtest.ChatAgentID(t, flowtest.ChatAnn)
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": dm}))
	assert.Empty(t, h.Unread(dm))
	require.Equal(t, http.StatusOK, h.Call("", http.MethodPost, "/v1/chat/read", map[string]any{"everything": true}).Code)
	h.Unmute("channel", dm)
	assert.Equal(t, "1 1", h.Unread(dm))

	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": mine.ID}))
	h.Send(flowtest.ChatAnn, map[string]any{"thread": mine.ID, "body": "done now"})
	assert.Empty(t, h.Unread(main))
	h.MustPost(flowtest.ChatAnn, main, "elsewhere")
	assert.Equal(t, "1 0", h.Unread(main))
	h.Send(flowtest.ChatAnn, map[string]any{"thread": mine.ID, "body": "@operator see?"})
	assert.Equal(t, "1 1 threads 1", h.Unread(main))
	var list struct {
		Threads []struct{ Thread, Channel, Until string } `json:"muted_threads"`
	}
	require.NoError(t, json.Unmarshal(h.Call("", http.MethodGet, "/v1/chat/channels", nil).Body.Bytes(), &list))
	require.Len(t, list.Threads, 1)
	assert.Equal(t, mine.ID, list.Threads[0].Thread)
	h.Unmute("thread", mine.ID)
	assert.Equal(t, "3 2 threads 1", h.Unread(main))
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": mine.ID}))
	require.Equal(t, http.StatusOK, h.Call("", http.MethodPost, "/v1/chat/read", map[string]any{"everything": true}).Code)
	h.Unmute("thread", mine.ID)
	assert.Equal(t, "0 2 threads 1", h.Unread(main), "the channel is read, the muted thread is not")
}

// Scenario: a group is muted, with its subgroup and a channel that is made later, and keeps
// it under a new name. Of two mutes the longer one is shown.
func TestChatMute_AGroupWithItsSubgroups(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	beta, err := db.GetAgentGroupByName("beta")
	require.NoError(t, err)
	h.MustPost(flowtest.ChatEve, "ch:beta/main", "hello")
	assert.Equal(t, "1 0", h.Unread("ch:beta/main"))
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"group": "alpha", "for": "4h"}))
	assert.Equal(t, 1, h.Marks().Unread.Posts)
	_, err = db.SetAgentGroupParent(beta.ID, "alpha")
	require.NoError(t, err)
	assert.Zero(t, h.Marks().Unread.Posts, "it came under a muted group")
	assert.Equal(t, "alpha", h.Muted("ch:beta/main").Group)
	h.Create(flowtest.ChatAnn, "alpha", "later")
	h.MustPost(flowtest.ChatAnn, "ch:alpha/later", "x")
	assert.Empty(t, h.Unread("ch:alpha/later"))

	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": "ch:alpha/later", "for": "30m"}))
	assert.Equal(t, "group", h.Muted("ch:alpha/later").From, "the longer one")
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": "ch:alpha/later"}))
	assert.Equal(t, "channel", h.Muted("ch:alpha/later").From)

	require.Equal(t, http.StatusOK, h.Call("", http.MethodPost, "/v1/groups/alpha/rename", map[string]any{"new_name": "gamma"}).Code)
	assert.Equal(t, "gamma", h.Muted("ch:beta/main").Group)
	h.Unmute("group", "gamma")
	assert.Equal(t, "1 0", h.Unread("ch:beta/main"))
	assert.Empty(t, h.Unread("ch:gamma/later"), "muted itself")

	require.NoError(t, db.DeleteAgentGroup("beta"))
	mutes, err := db.ListChatMutes()
	require.NoError(t, err)
	assert.Len(t, mutes, 1)
}

// Scenario: a mute for four hours holds back the pushes, ends by itself, and an open page is
// told so.
func TestChatMute_EndsByItself(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	p := flowtest.NewPushFixtureOn(t, h.F)
	p.Svc.Subscribe(t, p.Dashboard, "phone")
	h.MustPost(flowtest.ChatAnn, main, "before")
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": main, "for": "4h"}))
	h.MustPost(flowtest.ChatAnn, main, "@operator look")
	p.Advance(2 * time.Minute)
	agentd.DrainPushForTest()
	assert.Empty(t, p.Svc.Pushes(), "no push, though it names them")
	assert.Empty(t, h.Unread(main), "until a time nothing counts, not even that")

	_, address := chatLiveServer(t)
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(address, "http")+"/api/chat/live", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	next := func() (m chatLiveMessage) {
		t.Helper()
		require.NoError(t, ws.SetReadDeadline(time.Now().Add(20*time.Second)))
		require.NoError(t, ws.ReadJSON(&m))
		return m
	}
	next() // what is there
	p.Advance(4 * time.Hour)
	agentd.DrainPushForTest()
	assert.Empty(t, next().Channels, "something was read, or a mute is over")
	assert.Nil(t, h.Muted(main))
	assert.Equal(t, "2 1", h.Unread(main))
	h.MustPost(flowtest.ChatAnn, main, "@operator and now")
	p.Advance(2 * time.Minute)
	agentd.DrainPushForTest()
	assert.Len(t, p.Svc.Pushes(), 2, "that it is back, and the post")
}

func TestChatMute_RefusedAndTheCommand(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	h.MustPost(flowtest.ChatAnn, main, "x")
	assert.Equal(t, http.StatusForbidden, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/mutes", map[string]any{"channel": main}).Code)
	assert.Equal(t, http.StatusForbidden, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/mutes", nil).Code)
	past := time.Now().Add(-time.Hour).Format(time.RFC3339)
	for _, wrong := range []map[string]any{{}, {"channel": main, "group": "alpha"}, {"channel": main, "until": past}, {"channel": main, "until": "soon"}, {"channel": main, "for": "4"}, {"channel": main, "for": "99999w"}, {"channel": main, "for": "4h", "until": past}} {
		assert.Equal(t, http.StatusBadRequest, h.Mute(wrong), wrong)
	}
	assert.Equal(t, http.StatusNotFound, h.Mute(map[string]any{"group": "nobody"}))

	say := func(args ...string) string {
		t.Helper()
		out, errs, rc := h.Cli("", args...)
		require.Zero(t, rc, errs)
		return out
	}
	assert.Equal(t, "Nothing is muted.\n", say("muted"))
	assert.Contains(t, say("mute", main, "--for", "4h"), main+" is muted until 20")
	assert.Contains(t, say("mute", main, "--for", "3h 45m"), main+" is muted until 20")
	assert.Contains(t, say("mute", main, "--until", "20m"), main+" is muted until 20", "either takes both")
	assert.Contains(t, say("mute", main, "--for", "tomorrow 9:00"), "09:00")
	_, wrong, rc := h.Cli("", "mute", main, "--for", "3h45")
	assert.NotZero(t, rc)
	assert.Contains(t, wrong, "3h45m")
	assert.Equal(t, "alpha is muted until you unmute it.\n", say("mute", "alpha"))
	list := say("muted")
	assert.Contains(t, list, main+"  until 20")
	assert.Contains(t, list, "group alpha  until you unmute it")
	assert.Equal(t, "alpha is not muted any more.\n", say("unmute", "alpha"))
	assert.Contains(t, say("unmute", "alpha"), "was not muted")
	_, errs, rc := h.Cli(flowtest.ChatAnn, "mute", main)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "unfollow")
}

// Scenario: the operator opens a muted thread. Nothing in it is counted, and it still says up
// to where they had read.
func TestChatMute_AThreadKeepsWhereItWasRead(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	first := h.Say(flowtest.ChatAnn, "a plan")
	read := func() int64 {
		t.Helper()
		var out struct {
			ReadSeq *int64 `json:"read_seq"`
		}
		flowtest.DecodeJSONInto(t, h.Call("", http.MethodGet, "/v1/chat/threads?post="+first.ID, nil).Body.Bytes(), &out)
		require.NotNil(t, out.ReadSeq)
		return *out.ReadSeq
	}
	assert.Zero(t, read())
	h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "one"})
	h.Read(map[string]any{"thread": first.ID})
	was := read()
	assert.Positive(t, was)
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": first.ID}))
	h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "two"})
	assert.Equal(t, was, read())
}
