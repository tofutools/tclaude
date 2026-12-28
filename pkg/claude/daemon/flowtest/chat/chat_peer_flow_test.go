package chat_test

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
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type peerChatFlow struct {
	t           *testing.T
	fh          *flowtest.FedHarness
	group       *db.AgentGroup
	in          flowtest.XlinkRow
	main, plans *db.ChatChannel
	// id is the group's identity, by which another machine asks for it.
	id              string
	operator, agent http.Handler
}

// newPeerChatFlow has a group here with a link from bob's machine that opens its channels.
func newPeerChatFlow(t *testing.T) *peerChatFlow {
	t.Helper()
	fh := flowtest.NewFedHarness(t)
	chat.ResetChatPeerLimitsForTest()
	flowtest.SetChatMachines(t, true, true)
	h := &peerChatFlow{t: t, fh: fh, group: fh.F.HaveGroup("web")}
	_, h.in = flowtest.OpenTwoWayLink(t, fh, "web", nil)
	var err error
	h.id, err = db.FederationGroupIdentity(h.group.ID)
	require.NoError(t, err)
	h.main, err = db.ChatMainChannel(h.group.ID)
	require.NoError(t, err)
	h.plans, err = db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "plans", CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	bob := fh.Peer.Id.ID()
	h.operator, h.agent = agentd.PeerViewHandler(bob), agentd.PeerAgentViewHandlerForTest(bob, "agt_ann", "ann", h.id)
	return h
}

func (h *peerChatFlow) get(as http.Handler, path string) *httptest.ResponseRecorder {
	h.t.Helper()
	return testharness.Serve(as, httptest.NewRequest(http.MethodGet, "http://peer"+path, nil))
}

func (h *peerChatFlow) send(as http.Handler, body map[string]any) *httptest.ResponseRecorder {
	h.t.Helper()
	return testharness.Serve(as, testharness.JSONRequest(h.t, http.MethodPost, "/v1/groups/"+h.id+"/chat/posts", body))
}

func (h *peerChatFlow) post(c *db.ChatChannel, thread, body string) *db.ChatPost {
	h.t.Helper()
	p, _, err := db.AddChatPost(db.NewChatPost{ChannelID: c.ID, ReplyTo: thread, Author: db.ChatOperator, AuthorName: db.ChatOperator, Body: body})
	require.NoError(h.t, err)
	return p
}

// member is an agent of the group with this name; it returns its id.
func (h *peerChatFlow) member(name string) string {
	h.t.Helper()
	conv := "chat-peer-" + name
	h.fh.F.HaveConvWithTitle(conv, name)
	h.fh.F.HaveMember("web", conv)
	id, err := db.AgentIDForConv(conv)
	require.NoError(h.t, err)
	return id
}

// peerChatPaths has a path for each route that reads, all of which answer.
func (h *peerChatFlow) paths(p *db.ChatPost) map[string]string {
	return map[string]string{
		"GET /v1/groups/{name}/chat/channels": "/v1/groups/" + h.id + "/chat/channels",
		"GET /v1/groups/{name}/chat/history":  "/v1/groups/" + h.id + "/chat/history?channel=plans",
		"GET /v1/groups/{name}/chat/thread":   "/v1/groups/" + h.id + "/chat/thread?post=" + p.ID,
		"GET /v1/groups/{name}/chat/files":    "/v1/groups/" + h.id + "/chat/files?post=" + p.ID,
		"GET /v1/groups/{name}/chat/search":   "/v1/groups/" + h.id + "/chat/search?channel=plans&q=hello",
	}
}

