package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

// linkGroups lets the agents of one group message those of the other, one way.
func (h *chatFlow) linkGroups(from, to, mode string) (id int64) {
	h.t.Helper()
	a, err := db.GetAgentGroupByName(from)
	require.NoError(h.t, err)
	b, err := db.GetAgentGroupByName(to)
	require.NoError(h.t, err)
	id, err = db.InsertAgentGroupLink(a.ID, b.ID, mode, "", true)
	require.NoError(h.t, err)
	return id
}

const chatEveToo = "eve2-1111-2222-3333-444444444444"

// Scenario: beta, where Eve is, has a link to alpha, where Ann and Bob are. Eve uses alpha's
// open channels, and hears of what is for her there. Ann and Bob see nothing of beta.
func TestChatGroupLinks_OpenChannels(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	h.create(chatAnn, "alpha", "plans")
	old := h.say(chatAnn, "before the link")
	assert.NotContains(t, h.channels(chatEve, ""), main)
	assert.Equal(t, http.StatusNotFound, h.post(chatEve, main, "hello?").Code)

	link := h.linkGroups("beta", "alpha", db.LinkModeMembersToMembers)
	assert.ElementsMatch(t, []string{"ch:beta/main", main, "ch:alpha/plans"}, h.channels(chatEve, ""))
	assert.NotContains(t, h.channels(chatAnn, ""), "ch:beta/main", "one way")
	assert.Equal(t, http.StatusNotFound, h.post(chatAnn, "ch:beta/main", "hello?").Code)
	text, errs, rc := h.cli(chatEve, "channels")
	require.Zero(t, rc, errs)
	own, linked, ok := strings.Cut(text, "By a link between groups:")
	require.True(t, ok, text)
	assert.Contains(t, own, "ch:beta/main")
	assert.Contains(t, linked, main)
	text, _, _ = h.cli("", "channels")
	assert.Contains(t, text, "by a link also beta")

	// What is new there is not for Eve, and she reads and finds it all the same.
	st, _ := h.status(chatEve)
	assert.Empty(t, st.Channels)
	_, texts := h.history(chatEve, "channel="+main)
	assert.Equal(t, []string{"before the link"}, texts)
	assert.Equal(t, []string{"before the link"}, h.posts(chatEve, "q", "before"))

	// She asks Bob, and he answers, in a thread that only then is hers. Without a link back he
	// names her there, and nowhere else.
	asked := h.send(chatEve, map[string]any{"channel": main, "body": "Which port?", "ask": "bob"})
	assert.Equal(t, 1, h.toldOf(chatBob, "Which port?"))
	h.send(chatBob, map[string]any{"thread": asked.ID, "body": "For what, @eve?", "ask": "eve"})
	assert.Equal(t, 1, h.toldOf(chatEve, "For what"))
	h.say(chatBob, "elsewhere @eve")
	assert.Zero(t, h.toldOf(chatEve, "elsewhere"), "Bob may not message Eve")
	h.say(chatBob, "elsewhere @"+chatAgentID(t, chatEve))
	assert.Zero(t, h.toldOf(chatEve, "elsewhere"))
	h.linkGroups("alpha", "beta", db.LinkModeMembersToMembers)
	h.say(chatBob, "with a link back @eve")
	assert.Equal(t, 1, h.toldOf(chatEve, "with a link back"))

	// Threads: hers and where she is asked, not those of others.
	done := func(thread string, body map[string]any) int {
		body["thread"] = thread
		return h.call(chatEve, http.MethodPatch, "/v1/chat/threads", body).Code
	}
	assert.Equal(t, http.StatusForbidden, done(old.ID, map[string]any{"done": true}))
	assert.Equal(t, http.StatusForbidden, done(old.ID, map[string]any{"done": true, "body": "settled"}))
	assert.Equal(t, http.StatusForbidden, h.call(chatEve, http.MethodPost, "/v1/chat/posts", map[string]any{"thread": old.ID, "body": "settled", "done": true}).Code)
	assert.Equal(t, http.StatusOK, done(asked.ID, map[string]any{"done": true}))
	assert.Equal(t, http.StatusOK, done(asked.ID, map[string]any{"done": false}))
	h.reacted(h.tryReact(chatEve, old.ID, "👍"))
	// Nor by way of the task board, or of somebody else behind the link.
	rec := h.call(chatEve, http.MethodPost, "/v1/groups/beta/taskboard/tasks", map[string]any{"title": "Eve's", "thread": old.ID})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Empty(t, h.threadTasks(chatAnn, old.ID))
	h.f.HaveConvWithTitle(chatEveToo, "evetoo")
	h.f.HaveMember("beta", chatEveToo)
	for _, body := range []map[string]any{{"thread": old.ID, "body": "Yours?", "ask": "evetoo"}, {"thread": old.ID, "body": "Yours?", "ask": chatAgentID(t, chatEveToo)}} {
		assert.Equal(t, http.StatusForbidden, h.sendCode(chatEve, body))
	}
	assert.Equal(t, http.StatusForbidden, done(old.ID, map[string]any{"propose": true, "ask": "evetoo"}))
	assert.Equal(t, http.StatusOK, h.sendCode(chatEve, map[string]any{"thread": asked.ID, "body": "Or you?", "ask": "evetoo"}))

	// She changes nothing about the channels.
	assert.NotEqual(t, http.StatusOK, h.edit(chatEve, "ch:alpha/plans", map[string]any{"description": "mine"}))
	assert.NotEqual(t, http.StatusOK, h.call(chatEve, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "eves"}).Code)
	assert.NotEqual(t, http.StatusOK, h.invite(chatEve, main, "eve"))

	// Without the link all of it ends at once, also her own thread.
	h.send(chatBob, map[string]any{"thread": asked.ID, "body": "Port 80."})
	n, err := db.DeleteAgentGroupLink(link)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	assert.Equal(t, []string{"ch:beta/main"}, h.channels(chatEve, ""))
	code, _ := h.history(chatEve, "channel="+main)
	assert.Equal(t, http.StatusNotFound, code)
	assert.Equal(t, http.StatusNotFound, h.call(chatEve, http.MethodPost, "/v1/chat/posts", map[string]any{"thread": asked.ID, "body": "Thanks"}).Code)
	assert.Empty(t, h.posts(chatEve, "q", "Which"))
	h.send(chatBob, map[string]any{"thread": asked.ID, "body": "Still there?"})
	assert.Zero(t, h.toldOf(chatEve, "Still there"))
}

