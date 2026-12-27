package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

type peerChatFlow struct {
	t               *testing.T
	fh              *fedHarness
	group           *db.AgentGroup
	in              xlinkRow
	main, plans     *db.ChatChannel
	operator, agent http.Handler
}

// newPeerChatFlow has a group here with a link from bob's machine that opens its channels.
func newPeerChatFlow(t *testing.T) *peerChatFlow {
	t.Helper()
	fh := newFedHarness(t)
	agentd.ResetChatPeerLimitsForTest()
	setChatMachines(t, true, true)
	h := &peerChatFlow{t: t, fh: fh, group: fh.f.HaveGroup("web")}
	_, h.in = openTwoWayLink(t, fh, "web", nil)
	var err error
	h.main, err = db.ChatMainChannel(h.group.ID)
	require.NoError(t, err)
	h.plans, err = db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "plans", CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	bob := fh.peer.id.ID()
	h.operator, h.agent = agentd.PeerViewHandler(bob), agentd.PeerAgentViewHandlerForTest(bob, "agt_ann", "ann", "web")
	return h
}

func (h *peerChatFlow) get(as http.Handler, path string) *httptest.ResponseRecorder {
	h.t.Helper()
	return testharness.Serve(as, httptest.NewRequest(http.MethodGet, "http://peer"+path, nil))
}

func (h *peerChatFlow) post(c *db.ChatChannel, thread, body string) *db.ChatPost {
	h.t.Helper()
	p, _, err := db.AddChatPost(db.NewChatPost{ChannelID: c.ID, ReplyTo: thread, Author: db.ChatOperator, AuthorName: db.ChatOperator, Body: body})
	require.NoError(h.t, err)
	return p
}

// peerChatPaths has a path for each route that reads, all of which answer.
func (h *peerChatFlow) paths(p *db.ChatPost) map[string]string {
	return map[string]string{
		"GET /v1/groups/{name}/chat/channels": "/v1/groups/web/chat/channels",
		"GET /v1/groups/{name}/chat/history":  "/v1/groups/web/chat/history?channel=plans",
		"GET /v1/groups/{name}/chat/thread":   "/v1/groups/web/chat/thread?post=" + p.ID,
	}
}

// What opens the routes is the link, for the other machine's operator and its agents: without it,
// or with the switch off, all of them say that nothing is there.
func TestChatPeer_TheLinkOpensTheRoutes(t *testing.T) {
	h := newPeerChatFlow(t)
	bob := h.fh.peer.id.ID()
	paths := h.paths(h.post(h.plans, "", "hello"))
	require.Len(t, paths, len(agentd.PeerChatRoutePatterns()), "every route is tried here")
	d, err := db.Open()
	require.NoError(t, err)
	all := func(want int, why string) {
		t.Helper()
		for pattern, path := range paths {
			for who, as := range map[string]http.Handler{"operator": h.operator, "agent": h.agent} {
				rec := h.get(as, path)
				assert.Equal(t, want, rec.Code, "%s: %s, %s: %s", why, who, pattern, rec.Body.String())
			}
		}
	}
	all(http.StatusOK, "linked")
	_, err = d.Exec(`UPDATE federation_peers SET trust_level = 'unrestricted' WHERE instance_id = ?`, bob)
	require.NoError(t, err)
	all(http.StatusOK, "linked and unrestricted")
	setChatMachines(t, true, false)
	all(http.StatusNotFound, "not switched on")
	setChatMachines(t, true, true)
	_, err = d.Exec(`UPDATE federation_group_links SET channels_off = 1 WHERE id = ?`, h.in.ID)
	require.NoError(t, err)
	all(http.StatusNotFound, "messages only, and unrestricted")
	_, err = d.Exec(`UPDATE federation_group_links SET channels_off = 0 WHERE id = ?`, h.in.ID)
	require.NoError(t, err)
	all(http.StatusOK, "on again")

	// An agent whose machine did not check this group for it.
	rec := h.get(agentd.PeerAgentViewHandlerForTest(bob, "agt_ann", "ann", "other"), paths["GET /v1/groups/{name}/chat/channels"])
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

// A linked machine reads the group's open channels by these routes, and nothing else of the chat.
func TestChatPeer_WhatIsRead(t *testing.T) {
	h := newPeerChatFlow(t)
	hush, err := db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "hush", Private: true, CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	other, err := db.ChatMainChannel(h.fh.f.HaveGroup("other").ID)
	require.NoError(t, err)
	first := h.post(h.plans, "", "the plan")
	h.post(h.plans, first.ID, "an answer")
	secret, away := h.post(hush, "", "secret words"), h.post(other, "", "secret words")
	before, err := db.ChatVersions()
	require.NoError(t, err)

	for who, as := range map[string]http.Handler{"operator": h.operator, "agent": h.agent} {
		var list struct {
			Channels []map[string]any `json:"channels"`
		}
		rec := h.get(as, "/v1/groups/web/chat/channels")
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
		var names []any
		for _, c := range list.Channels {
			names = append(names, c["name"])
			for _, key := range []string{"admins", "links_in", "unread", "read_seq"} {
				assert.NotContains(t, c, key, who)
			}
		}
		assert.ElementsMatch(t, []any{h.main.Name, "plans"}, names, who)

		for _, ref := range []string{"plans", h.plans.ID} {
			rec = h.get(as, "/v1/groups/web/chat/history?channel="+ref)
			assert.Contains(t, rec.Body.String(), "the plan", "%s %s", who, ref)
		}
		rec = h.get(as, "/v1/groups/web/chat/thread?post="+first.ID)
		assert.Contains(t, rec.Body.String(), "an answer", who)
		assert.NotContains(t, rec.Body.String(), "127.0.0.1", "a page here is of no use there")

		for _, path := range []string{"history?channel=hush", "history?channel=" + hush.ID, "history?channel=" + other.ID, "history?channel=dm:operator",
			"thread?post=" + secret.ID, "thread?post=" + away.ID} {
			rec = h.get(as, "/v1/groups/web/chat/"+path)
			assert.Equal(t, http.StatusNotFound, rec.Code, "%s %s: %s", who, path, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), "secret words")
		}
		for _, path := range []string{"history?channel=plans&unread=1", "history?channel=plans&q=plan", "channels?along=1", "thread"} {
			assert.NotEqual(t, http.StatusOK, h.get(as, "/v1/groups/web/chat/"+path).Code, "%s %s", who, path)
		}
		for _, pattern := range agentd.ChatRoutePatterns() {
			method, path, _ := strings.Cut(pattern, " ")
			rec := testharness.Serve(as, testharness.JSONRequest(t, method, strings.NewReplacer("{post}", first.ID, "{file}", "0").Replace(path), map[string]any{}))
			assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s: %s", who, pattern, rec.Body.String())
		}
	}
	after, err := db.ChatVersions()
	require.NoError(t, err)
	assert.Equal(t, before, after, "reading changes nothing")
}

// All of a machine together has a limit, and is told so.
func TestChatPeer_AMachineReadsSoMuch(t *testing.T) {
	h := newPeerChatFlow(t)
	var rec *httptest.ResponseRecorder
	for i := range 121 {
		as := h.operator
		if i%2 == 0 {
			as = h.agent
		}
		rec = h.get(as, "/v1/groups/web/chat/channels")
	}
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Contains(t, rec.Body.String(), "your machine")
}