// What opens the routes is the link, for the other machine's operator and its agents: without it,
// or with the switch off, all of them say that nothing is there.
func TestChatPeer_TheLinkOpensTheRoutes(t *testing.T) {
	h := newPeerChatFlow(t)
	bob := h.fh.Peer.Id.ID()
	paths := h.paths(h.post(h.plans, "", "hello"))
	require.Len(t, paths, len(chat.PeerChatRoutePatterns())-5, "every route that reads is tried here, with a post, a thread that is settled, an offer of a file and a piece of it")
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
			hash, files := sha256Hex([]byte("x")), "/v1/groups/"+h.id+"/chat/files"
			rec = testharness.Serve(as, testharness.JSONRequest(t, http.MethodPost, files, map[string]any{"channel": "plans", "files": []any{map[string]any{"name": "x", "size": 1, "sha256": hash}}}))
			assert.Equal(t, want, rec.Code, "%s: %s offers a file: %s", why, who, rec.Body.String())
			rec = testharness.Serve(as, httptest.NewRequest(http.MethodPost, "http://peer"+files+"/piece?size=1&offset=0&sha256="+hash, strings.NewReader("x")))
			assert.Equal(t, want, rec.Code, "%s: %s sends a piece: %s", why, who, rec.Body.String())
		}
	}
	all(http.StatusOK, "linked")
	_, err = d.Exec(`UPDATE federation_peers SET trust_level = 'unrestricted' WHERE instance_id = ?`, bob)
	require.NoError(t, err)
	all(http.StatusOK, "linked and unrestricted")
	flowtest.SetChatMachines(t, true, false)
	all(http.StatusNotFound, "not switched on")
	flowtest.SetChatMachines(t, true, true)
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
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:1"))
	hush, err := db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "hush", Private: true, CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	other, err := db.ChatMainChannel(h.fh.F.HaveGroup("other").ID)
	require.NoError(t, err)
	h.member("dora")
	_, err = db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "hers", CreatedBy: h.member("carl")})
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
		rec := h.get(as, "/v1/groups/"+h.id+"/chat/channels")
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
		var names []any
		for _, c := range list.Channels {
			names = append(names, c["name"])
			for _, key := range []string{"admins", "links_in", "unread", "read_seq"} {
				assert.NotContains(t, c, key, who)
			}
		}
		assert.ElementsMatch(t, []any{h.main.Name, "plans", "hers"}, names, who)

		for _, ref := range []string{"plans", h.plans.ID} {
			rec = h.get(as, "/v1/groups/"+h.id+"/chat/history?channel="+ref)
			assert.Contains(t, rec.Body.String(), "the plan", "%s %s", who, ref)
		}
		rec = h.get(as, "/v1/groups/"+h.id+"/chat/thread?post="+first.ID)
		assert.Contains(t, rec.Body.String(), "an answer", who)
		assert.NotContains(t, rec.Body.String(), "127.0.0.1", "a page here is of no use there")

		for _, path := range []string{"history?channel=hush", "history?channel=" + hush.ID, "history?channel=" + other.ID, "history?channel=dm:operator",
			"thread?post=" + secret.ID, "thread?post=" + away.ID,
			"history?q=secret&channel=" + hush.ID, "search?q=secret&channel=hush", "search?q=secret&channel=" + hush.ID, "search?q=secret&channel=" + other.ID} {
			rec = h.get(as, "/v1/groups/"+h.id+"/chat/"+path)
			assert.Equal(t, http.StatusNotFound, rec.Code, "%s %s: %s", who, path, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), "secret words")
		}
		for _, path := range []string{"history?channel=plans&unread=1", "history?channel=plans&new_after=1", "channels?along=1", "thread", "search?q=plan", "search?channel=plans&q=plan&in=ch:web/main"} {
			assert.NotEqual(t, http.StatusOK, h.get(as, "/v1/groups/"+h.id+"/chat/"+path).Code, "%s %s", who, path)
		}
		for _, pattern := range chat.ChatRoutePatterns() {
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
	t.Cleanup(agentd.HoldPerMinuteForTest())
	var rec *httptest.ResponseRecorder
	for i := range 121 {
		as := h.operator
		if i%2 == 0 {
			as = h.agent
		}
		rec = h.get(as, "/v1/groups/"+h.id+"/chat/channels")
	}
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Contains(t, rec.Body.String(), "your machine")
}

// Whoever is of a linked machine posts and answers under the name of that machine, and reaches
// the agents here that they name.
func TestChatPeer_WhatIsPosted(t *testing.T) {
	h := newPeerChatFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:1"))
	h.member("carl")
	const carl = "chat-peer-carl"
	bob := h.fh.Peer.Id.ID()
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
	page := h.get(h.operator, "/v1/groups/"+h.id+"/chat/history?channel=plans").Body.String()
	assert.Contains(t, page, "operator@")
	assert.Contains(t, page, "ann@")
}

// What a linked machine cannot post, and where: nothing of it is stored.
func TestChatPeer_WhatIsNotPosted(t *testing.T) {
	h := newPeerChatFlow(t)
	hush, err := db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "hush", Private: true, CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	other, err := db.ChatMainChannel(h.fh.F.HaveGroup("other").ID)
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
		chat.ResetChatPeerLimitsForTest()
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
	t.Cleanup(agentd.HoldPerMinuteForTest())
	bob := h.fh.Peer.Id.ID()
	for range 20 {
		require.Equal(t, http.StatusNotFound, h.send(h.agent, map[string]any{"channel": "nowhere", "body": "x"}).Code)
	}
	rec := h.send(h.operator, map[string]any{"channel": "plans", "body": "x"})
	require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "your machine")
	assert.Contains(t, rec.Body.String(), `"retry_after_seconds":60`)

	chat.ResetChatPeerLimitsForTest()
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