// Scenario: a private channel of the group that a link leads to does not exist for those behind
// the link, on every route and also by the ids of what is in it. A deny holds over a link, and
// a link of owners is for owners.
func TestChatGroupLinks_NeverPrivate(t *testing.T) {
	h := newChatFlow(t)
	h.private(chatAnn, "hush")
	secret := h.send(chatAnn, map[string]any{"channel": "ch:alpha/hush", "body": "the secret plan"})
	answer := h.send(chatAnn, map[string]any{"thread": secret.ID, "body": "more secret"})
	post, err := db.GetChatPost(secret.ID)
	require.NoError(t, err)
	id := post.ChannelID
	link := h.linkGroups("beta", "alpha", db.LinkModeMembersToMembers)

	unsaid := func(what, body string) {
		t.Helper()
		assert.NotContains(t, body, "hush", what)
		assert.NotContains(t, body, "secret", what)
		assert.NotContains(t, body, id, what)
	}
	for _, path := range []string{"channels", "channels?group=alpha", "channels?archived=1", "threads?state=open", "waiting", "unread", "catch-up",
		"search?q=secret", "search?q=hush", "search?q=plan", "mailboxes"} {
		unsaid(path, h.call(chatEve, http.MethodGet, "/v1/chat/"+path, nil).Body.String())
	}
	// The same answer as for something that is not there, but for the name that was sent.
	same := func(method, path string, body func(ref string) map[string]any, real, made string) {
		t.Helper()
		ask := func(ref string) (int, string) {
			var in any
			if body != nil {
				in = body(ref)
			}
			rec := h.call(chatEve, method, strings.ReplaceAll(path, "REF", url.QueryEscape(ref)), in)
			return rec.Code, strings.ReplaceAll(rec.Body.String(), ref, "REF")
		}
		code, said := ask(real)
		noCode, noSaid := ask(made)
		assert.GreaterOrEqual(t, code, 400, "%s %s: %s", method, path, said)
		assert.Equal(t, noCode, code, "%s %s", method, path)
		assert.Equal(t, noSaid, said, "%s %s", method, path)
	}
	for real, made := range map[string]string{"ch:alpha/hush": "ch:alpha/none", id: "ch_000000000000"} {
		for _, path := range []string{"history?channel=REF", "members?channel=REF", "waiting?channel=REF", "threads?state=open&channel=REF"} {
			same(http.MethodGet, "/v1/chat/"+path, nil, real, made)
		}
		same(http.MethodPost, "/v1/chat/posts", func(ref string) map[string]any { return map[string]any{"channel": ref, "body": "x"} }, real, made)
		same(http.MethodPost, "/v1/chat/wakes", func(ref string) map[string]any { return map[string]any{"channel": ref, "body": "x"} }, real, made)
		same(http.MethodPost, "/v1/chat/read", func(ref string) map[string]any { return map[string]any{"channel": ref} }, real, made)
		same(http.MethodPatch, "/v1/chat/channels", func(ref string) map[string]any { return map[string]any{"channel": ref, "description": "x"} }, real, made)
		same(http.MethodPost, "/v1/chat/members", func(ref string) map[string]any { return map[string]any{"channel": ref, "agent": "eve"} }, real, made)
		same(http.MethodPost, "/v1/chat/invitations", func(ref string) map[string]any { return map[string]any{"channel": ref, "agent": "eve"} }, real, made)
	}
	for _, post := range []string{secret.ID, answer.ID} {
		const none = "po_000000000000"
		same(http.MethodGet, "/v1/chat/threads?post=REF", nil, post, none)
		same(http.MethodGet, "/v1/chat/posts/REF/files", nil, post, none)
		same(http.MethodPost, "/v1/chat/posts", func(ref string) map[string]any { return map[string]any{"thread": ref, "body": "x"} }, post, none)
		same(http.MethodPatch, "/v1/chat/threads", func(ref string) map[string]any { return map[string]any{"thread": ref, "done": true} }, post, none)
		same(http.MethodPost, "/v1/chat/reactions", func(ref string) map[string]any { return map[string]any{"post": ref, "emoji": "👍"} }, post, none)
		same(http.MethodPost, "/v1/chat/read", func(ref string) map[string]any { return map[string]any{"thread": ref} }, post, none)
		refs := func(ref string) string {
			return strings.ReplaceAll(h.call(chatEve, http.MethodGet, "/v1/chat/refs?ids="+ref, nil).Body.String(), ref, "REF")
		}
		assert.Equal(t, refs(none), refs(post))
		assert.Equal(t, refs("ch_000000000000"), refs(id))
	}
	// Nor by naming it in a channel that both read.
	h.mustPost(chatEve, "ch:alpha/main", "see #alpha/hush and "+secret.ID)
	assert.Empty(t, h.links(chatEve, "ch:alpha/main"))

	require.NoError(t, db.SetAgentPermissionOverride(chatEve, agentd.PermChatPost, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusForbidden, h.post(chatEve, "ch:alpha/main", "x").Code)
	code, _ := h.history(chatEve, "channel=ch:alpha/main")
	assert.Equal(t, http.StatusOK, code)
	require.NoError(t, db.SetAgentPermissionOverride(chatEve, agentd.PermChatRead, db.PermEffectDeny, "test"))
	code, _ = h.history(chatEve, "channel=ch:alpha/main")
	assert.Equal(t, http.StatusNotFound, code)
	_, err = db.DeleteAgentGroupLink(link)
	require.NoError(t, err)

	h.linkGroups("alpha", "beta", db.LinkModeOwnersToMembers)
	assert.NotContains(t, h.channels(chatAnn, ""), "ch:beta/main")
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, chatAnn, "test"))
	assert.Contains(t, h.channels(chatAnn, ""), "ch:beta/main")
}

