package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testharness"
)

func (h *chatThereFlow) mutes(body map[string]any) int {
	h.t.Helper()
	return h.operatorAsks(http.MethodPost, "/v1/chat/mutes", body).Code
}

func (h *chatThereFlow) unmutes(kind, what string) bool {
	h.t.Helper()
	rec := h.operatorAsks(http.MethodDelete, "/v1/chat/mutes?"+url.Values{kind: {what}}.Encode(), nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Changed bool `json:"changed"`
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Changed
}

// allMuted are the rows of what is muted, without since when.
func (h *chatThereFlow) allMuted() []map[string]any {
	h.t.Helper()
	rec := h.operatorAsks(http.MethodGet, "/v1/chat/mutes", nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Mutes []map[string]any `json:"mutes"`
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	for _, m := range out.Mutes {
		assert.NotEmpty(h.t, m["since"])
		delete(m, "since")
	}
	return out.Mutes
}

// counted is the number on the Chat tab.
func (h *chatThereFlow) counted() int {
	h.t.Helper()
	var snapshot struct {
		Chat struct {
			ForYou int `json:"for_you"`
		} `json:"chat"`
	}
	h.t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(h.t, http.MethodGet, "/api/snapshot", nil))
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &snapshot))
	return snapshot.Chat.ForYou
}

// Scenario: the operator mutes a thread, a channel or the whole of Bob's machine. What it tells of
// stays in the list and is marked, only the question counts, and unmuted all counts again.
func TestChatMuteThere_WhatCounts(t *testing.T) {
	h := newChatThereFlow(t)
	h.question("po_000000000002", "blue or red?")
	h.has("po_000000000003", "@operator look", nil)
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000002", "asked", false).Status)
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000003", "named", false).Status)
	marked := func(want bool) {
		t.Helper()
		list := h.waiting("").There
		require.Len(t, list, 2)
		for _, one := range list {
			assert.Equal(t, want, one["muted"])
		}
	}
	marked(false)
	require.Equal(t, 2, h.counted())
	for _, one := range []struct {
		kind, what string
		row        map[string]any
	}{
		{"thread", "po_000000000003@bob", map[string]any{"thread": thereRoot + "@bob", "name": "ch:counterslop/plans@bob"}},
		{"channel", thereChannel + "@bob", map[string]any{"channel": thereChannel + "@bob", "name": "ch:counterslop/plans@bob"}},
		{"channel", "ch:counterslop/plans@bob", map[string]any{"channel": thereChannel + "@bob", "name": "ch:counterslop/plans@bob"}},
		{"machine", "bob", map[string]any{"machine": "bob", "name": "@bob"}},
	} {
		require.Equal(t, http.StatusOK, h.mutes(map[string]any{one.kind: one.what}), one.what)
		assert.Equal(t, []map[string]any{one.row}, h.allMuted())
		marked(true)
		assert.Equal(t, 1, h.counted(), one.what)
		h.silent = true
		what := one.what
		if one.kind == "thread" {
			what = one.row["thread"].(string)
		}
		assert.True(t, h.unmutes(one.kind, what), "its machine isn't needed for that")
		h.silent = false
		marked(false)
		assert.Equal(t, 2, h.counted(), one.what)
	}
	assert.Empty(t, h.sent, "the other machine isn't told")
}