// All reasons for which a group is not open have one answer, and nothing is stored for the asking.
func TestChatPeer_NothingIsThere(t *testing.T) {
	h := newPeerChatFlow(t)
	unlinked, err := db.FederationGroupIdentity(h.fh.F.HaveGroup("not-linked").ID)
	require.NoError(t, err)
	before, err := db.ChatVersions()
	require.NoError(t, err)
	bob := h.fh.Peer.Id.ID()
	answers := map[string]bool{}
	ask := func(group string) {
		for _, as := range []http.Handler{agentd.PeerViewHandler(bob), agentd.PeerAgentViewHandlerForTest(bob, "agt_ann", "ann", group)} {
			rec := h.get(as, "/v1/groups/"+group+"/chat/channels")
			assert.Equal(t, http.StatusNotFound, rec.Code, group)
			answers[rec.Body.String()] = true
		}
	}
	ask("no-such-group")
	ask(unlinked)
	ask("web") // a name is no identity
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE federation_group_links SET channels_off = 1 WHERE id = ?`, h.in.ID)
	require.NoError(t, err)
	ask(h.id)
	assert.Len(t, answers, 1, "%v", answers)
	after, err := db.ChatVersions()
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

// A key is its sender's, machine included.
func TestChatPeer_AKeyIsItsSenders(t *testing.T) {
	h := newPeerChatFlow(t)
	h.member("carl")
	seen := map[string]bool{}
	body := map[string]any{"channel": "plans", "body": "the same", "key": "k"}
	for _, as := range []http.Handler{h.operator, h.agent, agentd.PeerAgentViewHandlerForTest(h.fh.Peer.Id.ID(), "agt_eve", "eve", h.id)} {
		rec := h.send(as, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var sent struct {
			ID      string `json:"id"`
			Created bool   `json:"created"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &sent))
		assert.True(t, sent.Created)
		seen[sent.ID] = true
	}
	for _, by := range []string{db.ChatOperator, db.ChatElsewhere{Machine: "inst_another", Agent: "agt_ann"}.String()} {
		used, err := db.ChatKeyUsed(h.plans.ID, by, "k")
		require.NoError(t, err)
		assert.False(t, used, by)
	}
	assert.Len(t, seen, 3)
}

// Where the operator here meets a question from another machine, it says from which.
func TestChatPeer_AQuestionToTheOperator(t *testing.T) {
	h := newPeerChatFlow(t)
	p := flowtest.NewPushFixtureOn(t, h.fh.F)
	p.Svc.Subscribe(t, p.Dashboard, "phone")
	rec := h.send(h.agent, map[string]any{"channel": "plans", "body": "which one?", "ask": "operator"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "status", "nor is told whether they are there")
	waiting := flowtest.FedHuman(t, h.fh.F, http.MethodGet, "/v1/chat/waiting?on=me", nil).Body.String()
	assert.Contains(t, waiting, `"author_name":"ann@`)
	assert.NotContains(t, waiting, `"author_name":"ann"`)
	p.Advance(2 * time.Minute)
	agentd.DrainPushForTest()
	got := p.Svc.Pushes()
	require.Len(t, got, 1)
	assert.Regexp(t, `^tclaude: ann@\S+ asks you$`, got[0].Payload.Title)
}

// What a post says of things that the other machine cannot see is not filled in for it.
func TestChatPeer_WhatAPostSaysOfThingsHere(t *testing.T) {
	h := newPeerChatFlow(t)
	hush, err := db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "hush-name", Private: true, CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	quoted := h.post(hush, "", "quoted words")
	root, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, Author: db.ChatOperator, AuthorName: db.ChatOperator, Body: "see #x, #y and " + quoted.ID,
		Links: []db.ChatLink{{Text: "x", Channel: hush.ID}, {Text: "y", Channel: h.main.ID}}, HasFiles: true,
		Files: []db.ChatFile{{Filename: "plan.txt", ContentType: "text/plain", SizeBytes: 3, StoragePath: "/somewhere/secret-path"}}})
	require.NoError(t, err)
	task, err := db.CreateGroupTask(db.NewGroupTask{GroupID: h.group.ID, Title: "task title", Actor: "human"})
	require.NoError(t, err)
	_, err = db.SetChatThreadTask(root.ID, task.ID, db.ChatOperator, true)
	require.NoError(t, err)
	path := "/v1/groups/" + h.id + "/chat/thread?post=" + root.ID
	for who, as := range map[string]http.Handler{"operator": h.operator, "agent": h.agent} {
		page := h.get(as, path).Body.String()
		assert.Contains(t, page, h.main.ID, who)
		assert.Contains(t, page, "plan.txt", who)
		for _, hidden := range []string{"hush-name", hush.ID, "quoted words", "task title", "secret-path", "/v1/chat/posts/"} {
			assert.NotContains(t, page, hidden, who)
		}
	}
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: h.fh.Peer.Id.ID(), Slug: agentd.PermTaskboardRead, Scope: db.FederationGroupScope(h.group.ID)}))
	assert.Contains(t, h.get(h.operator, path).Body.String(), "task title", "the machine reads the board")
	assert.NotContains(t, h.get(h.agent, path).Body.String(), "task title", "its agents ask at the board")

	// A failed start says that, and not why.
	failed, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, ReplyTo: root.ID, Author: db.ChatOperator, AuthorName: "tclaude", Source: db.ChatSourceStart,
		Body: "zed couldn't be started: no such folder /somewhere"})
	require.NoError(t, err)
	page := h.get(h.agent, path).Body.String()
	assert.Contains(t, page, failed.ID)
	assert.Contains(t, page, "zed couldn't be started")
	assert.NotContains(t, page, "no such folder")

	// "#" in a post from there means a channel of the group, and only one that is open to them.
	rec := h.send(h.agent, map[string]any{"channel": "plans", "body": "see #main and #hush-name"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), h.main.ID)
	assert.NotContains(t, rec.Body.String(), hush.ID)
}