// Scenario: a new link opens the other group's channels only when somebody with a say in that
// group made it, or the operator approved it. Without that it carries messages, and an owner
// of the other group can open the channels later.
func TestChatGroupLinks_WhoOpensChannels(t *testing.T) {
	h := newChatFlow(t)
	group := func(name string) *db.AgentGroup {
		g, err := db.GetAgentGroupByName(name)
		require.NoError(t, err)
		return g
	}
	may := func(conv, group string) {
		t.Helper()
		require.NoError(t, db.SetAgentPermissionOverrideWithScope(conv, agentd.PermGroupsLinkAdd, db.PermEffectGrant, `{"group":["`+group+`"]}`, "test"))
	}
	may(chatEve, "beta")
	type made struct {
		ID       int64  `json:"id"`
		Channels bool   `json:"channels"`
		Note     string `json:"channels_note"`
	}
	link := func(conv, mode string, header ...string) (out made) {
		t.Helper()
		r := testharness.JSONRequest(t, http.MethodPost, "/v1/groups/beta/links", map[string]any{"to": "alpha", "mode": mode})
		if conv == "" {
			r = agentd.AsHumanPeer(r)
		} else {
			r = agentd.AsAgentPeer(r, conv)
		}
		if len(header) > 0 {
			r.Header.Set("X-Tclaude-Ask-Human", header[0])
		}
		rec := testharness.Serve(h.f.Mux, r)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	change := func(conv, group string, id int64, body map[string]any) int {
		return h.call(conv, http.MethodPatch, fmt.Sprintf("/v1/groups/%s/links/%d", group, id), body).Code
	}
	opens := func() bool { return slices.Contains(h.channels(chatEve, ""), "ch:alpha/main") }
	remove := func(id int64) {
		t.Helper()
		_, err := db.DeleteAgentGroupLink(id)
		require.NoError(t, err)
	}

	// Who may link beta alone: messages only, and Eve cannot open them, from either side.
	mine := link(chatEve, "owners->members")
	assert.False(t, mine.Channels)
	assert.Contains(t, mine.Note, "tclaude agent groups link set alpha")
	assert.False(t, opens())
	assert.Equal(t, http.StatusNotFound, h.post(chatEve, "ch:alpha/main", "hello?").Code)
	for _, side := range []string{"beta", "alpha"} {
		assert.Equal(t, http.StatusForbidden, change(chatEve, side, mine.ID, map[string]any{"channels": true}))
	}
	h.linkGroups("alpha", "beta", db.LinkModeMembersToMembers)

	// An owner of alpha does not open them by the same link, but who may link alpha does. Eve
	// widens it, and it closes again. An owner may close them.
	require.NoError(t, db.AddAgentGroupOwner(group("alpha").ID, chatAnn, "test"))
	assert.Equal(t, http.StatusForbidden, change(chatAnn, "alpha", mine.ID, map[string]any{"channels": true}))
	may(chatCat, "alpha")
	assert.Equal(t, http.StatusOK, change(chatCat, "alpha", mine.ID, map[string]any{"channels": true}))
	assert.True(t, opens())
	assert.Equal(t, http.StatusOK, change(chatAnn, "alpha", mine.ID, map[string]any{"channels": false}))
	assert.False(t, opens())
	may(chatAnn, "alpha")
	assert.Equal(t, http.StatusOK, change(chatAnn, "alpha", mine.ID, map[string]any{"channels": true}))
	assert.True(t, opens())
	assert.Equal(t, http.StatusOK, change(chatEve, "beta", mine.ID, map[string]any{"mode": "members->members"}))
	assert.False(t, opens())
	assert.Equal(t, http.StatusOK, change("", "beta", mine.ID, map[string]any{"channels": true}))
	assert.True(t, opens())
	assert.Equal(t, http.StatusOK, change(chatEve, "beta", mine.ID, map[string]any{"channels": false}), "either side may close them")
	assert.False(t, opens())
	assert.Equal(t, http.StatusBadRequest, change("", "beta", mine.ID, map[string]any{"channels": true, "mode": "owners->members"}))
	remove(mine.ID)

	// The operator's own opens them, and so does one that they approve.
	theirs := link("", "")
	assert.True(t, theirs.Channels)
	assert.True(t, opens())
	remove(theirs.ID)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	shown, restore := agentd.StubCapturingApprovalForTest(true)
	t.Cleanup(restore)
	require.NoError(t, db.AddAgentGroupOwner(group("beta").ID, chatBob, "test"))
	assert.Equal(t, http.StatusForbidden, h.call(chatBob, http.MethodPost, "/v1/groups/beta/links", map[string]any{"to": "alpha"}).Code, "also as the owner, who has to ask")
	approved := link(chatBob, "", "30s")
	assert.True(t, approved.Channels)
	assert.True(t, opens())
	require.Len(t, *shown, 1, "and it says what they approve")
	assert.Contains(t, (*shown)[0].Body, "All agents of beta may message the members of alpha, and read and post in the open chat channels of alpha.")
	r := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPatch, fmt.Sprintf("/v1/groups/beta/links/%d", approved.ID), map[string]any{"mode": "owners->members"}), chatBob)
	r.Header.Set("X-Tclaude-Ask-Human", "30s")
	require.Equal(t, http.StatusOK, testharness.Serve(h.f.Mux, r).Code)
	require.Len(t, *shown, 2)
	assert.Contains(t, (*shown)[1].Body, "The owners of beta may message the members of alpha, and read and post in the open chat channels of alpha.")
	assert.Contains(t, (*shown)[1].Body, `"mode"`, "and the request itself")
	remove(approved.ID)

	// A right in alpha for one use opens one link's channels, not two.
	_, err := db.InsertSudoGrant(&db.SudoGrant{ConvID: chatEve, Slug: agentd.PermGroupsLinkAdd, GrantedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour), GrantedBy: "test",
		ScopeJSON: `{"group":["alpha"]}`, UsesLimit: 1, UsesLeft: 1})
	require.NoError(t, err)
	once := link(chatEve, "")
	assert.True(t, once.Channels)
	remove(once.ID)
	again := link(chatEve, "")
	assert.False(t, again.Channels)
	remove(again.ID)

	// Asking does not help who needs no approval for the link itself: nobody was asked.
	last := link(chatEve, "", "30s")
	assert.False(t, last.Channels)
	remove(last.ID)

	// An owner asks for both ways: the operator is told of both, and makes both.
	back, err := db.ListAgentGroupLinks(group("alpha").ID, db.LinkOut)
	require.NoError(t, err)
	for _, l := range back {
		remove(l.ID)
	}
	r = agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/groups/beta/links", map[string]any{"to": "alpha", "bidir": true}), chatBob)
	r.Header.Set("X-Tclaude-Ask-Human", "30s")
	rec := testharness.Serve(h.f.Mux, r)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"reverse_id"`)
	require.Len(t, *shown, 3)
	assert.Contains(t, (*shown)[2].Body, "The other way too: All agents of alpha may message the members of beta")
}

// Scenario: the operator is asked to open a link's channels to the owners of beta. While they
// think about it, the link becomes one of all members. Their yes does not count for that.
func TestChatGroupLinks_ApprovalIsForWhatWasShown(t *testing.T) {
	h := newChatFlow(t)
	id := h.linkGroups("beta", "alpha", db.LinkModeOwnersToMembers)
	shown, err := db.GetAgentGroupLinkByID(id)
	require.NoError(t, err)
	require.NoError(t, db.ChangeAgentGroupLink(shown, shown.Mode, false))
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	raised, answer, restore := agentd.StubWaitingApprovalForTest()
	t.Cleanup(restore)
	r := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPatch, fmt.Sprintf("/v1/groups/beta/links/%d", id), map[string]any{"channels": true}), chatEve)
	r.Header.Set("X-Tclaude-Ask-Human", "30s")
	code := make(chan int, 1)
	go func() { code <- testharness.Serve(h.f.Mux, r).Code }()
	select {
	case <-raised:
	case got := <-code:
		t.Fatalf("answered %d without asking", got)
	}
	now, err := db.GetAgentGroupLinkByID(id)
	require.NoError(t, err)
	require.NoError(t, db.ChangeAgentGroupLink(now, db.LinkModeMembersToMembers, false))
	answer()
	assert.Equal(t, http.StatusConflict, <-code)
	now, err = db.GetAgentGroupLinkByID(id)
	require.NoError(t, err)
	assert.False(t, now.Channels)
}

// Scenario: the operator is asked for a link to alpha, both ways, and is told of both. While
// they think about it, another group takes alpha's name. Their yes makes no link to that one.
func TestChatGroupLinks_ApprovalIsForTheGroupShown(t *testing.T) {
	h := newChatFlow(t)
	h.f.HaveGroup("gamma")
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	shown, restoreShown := agentd.StubCapturingApprovalForTest(false)
	ask := func() int {
		r := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/groups/beta/links", map[string]any{"to": "alpha", "bidir": true}), chatEve)
		r.Header.Set("X-Tclaude-Ask-Human", "30s")
		return testharness.Serve(h.f.Mux, r).Code
	}
	assert.Equal(t, http.StatusForbidden, ask())
	restoreShown()
	require.Len(t, *shown, 1)
	assert.Contains(t, (*shown)[0].Body, "The other way too: All agents of alpha may message the members of beta, and read and post in the open chat channels of beta.")

	raised, answer, restore := agentd.StubWaitingApprovalForTest()
	t.Cleanup(restore)
	code := make(chan int, 1)
	go func() { code <- ask() }()
	select {
	case <-raised:
	case got := <-code:
		t.Fatalf("answered %d without asking", got)
	}
	d, err := db.Open()
	require.NoError(t, err)
	for _, to := range [][2]string{{"alpha", "delta"}, {"gamma", "alpha"}} {
		_, err = d.Exec(`UPDATE agent_groups SET name = ? WHERE name = ?`, to[1], to[0])
		require.NoError(t, err)
	}
	answer()
	assert.Equal(t, http.StatusConflict, <-code)
	var links int
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM agent_group_links`).Scan(&links))
	assert.Zero(t, links)
}

