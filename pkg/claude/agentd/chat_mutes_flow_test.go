package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

type chatMuteRow struct{ Until, From, Group string }

func (h *chatFlow) mute(body map[string]any) int {
	h.t.Helper()
	return h.call("", http.MethodPost, "/v1/chat/mutes", body).Code
}

func (h *chatFlow) unmute(kind, what string) {
	h.t.Helper()
	rec := h.call("", http.MethodDelete, "/v1/chat/mutes?"+url.Values{kind: {what}}.Encode(), nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
}

// muted is the channel's mute in the operator's list, nil without one.
func (h *chatFlow) muted(address string) *chatMuteRow {
	h.t.Helper()
	rec := h.call("", http.MethodGet, "/v1/chat/channels", nil)
	var out struct {
		Channels []struct {
			Address string
			Mute    *chatMuteRow
		}
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	for _, c := range out.Channels {
		if c.Address == address {
			return c.Mute
		}
	}
	h.t.Fatal("no channel " + address)
	return nil
}

// Scenario: the operator mutes a channel, a direct message and a thread. Only what names
// them counts there, and afterwards everything that came meanwhile is new.
func TestChatMute_WhatCounts(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	alpha, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(alpha.ID, chatAnn, "test"), "who may name everybody")
	mine := h.send("", map[string]any{"channel": main, "body": "how far?"})
	h.mustPost(chatAnn, main, "before")
	require.Equal(t, http.StatusOK, h.mute(map[string]any{"channel": main}))
	assert.Equal(t, &chatMuteRow{From: "channel"}, h.muted(main))
	assert.Empty(t, h.unread(main))
	h.send(chatAnn, map[string]any{"thread": mine.ID, "body": "nearly"})
	h.mustPost(chatAnn, main, "@channel lunch")
	assert.Empty(t, h.unread(main), "neither an answer in their thread nor what names everybody")
	assert.Empty(t, h.marks().Groups)
	assert.Zero(t, h.marks().ForYou)
	h.mustPost(chatAnn, main, "@operator look")
	h.send(chatAnn, map[string]any{"channel": main, "body": "which?", "ask": "operator"})
	assert.Equal(t, "0 2", h.unread(main))
	assert.Equal(t, []int{1, 2}, []int{h.marks().Waiting, h.marks().ForYou})
	assert.NotContains(t, h.call(chatBob, http.MethodGet, "/v1/chat/channels", nil).Body.String(), "mute", "an agent hears nothing of it")
	h.unmute("channel", main)
	assert.Nil(t, h.muted(main))
	assert.Equal(t, "5 4 threads 1", h.unread(main), "all that came meanwhile, and what was new before")
	h.read(map[string]any{"channel": main, "all": true})

	h.mustPost(chatAnn, "dm:operator", "psst")
	dm := "dm:" + chatAgentID(t, chatAnn)
	require.Equal(t, http.StatusOK, h.mute(map[string]any{"channel": dm}))
	assert.Empty(t, h.unread(dm))
	require.Equal(t, http.StatusOK, h.call("", http.MethodPost, "/v1/chat/read", map[string]any{"everything": true}).Code)
	h.unmute("channel", dm)
	assert.Equal(t, "1 1", h.unread(dm))

	require.Equal(t, http.StatusOK, h.mute(map[string]any{"thread": mine.ID}))
	h.send(chatAnn, map[string]any{"thread": mine.ID, "body": "done now"})
	assert.Empty(t, h.unread(main))
	h.mustPost(chatAnn, main, "elsewhere")
	assert.Equal(t, "1 0", h.unread(main))
	h.send(chatAnn, map[string]any{"thread": mine.ID, "body": "@operator see?"})
	assert.Equal(t, "1 1 threads 1", h.unread(main))
	var list struct {
		Threads []struct{ Thread, Channel, Until string } `json:"muted_threads"`
	}
	require.NoError(t, json.Unmarshal(h.call("", http.MethodGet, "/v1/chat/channels", nil).Body.Bytes(), &list))
	require.Len(t, list.Threads, 1)
	assert.Equal(t, mine.ID, list.Threads[0].Thread)
	h.unmute("thread", mine.ID)
	assert.Equal(t, "3 2 threads 1", h.unread(main))
	require.Equal(t, http.StatusOK, h.mute(map[string]any{"thread": mine.ID}))
	require.Equal(t, http.StatusOK, h.call("", http.MethodPost, "/v1/chat/read", map[string]any{"everything": true}).Code)
	h.unmute("thread", mine.ID)
	assert.Equal(t, "0 2 threads 1", h.unread(main), "the channel is read, the muted thread is not")
}

// Scenario: a group is muted, with its subgroup and a channel that is made later, and keeps
// it under a new name. Of two mutes the longer one is shown.
func TestChatMute_AGroupWithItsSubgroups(t *testing.T) {
	h := newChatFlow(t)
	beta, err := db.GetAgentGroupByName("beta")
	require.NoError(t, err)
	h.mustPost(chatEve, "ch:beta/main", "hello")
	assert.Equal(t, "1 0", h.unread("ch:beta/main"))
	require.Equal(t, http.StatusOK, h.mute(map[string]any{"group": "alpha", "for": "4h"}))
	assert.Equal(t, 1, h.marks().Unread.Posts)
	_, err = db.SetAgentGroupParent(beta.ID, "alpha")
	require.NoError(t, err)
	assert.Zero(t, h.marks().Unread.Posts, "it came under a muted group")
	assert.Equal(t, "alpha", h.muted("ch:beta/main").Group)
	h.create(chatAnn, "alpha", "later")
	h.mustPost(chatAnn, "ch:alpha/later", "x")
	assert.Empty(t, h.unread("ch:alpha/later"))

	require.Equal(t, http.StatusOK, h.mute(map[string]any{"channel": "ch:alpha/later", "for": "30m"}))
	assert.Equal(t, "group", h.muted("ch:alpha/later").From, "the longer one")
	require.Equal(t, http.StatusOK, h.mute(map[string]any{"channel": "ch:alpha/later"}))
	assert.Equal(t, "channel", h.muted("ch:alpha/later").From)

	require.Equal(t, http.StatusOK, h.call("", http.MethodPost, "/v1/groups/alpha/rename", map[string]any{"new_name": "gamma"}).Code)
	assert.Equal(t, "gamma", h.muted("ch:beta/main").Group)
	h.unmute("group", "gamma")
	assert.Equal(t, "1 0", h.unread("ch:beta/main"))
	assert.Empty(t, h.unread("ch:gamma/later"), "muted itself")

	require.NoError(t, db.DeleteAgentGroup("beta"))
	mutes, err := db.ListChatMutes()
	require.NoError(t, err)
	assert.Len(t, mutes, 1)
}

// Scenario: a mute for four hours holds back the pushes, ends by itself, and an open page is
// told so.
func TestChatMute_EndsByItself(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	p := newPushFixtureOn(t, h.f)
	p.svc.subscribe(t, p.dashboard, "phone")
	h.mustPost(chatAnn, main, "before")
	require.Equal(t, http.StatusOK, h.mute(map[string]any{"channel": main, "for": "4h"}))
	h.mustPost(chatAnn, main, "@operator look")
	p.advance(2 * time.Minute)
	agentd.DrainPushForTest()
	assert.Empty(t, p.svc.pushes(), "no push, though it names them")
	assert.Equal(t, "0 1", h.unread(main))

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
	p.advance(4 * time.Hour)
	agentd.DrainPushForTest()
	assert.Empty(t, next().Channels, "something was read, or a mute is over")
	assert.Nil(t, h.muted(main))
	assert.Equal(t, "2 1", h.unread(main))
	h.mustPost(chatAnn, main, "@operator and now")
	p.advance(2 * time.Minute)
	agentd.DrainPushForTest()
	assert.Len(t, p.svc.pushes(), 1)
}

func TestChatMute_RefusedAndTheCommand(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	h.mustPost(chatAnn, main, "x")
	assert.Equal(t, http.StatusForbidden, h.call(chatAnn, http.MethodPost, "/v1/chat/mutes", map[string]any{"channel": main}).Code)
	assert.Equal(t, http.StatusForbidden, h.call(chatAnn, http.MethodGet, "/v1/chat/mutes", nil).Code)
	past := time.Now().Add(-time.Hour).Format(time.RFC3339)
	for _, wrong := range []map[string]any{{}, {"channel": main, "group": "alpha"}, {"channel": main, "until": past}, {"channel": main, "until": "soon"}, {"channel": main, "for": "4"}, {"channel": main, "for": "99999w"}, {"channel": main, "for": "4h", "until": past}} {
		assert.Equal(t, http.StatusBadRequest, h.mute(wrong), wrong)
	}
	assert.Equal(t, http.StatusNotFound, h.mute(map[string]any{"group": "nobody"}))

	say := func(args ...string) string {
		t.Helper()
		out, errs, rc := h.cli("", args...)
		require.Zero(t, rc, errs)
		return out
	}
	assert.Equal(t, "Nothing is muted.\n", say("muted"))
	assert.Contains(t, say("mute", main, "--for", "4h"), main+" is muted until 20")
	assert.Equal(t, "alpha is muted until you unmute it.\n", say("mute", "alpha"))
	list := say("muted")
	assert.Contains(t, list, main+"  until 20")
	assert.Contains(t, list, "group alpha  until you unmute it")
	assert.Equal(t, "alpha is not muted any more.\n", say("unmute", "alpha"))
	assert.Contains(t, say("unmute", "alpha"), "was not muted")
	_, errs, rc := h.cli(chatAnn, "mute", main)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "unfollow")
}

// Scenario: the operator opens a muted thread. Nothing in it is counted, and it still says up
// to where they had read.
func TestChatMute_AThreadKeepsWhereItWasRead(t *testing.T) {
	h := newChatFlow(t)
	first := h.say(chatAnn, "a plan")
	read := func() int64 {
		t.Helper()
		var out struct {
			ReadSeq *int64 `json:"read_seq"`
		}
		decodeJSONInto(t, h.call("", http.MethodGet, "/v1/chat/threads?post="+first.ID, nil).Body.Bytes(), &out)
		require.NotNil(t, out.ReadSeq)
		return *out.ReadSeq
	}
	assert.Zero(t, read())
	h.send(chatBob, map[string]any{"thread": first.ID, "body": "one"})
	h.read(map[string]any{"thread": first.ID})
	was := read()
	assert.Positive(t, was)
	require.Equal(t, http.StatusOK, h.mute(map[string]any{"thread": first.ID}))
	h.send(chatBob, map[string]any{"thread": first.ID, "body": "two"})
	assert.Equal(t, was, read())
}