// A silent machine can be muted, and what it told of. A channel that is known by name alone can't.
func TestChatMuteThere_SilentOffAndForAgents(t *testing.T) {
	h := newChatThereFlow(t)
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000003", "named", false).Status)
	h.silent = true
	assert.Equal(t, http.StatusFailedDependency, h.mutes(map[string]any{"channel": "ch:counterslop/plans@bob"}))
	assert.Equal(t, http.StatusFailedDependency, h.mutes(map[string]any{"thread": "po_0000000000aa@bob"}))
	assert.Empty(t, h.allMuted())
	for _, body := range []map[string]any{{"machine": "@bob"}, {"channel": thereChannel + "@bob"}, {"thread": "po_000000000003@bob"}} {
		assert.Equal(t, http.StatusOK, h.mutes(body), body)
	}
	require.Len(t, h.allMuted(), 3)
	assert.Equal(t, thereRoot+"@bob", h.allMuted()[2]["thread"])

	assert.Equal(t, http.StatusNotFound, h.mutes(map[string]any{"machine": "nobody"}))
	assert.Equal(t, http.StatusNotFound, h.mutes(map[string]any{"thread": thereChannel + "@bob"}))
	assert.Equal(t, http.StatusBadRequest, h.mutes(map[string]any{"machine": "bob", "channel": thereChannel + "@bob"}))
	agent := testharness.Serve(h.fh.f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/chat/mutes", map[string]any{"machine": "bob"}), h.carl))
	assert.Equal(t, http.StatusForbidden, agent.Code)

	setChatMachines(t, true, false)
	assert.Empty(t, h.allMuted())
	assert.Equal(t, http.StatusNotFound, h.mutes(map[string]any{"machine": "bob"}))
	h.fh.f.HaveGroup("@team")
	assert.Equal(t, http.StatusOK, h.mutes(map[string]any{"machine": "@team"}), "as the command writes it")
	require.Len(t, h.allMuted(), 1)
	assert.Equal(t, "@team", h.allMuted()[0]["group"])

	_, err := db.UntrustFederationPeer(h.fh.peer.id.ID())
	require.NoError(t, err)
	there, err := db.ListChatMutesThere()
	require.NoError(t, err)
	assert.Empty(t, there, "they go with the trust")
}

// Scenario: Bob's machine is muted for four hours. No push comes meanwhile, also not for a
// question, and one comes after it.
func TestChatMuteThere_PushAndTheEnd(t *testing.T) {
	h := newChatThereFlow(t)
	p := newPushFixtureOn(t, h.fh.f)
	p.svc.subscribe(t, p.dashboard, "phone")
	pushed := func(post string) int {
		t.Helper()
		h.question(post, "and?")
		require.Equal(t, proto.AckAccepted, h.tell("", post, "asked", false).Status)
		p.advance(2 * time.Minute)
		agentd.DrainPushForTest()
		agentd.WaitForBackgroundForTest()
		agentd.DrainPushForTest()
		return len(p.svc.pushes())
	}
	require.Equal(t, http.StatusOK, h.mutes(map[string]any{"machine": "bob", "for": "4h"}))
	assert.Zero(t, pushed("po_000000000002"))
	p.advance(4 * time.Hour)
	agentd.DrainPushForTest()
	assert.Empty(t, h.allMuted())
	assert.Equal(t, 1, pushed("po_000000000004"))
}

// The list of channels says of each on another machine whether it is muted, and has the threads
// and machines that are.
func TestChatMuteThere_InTheList(t *testing.T) {
	h, _, _ := newChatSharedFlow(t, func(r *http.Request) (int, string) {
		if r.URL.Query().Get("post") != "" {
			return http.StatusOK, `{"channel":{"id":"` + thereChannel + `","kind":"topic","name":"plans"},"first":{"id":"` + thereRoot + `","channel_id":"` + thereChannel + `","seq":1}}`
		}
		if r.URL.Query().Get("channel") != "" {
			return http.StatusOK, sharedPage
		}
		return http.StatusOK, `{"channels":[{"id":"` + thereChannel + `","kind":"topic","name":"plans"}]}`
	})
	type answer struct {
		Channels []struct {
			ID   string         `json:"id"`
			Mute map[string]any `json:"mute"`
		} `json:"channels"`
		Machines []map[string]any `json:"muted_machines"`
		Threads  []map[string]any `json:"muted_threads"`
	}
	list := func() (out answer, mute map[string]any) {
		t.Helper()
		rec := h.operatorAsks(http.MethodGet, "/v1/chat/channels?machines=1", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		for _, c := range out.Channels {
			if c.ID == thereChannel+"@bob" {
				return out, c.Mute
			}
		}
		t.Fatal("the channel there is not in the list")
		return out, nil
	}
	require.Equal(t, http.StatusOK, h.mutes(map[string]any{"thread": thereRoot + "@bob"}))
	out, mute := list()
	assert.Nil(t, mute, "a thread alone")
	assert.Equal(t, []map[string]any{{"thread": thereRoot + "@bob", "channel": thereChannel + "@bob"}}, out.Threads)
	assert.Empty(t, out.Machines)
	require.Equal(t, http.StatusOK, h.mutes(map[string]any{"channel": thereChannel + "@bob", "for": "1h"}))
	_, mute = list()
	assert.Equal(t, "channel", mute["from"])
	require.Equal(t, http.StatusOK, h.mutes(map[string]any{"machine": "bob"}))
	out, mute = list()
	assert.Equal(t, map[string]any{"from": "machine", "machine": "bob"}, mute, "the one that lasts longest")
	assert.Equal(t, []map[string]any{{"machine": "bob"}}, out.Machines)
}