// Scenario: the operator is asked to open a link's channels to the owners of beta. While they
// think about it, the link becomes one of all members. Their yes does not count for that.
func TestChatGroupLinks_ApprovalIsForWhatWasShown(t *testing.T) {
	h := newChatFlow(t)
	id := h.linkGroups("beta", "alpha", db.LinkModeOwnersToMembers)
	shown, err := db.GetAgentGroupLinkByID(id)
	require.NoError(t, err)
	require.NoError(t, db.ChangeAgentGroupLink(shown, shown.Mode, false))
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	raised, answer, restore := agentd.StubWaitingApprovalForTest()
	t.Cleanup(restore)
	r := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPatch, fmt.Sprintf("/v1/groups/beta/links/%d", id), map[string]any{"channels": true}), chatEve)
	r.Header.Set("X-Tclaude-Ask-Human", "30s")
	code := make(chan int, 1)
	go func() { code <- testharness.Serve(h.f.Mux, r).Code }()
	select {
	case <-raised:
	case got := <-code:
		t.Fatalf("answered %d without asking", got)
	}
	now, err := db.GetAgentGroupLinkByID(id)
	require.NoError(t, err)
	require.NoError(t, db.ChangeAgentGroupLink(now, db.LinkModeMembersToMembers, false))
	answer()
	assert.Equal(t, http.StatusConflict, <-code)
	now, err = db.GetAgentGroupLinkByID(id)
	require.NoError(t, err)
	assert.False(t, now.Channels)
}