// The limits on whom a machine wakes, how much text it sends, and how large one post is.
func TestChatPeer_TheOtherLimits(t *testing.T) {
	h := newPeerChatFlow(t)
	t.Cleanup(agentd.HoldPerMinuteForTest())
	h.member("carl")
	bob := h.fh.Peer.Id.ID()
	assert.Greater(t, agentd.PeerViewBodyLimitForTest("/v1/groups/"+h.id+"/chat/posts"), 6*(64<<10))
	assert.Greater(t, agentd.PeerViewBodyLimitForTest("/v1/groups/"+h.id+"/chat/threads"), 6*(64<<10), "a thread is marked as done with words too")
	assert.Equal(t, 32<<10, agentd.PeerViewBodyLimitForTest("/v1/groups/"+h.id+"/chat/history"))
	require.Equal(t, http.StatusOK, h.send(h.agent, map[string]any{"channel": "plans", "body": strings.Repeat("a", 64<<10)}).Code)

	require.True(t, agentd.SpendInboundMailForTest(bob, 30))
	rec := h.send(h.agent, map[string]any{"channel": "plans", "body": "hello @carl"})
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusOK, h.send(h.agent, map[string]any{"channel": "plans", "body": "hello all"}).Code, "it wakes nobody")

	author := db.ChatElsewhere{Machine: bob}.String()
	for range 255 {
		_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.main.ID, Author: author, Body: strings.Repeat("a", 64<<10)})
		require.NoError(t, err)
	}
	rec = h.send(h.agent, map[string]any{"channel": "plans", "body": "one more"})
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "16 MiB")
}

// In somebody else's thread, a linked machine asks only who is in the channel.
func TestChatPeer_WhomItAsks(t *testing.T) {
	h := newPeerChatFlow(t)
	h.member("carl")
	f := h.fh.F
	f.HaveGroup("ops")
	const dora = "chat-peer-dora"
	f.HaveConvWithTitle(dora, "dora")
	f.HaveMember("ops", dora)
	rec := flowtest.FedHuman(t, f, http.MethodPost, "/v1/groups/ops/links", map[string]any{"to": "web", "mode": db.LinkModeMembersToMembers, "channels": true})
	require.Less(t, rec.Code, 300, rec.Body.String())
	id, err := db.AgentIDForConv(dora)
	require.NoError(t, err)
	root := h.post(h.plans, "", "who takes it?")
	_, _, err = db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, ReplyTo: root.ID, Author: id, AuthorName: "dora", Body: "me?"})
	require.NoError(t, err)
	rec = h.send(h.agent, map[string]any{"thread": root.ID, "body": "yes?", "ask": "dora"})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusOK, h.send(h.agent, map[string]any{"thread": root.ID, "body": "yes?", "ask": "carl"}).Code)
}
