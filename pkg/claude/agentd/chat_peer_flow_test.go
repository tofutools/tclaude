package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func (h *peerChatFlow) send(as http.Handler, body map[string]any) *httptest.ResponseRecorder {
	h.t.Helper()
	return testharness.Serve(as, testharness.JSONRequest(h.t, http.MethodPost, "/v1/groups/web/chat/posts", body))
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
	require.Len(t, paths, len(agentd.PeerChatRoutePatterns())-1, "every route is tried here")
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
		for who, as := range map[string]http.Handler{"operator": h.operator, "agent": h.agent} {
			rec := h.send(as, map[string]any{"channel": "plans", "body": "from afar"})
			assert.Equal(t, want, rec.Code, "%s: %s posts: %s", why, who, rec.Body.String())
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

// Whoever is of a linked machine posts and answers under the name of that machine, and reaches
// the agents here that they name.
func TestChatPeer_WhatIsPosted(t *testing.T) {
	h := newPeerChatFlow(t)
	const carl = "chat-peer-carl-0001"
	h.fh.f.HaveConvWithTitle(carl, "carl")
	h.fh.f.HaveMember("web", carl)
	bob := h.fh.peer.id.ID()
	first := h.post(h.plans, "", "the plan")

	for as, author := range map[http.Handler]db.ChatElsewhere{h.operator: {Machine: bob}, h.agent: {Machine: bob, Agent: "agt_ann"}} {
		had, err := db.ListAgentMessagesForConv(carl, 100)
		require.NoError(t, err)
		body := map[string]any{"channel": "plans", "body": "hello @carl and @channel", "key": "k1"}
		rec := h.send(as, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var sent struct {
			ID         string              `json:"id"`
			Created    bool                `json:"created"`
			Told       []map[string]string `json:"told"`
			Unresolved []string            `json:"unresolved"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &sent))
		assert.True(t, sent.Created)
		require.Len(t, sent.Told, 1)
		assert.Equal(t, "carl", sent.Told[0]["name"])
		assert.Equal(t, []string{"@channel"}, sent.Unresolved, "not everybody at once")
		for _, key := range []string{"online", "can_start", "127.0.0.1"} {
			assert.NotContains(t, rec.Body.String(), key)
		}
		p, err := db.GetChatPost(sent.ID)
		require.NoError(t, err)
		assert.Equal(t, author.String(), p.Author)
		got, err := db.ListAgentMessagesForConv(carl, 100)
		require.NoError(t, err)
		assert.Len(t, got, len(had)+1)

		// The same again is the same post.
		rec = h.send(as, body)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), sent.ID)
		assert.Contains(t, rec.Body.String(), `"created":false`)

		rec = h.send(as, map[string]any{"thread": first.ID, "body": "an answer", "ask": "carl"})
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	page := h.get(h.operator, "/v1/groups/web/chat/history?channel=plans").Body.String()
	assert.Contains(t, page, "operator@")
	assert.Contains(t, page, "ann@")
}

// What a linked machine cannot post, and where: nothing of it is stored.
func TestChatPeer_WhatIsNotPosted(t *testing.T) {
	h := newPeerChatFlow(t)
	hush, err := db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "hush", Private: true, CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	other, err := db.ChatMainChannel(h.fh.f.HaveGroup("other").ID)
	require.NoError(t, err)
	secret, away, first := h.post(hush, "", "secret"), h.post(other, "", "secret"), h.post(h.plans, "", "open")
	before, err := db.ChatVersions()
	require.NoError(t, err)
	for _, body := range []map[string]any{
		{"channel": "hush", "body": "x"}, {"channel": hush.ID, "body": "x"}, {"channel": other.ID, "body": "x"},
		{"channel": "dm:operator", "body": "x"}, {"body": "x"}, {"channel": "plans", "body": ""},
		{"thread": secret.ID, "body": "x"}, {"thread": away.ID, "body": "x"},
		{"thread": first.ID, "body": "x", "done": true}, {"channel": "plans", "body": "x", "attachment_token": "t"},
		{"channel": "plans", "body": "x", "author": "operator"}, {"channel": "plans", "body": "x", "ask": "nobody-here"},
	} {
		agentd.ResetChatPeerLimitsForTest()
		for who, as := range map[string]http.Handler{"operator": h.operator, "agent": h.agent} {
			rec := h.send(as, body)
			assert.True(t, rec.Code >= 400 && rec.Code < 500, "%s %v: %d %s", who, body, rec.Code, rec.Body.String())
		}
	}
	after, err := db.ChatVersions()
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

// The limits are the machine's: refused posts count, and a day's are counted from what is stored.
func TestChatPeer_AMachinePostsSoMuch(t *testing.T) {
	h := newPeerChatFlow(t)
	bob := h.fh.peer.id.ID()
	for range 20 {
		require.Equal(t, http.StatusNotFound, h.send(h.agent, map[string]any{"channel": "nowhere", "body": "x"}).Code)
	}
	rec := h.send(h.operator, map[string]any{"channel": "plans", "body": "x"})
	require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "your machine")
	assert.Contains(t, rec.Body.String(), `"retry_after_seconds":60`)

	agentd.ResetChatPeerLimitsForTest()
	author := db.ChatElsewhere{Machine: bob, Agent: "agt_eve"}.String()
	for range 999 {
		_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.main.ID, Author: author, AuthorName: "eve", Body: "é"})
		require.NoError(t, err)
	}
	posts, bytes, err := db.ChatPostedFrom(bob, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 999, posts)
	assert.Equal(t, int64(2*999), bytes)
	require.Equal(t, http.StatusOK, h.send(h.agent, map[string]any{"channel": "plans", "body": "the last", "key": "last"}).Code)
	rec = h.send(h.operator, map[string]any{"channel": "plans", "body": "one more"})
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusOK, h.send(h.agent, map[string]any{"channel": "plans", "body": "the last", "key": "last"}).Code, "a retry is no new post")
	posts, _, err = db.ChatPostedFrom(bob, time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.Zero(t, posts)
}