// Scenario: the operator is asked for a link to alpha, both ways, and is told of both. While
// they think about it, another group takes alpha's name. Their yes makes no link to that one.
func TestChatGroupLinks_ApprovalIsForTheGroupShown(t *testing.T) {
	h := newChatFlow(t)
	h.f.HaveGroup("gamma")
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	shown, restoreShown := agentd.StubCapturingApprovalForTest(false)
	ask := func() int {
		r := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/groups/beta/links", map[string]any{"to": "alpha", "bidir": true}), chatEve)
		r.Header.Set("X-Tclaude-Ask-Human", "30s")
		return testharness.Serve(h.f.Mux, r).Code
	}
	assert.Equal(t, http.StatusForbidden, ask())
	restoreShown()
	require.Len(t, *shown, 1)
	assert.Contains(t, (*shown)[0].Body, "The other way too: All agents of alpha may message the members of beta, and read and post in the open chat channels of beta.")

	raised, answer, restore := agentd.StubWaitingApprovalForTest()
	t.Cleanup(restore)
	code := make(chan int, 1)
	go func() { code <- ask() }()
	select {
	case <-raised:
	case got := <-code:
		t.Fatalf("answered %d without asking", got)
	}
	d, err := db.Open()
	require.NoError(t, err)
	for _, to := range [][2]string{{"alpha", "delta"}, {"gamma", "alpha"}} {
		_, err = d.Exec(`UPDATE agent_groups SET name = ? WHERE name = ?`, to[1], to[0])
		require.NoError(t, err)
	}
	answer()
	assert.Equal(t, http.StatusConflict, <-code)
	var links int
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM agent_group_links`).Scan(&links))
	assert.Zero(t, links)
}
