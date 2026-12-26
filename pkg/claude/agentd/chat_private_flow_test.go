package agentd_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

const chatCat = "chat-cat-aaaa-bbbb-cccc-000000000004" // in the group alpha too

func (h *chatFlow) invite(conv, channel, who string) int {
	return h.call(conv, http.MethodPost, "/v1/chat/members", map[string]any{"channel": channel, "agent": who}).Code
}

func (h *chatFlow) uninvite(conv, channel, who string) int {
	q := url.Values{"channel": {channel}, "agent": {who}}
	return h.call(conv, http.MethodDelete, "/v1/chat/members?"+q.Encode(), nil).Code
}

func (h *chatFlow) private(conv, name string) {
	h.t.Helper()
	rec := h.call(conv, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": name, "private": true})
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
}

func newChatFlowWithCat(t *testing.T) *chatFlow {
	h := newChatFlow(t)
	h.f.HaveConvWithTitle(chatCat, "cat")
	h.f.HaveMember("alpha", chatCat)
	return h
}

// Scenario: Ann makes a private channel and invites Bob. Cat, in the same
// group, never learns of it, not even as its owner; the operator reads it.
func TestChatPrivate_OnlyForTheInvited(t *testing.T) {
	h := newChatFlowWithCat(t)
	h.private(chatAnn, "plans")
	h.mustPost(chatAnn, "ch:plans", "secret, @cat @bob")
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, chatCat, "test"))
	require.NoError(t, db.SetAgentPermissionOverrideWithScope(chatCat, agentd.PermChatRead, db.PermEffectGrant, `{"group":["alpha"]}`, "test"))
	hidden := func(conv string) {
		t.Helper()
		assert.NotContains(t, h.channels(conv, ""), "ch:alpha/plans")
		code, _ := h.history(conv, "channel=ch:alpha/plans")
		assert.Equal(t, http.StatusNotFound, code)
		assert.Equal(t, http.StatusNotFound, h.post(conv, "ch:alpha/plans", "x").Code)
		assert.Equal(t, http.StatusNotFound, h.call(conv, http.MethodGet, "/v1/chat/members?channel=ch:alpha/plans", nil).Code)
		assert.Equal(t, http.StatusNotFound, h.invite(conv, "ch:alpha/plans", "cat"))
	}
	hidden(chatCat)
	hidden(chatBob)
	assert.NotContains(t, h.channels("", ""), "ch:alpha/plans", "the operator is not in it")
	assert.Contains(t, h.channels("", "?along=1"), "ch:alpha/plans")
	_, texts := h.history("", "channel=ch:alpha/plans")
	assert.Equal(t, []string{"secret, @cat @bob"}, texts)

	require.Equal(t, http.StatusOK, h.invite(chatAnn, "ch:plans", "bob"))
	_, texts = h.history(chatBob, "channel=ch:plans")
	assert.Len(t, texts, 1, "with all that was written before")
	assert.Equal(t, http.StatusOK, h.post(chatBob, "ch:plans", "hello").Code)
	assert.Equal(t, []string{"bob"}, h.send(chatAnn, map[string]any{"channel": "ch:plans", "body": "hi @bob @cat"}).names(), "only who can read it is named")
	hidden(chatCat)

	assert.Equal(t, http.StatusForbidden, h.uninvite(chatBob, "ch:plans", "ann"), "Bob is no admin and owns no group")
	assert.Equal(t, http.StatusForbidden, h.invite(chatBob, "ch:plans", "cat"), "and lets nobody in")
	assert.Equal(t, http.StatusForbidden, h.edit(chatBob, "ch:plans", map[string]any{"archived": true}))
	assert.Equal(t, http.StatusOK, h.uninvite(chatBob, "ch:plans", "me"))
	hidden(chatBob)
	assert.Equal(t, http.StatusOK, h.invite(chatAnn, "ch:plans", "bob"))
	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermChatRead, db.PermEffectDeny, "test"))
	hidden(chatBob)
}

// Scenario: an agent from another group is let into one channel, and into
// nothing else of the group.
func TestChatPrivate_Guests(t *testing.T) {
	h := newChatFlowWithCat(t)
	h.create(chatAnn, "alpha", "ui")
	h.mustPost(chatAnn, "ch:ui", "hi")
	assert.Equal(t, http.StatusForbidden, h.invite(chatBob, "ch:ui", "eve"), "Bob does not manage it")
	assert.Equal(t, http.StatusForbidden, h.invite(chatAnn, "ch:ui", "eve"), "Ann may not message Eve")
	assert.Equal(t, http.StatusBadRequest, h.invite(chatAnn, "ch:ui", "bob"), "in it already")
	require.Equal(t, http.StatusOK, h.invite("", "ch:alpha/ui", "eve"))
	assert.ElementsMatch(t, []string{"ch:beta/main", "ch:alpha/ui"}, h.channels(chatEve, ""))
	_, texts := h.history(chatEve, "channel=ch:ui")
	assert.Equal(t, []string{"hi"}, texts)
	assert.Equal(t, http.StatusOK, h.post(chatEve, "ch:ui", "thanks").Code)
	assert.Equal(t, http.StatusNotFound, h.post(chatEve, "ch:alpha/main", "x").Code)
	assert.Equal(t, http.StatusForbidden,
		h.call(chatEve, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "x"}).Code)
	assert.Equal(t, []string{"eve"}, h.send(chatAnn, map[string]any{"channel": "ch:ui", "body": "welcome @eve"}).names())
	require.Equal(t, http.StatusOK, h.uninvite(chatAnn, "ch:ui", "eve"))
	// A guest brings in nobody it may not write to.
	h.private(chatAnn, "plans")
	require.Equal(t, http.StatusOK, h.invite("", "ch:alpha/plans", "eve"))
	assert.Equal(t, http.StatusForbidden, h.invite(chatEve, "ch:plans", "cat"))
	require.Equal(t, http.StatusOK, h.invite(chatAnn, "ch:plans", "cat"))
	assert.Equal(t, http.StatusOK, h.invite(chatEve, "ch:plans", "cat"), "in it already")
	// An owner who is no member is of the group too.
	const owner = "chat-owner-aaaa-bbbb-cccc-000000000006"
	h.f.HaveConvWithTitle(owner, "owner")
	h.f.HaveEnrolledAgent(owner)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, owner, "test"))
	assert.Equal(t, http.StatusOK, h.invite(chatAnn, "ch:plans", "owner"))
	require.Equal(t, http.StatusOK, h.uninvite(chatEve, "ch:plans", "me"))
	assert.Equal(t, []string{"ch:beta/main"}, h.channels(chatEve, ""))
}

// Scenario: access that came through the group ends with it, whether the agent
// is taken out, moved or retired. A guest stays, and a successor inherits.
func TestChatPrivate_EndsWithTheGroup(t *testing.T) {
	h := newChatFlowWithCat(t)
	h.f.HaveAliveSession(chatBob, "spwn-chat-bob", "tmux-chat-bob", "/tmp/chat-bob")
	h.private(chatAnn, "plans")
	for _, who := range []string{"bob", "cat", "eve"} {
		require.Equal(t, http.StatusOK, h.invite("", "ch:alpha/plans", who))
	}
	reads := func(conv string) bool {
		t.Helper()
		code, _ := h.history(conv, "channel=ch:alpha/plans")
		return code == http.StatusOK
	}
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)

	heir := h.f.Reincarnate(chatBob, "go on").NewConv
	require.NotEmpty(t, heir)
	assert.True(t, reads(heir), "a successor inherits")

	h.f.HaveMember("beta", chatCat)
	require.True(t, reads(chatCat))
	require.NoError(t, db.RemoveAgentGroupMember(g.ID, chatCat))
	assert.False(t, reads(chatCat), "moved to beta")
	assert.NotContains(t, h.channels(chatCat, ""), "ch:alpha/plans")
	assert.Equal(t, []string{"@cat"}, h.send(chatAnn, map[string]any{"channel": "ch:plans", "body": "hi @cat"}).Unresolved)
	assert.NotContains(t, h.call(chatAnn, http.MethodGet, "/v1/chat/members?channel=ch:plans", nil).Body.String(), chatAgentID(t, chatCat))
	require.Equal(t, http.StatusOK, h.invite("", "ch:alpha/plans", "cat"))
	assert.True(t, reads(chatCat), "as a guest now")
	assert.True(t, reads(chatEve), "always a guest")

	_, err = db.RetireAgentAuthorizationByConv(heir, "test", "")
	require.NoError(t, err)
	assert.False(t, reads(heir), "retired")

	require.NoError(t, db.RemoveAgentGroupMember(g.ID, chatAnn))
	assert.False(t, reads(chatAnn), "also whoever made it")
	assert.NotEqual(t, http.StatusOK, h.edit(chatAnn, "ch:alpha/plans", map[string]any{"name": "mine"}))
}

// Scenario: two agents write to each other. Nobody else can read it, whatever
// they were granted, but the operator, who cannot write in it.
func TestChatDirect_BetweenTwoAgents(t *testing.T) {
	h := newChatFlowWithCat(t)
	assert.Equal(t, http.StatusNotFound, h.call(chatAnn, http.MethodGet, "/v1/chat/history?channel=dm:bob", nil).Code)
	first := h.send(chatAnn, map[string]any{"channel": "dm:bob", "body": "psst"})
	h.mustPost(chatBob, "dm:ann", "yes?")
	code, texts := h.history(chatAnn, "channel=dm:bob")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"psst", "yes?"}, texts, "one conversation for both")
	assert.Contains(t, h.channels(chatAnn, ""), "dm:"+chatAgentID(t, chatBob))
	assert.Contains(t, h.channels(chatBob, ""), "dm:"+chatAgentID(t, chatAnn))
	h.send(chatBob, map[string]any{"thread": first.ID, "body": "in a thread", "ask": "ann"})
	assert.Equal(t, []string{first.ID}, h.waiting(chatAnn, "?on=me"))

	p, err := db.GetChatPost(first.ID)
	require.NoError(t, err)
	require.NoError(t, db.SetAgentPermissionOverride(chatCat, agentd.PermChatRead, db.PermEffectGrant, "test"))
	require.NoError(t, db.SetAgentPermissionOverrideWithScope(chatCat, agentd.PermChatPost, db.PermEffectGrant, `{"channel":["`+p.ChannelID+`"]}`, "test"))
	code, _ = h.history(chatCat, "channel="+p.ChannelID)
	assert.Equal(t, http.StatusNotFound, code)
	assert.Equal(t, http.StatusNotFound, h.post(chatCat, p.ChannelID, "x").Code)
	assert.Empty(t, h.waiting(chatCat, ""))
	assert.Equal(t, http.StatusBadRequest, h.invite(chatAnn, "dm:bob", "cat"))

	assert.NotContains(t, h.channels("", ""), p.ChannelID)
	assert.Contains(t, h.channels("", "?along=1"), p.ChannelID)
	assert.NotContains(t, h.channels(chatCat, "?along=1"), p.ChannelID)
	_, texts = h.history("", "channel="+p.ChannelID)
	assert.Equal(t, []string{"psst", "yes?"}, texts)
	assert.Equal(t, http.StatusForbidden, h.post("", p.ChannelID, "x").Code)
	assert.Equal(t, http.StatusForbidden, h.call("", http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": first.ID, "done": true}).Code)
	assert.Equal(t, http.StatusBadRequest, h.post(chatAnn, "dm:ann", "x").Code)
	assert.Equal(t, http.StatusNotFound,
		h.call(chatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "dm:bob", "body": "x", "ask": "operator"}).Code,
		"the operator could not answer here")
	assert.Equal(t, []string{"@operator"}, h.send(chatAnn, map[string]any{"channel": "dm:bob", "body": "hi @operator @bob"}).Unresolved)

	// What the two wrote stays readable when one of them is deleted.
	bobID := chatAgentID(t, chatBob)
	_, err = db.DeleteAgentByConvID(chatBob)
	require.NoError(t, err)
	code, texts = h.history(chatAnn, "channel=dm:"+bobID)
	assert.Equal(t, http.StatusOK, code)
	assert.Len(t, texts, 3)
	assert.Equal(t, http.StatusNotFound, h.post(chatAnn, "dm:"+bobID, "are you there?").Code)
}

// Scenario: who may write a direct message to an agent is the rule for messages.
// An agent that was written to can always answer, in the thread, as with a reply.
func TestChatDirect_FollowsTheMessageRule(t *testing.T) {
	h := newChatFlowWithCat(t)
	assert.Equal(t, http.StatusForbidden, h.post(chatAnn, "dm:eve", "hi").Code, "no shared group")
	kept, err := db.ListChatDirectChannels()
	require.NoError(t, err)
	assert.Empty(t, kept)
	require.NoError(t, db.SetAgentPermissionOverride(chatAnn, agentd.PermMessageDirect, db.PermEffectGrant, "test"))
	hi := h.send(chatAnn, map[string]any{"channel": "dm:eve", "body": "hi"})
	rewrite := func(want int) {
		t.Helper()
		assert.Equal(t, want, h.call(chatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": hi.ID, "body": "new text"}).Code)
	}
	_, err = db.RevokeAgentPermission(chatAnn, agentd.PermMessageDirect)
	require.NoError(t, err)
	rewrite(http.StatusForbidden)
	assert.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": hi.ID, "body": "hi"}).Code, "nothing changes")
	require.NoError(t, db.SetAgentPermissionOverride(chatAnn, agentd.PermMessageDirect, db.PermEffectGrant, "test"))
	rewrite(http.StatusOK)
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+hi.ID, nil).Code)
	again := h.send(chatAnn, map[string]any{"channel": "dm:eve", "body": "are you there?"})
	_, err = db.RevokeAgentPermission(chatAnn, agentd.PermMessageDirect)
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, h.post(chatEve, "dm:ann", "something else").Code, "as with a message")
	h.send(chatEve, map[string]any{"thread": again.ID, "body": "an answer"})
	h.send(chatAnn, map[string]any{"thread": again.ID, "body": "I was answered"})
	assert.Equal(t, http.StatusForbidden, h.post(chatAnn, "dm:eve", "one more thing").Code)

	// The operator and an agent write to each other.
	require.Equal(t, http.StatusOK, h.post(chatBob, "dm:operator", "question").Code)
	require.Equal(t, http.StatusOK, h.post("", "dm:bob", "answer").Code)
	_, texts := h.history("", "channel=dm:bob")
	assert.Equal(t, []string{"question", "answer"}, texts)
	assert.Contains(t, h.channels("", ""), "dm:"+chatAgentID(t, chatBob))
	const loner = "chat-loner-aaaa-bbbb-cccc-000000000005"
	h.f.HaveConvWithTitle(loner, "loner")
	h.f.HaveEnrolledAgent(loner)
	assert.Equal(t, http.StatusForbidden, h.post(loner, "dm:operator", "hi").Code)
	require.Equal(t, http.StatusOK, h.post("", "dm:loner", "hello").Code)
	assert.Equal(t, http.StatusOK, h.post(loner, "dm:operator", "hi").Code)

	// A deny of posting is for channels. For direct messages it is the one of
	// messages, and to the operator that of notify-human.
	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermChatPost, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusForbidden, h.post(chatBob, "ch:alpha/main", "x").Code)
	assert.Equal(t, http.StatusOK, h.post(chatBob, "dm:operator", "x").Code)
	assert.Equal(t, http.StatusOK, h.post(chatBob, "dm:cat", "x").Code)
	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermHumanNotify, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusForbidden, h.post(chatBob, "dm:operator", "y").Code)
}

// Scenario: agents use private channels and direct messages from the CLI.
func TestChatPrivate_CLI(t *testing.T) {
	h := newChatFlowWithCat(t)
	_, errs, rc := h.cli(chatAnn, "channels", "create", "plans", "--private")
	require.Zero(t, rc, errs)
	out, _, _ := h.cli(chatAnn, "channels", "add", "ch:plans", "bob")
	assert.Equal(t, "bob is now in ch:alpha/plans.\n", out)
	out, _, _ = h.cli(chatAnn, "channels", "add", "ch:plans", "bob")
	assert.Equal(t, "bob was already in ch:alpha/plans.\n", out)
	out, _, rc = h.cli(chatBob, "channels", "members", "ch:plans")
	require.Zero(t, rc)
	assert.Contains(t, out, "ch:alpha/plans (private)\n  ann ("+chatAgentID(t, chatAnn)+")  admin  offline\n  bob ("+chatAgentID(t, chatBob)+")  offline  1 waiting for it  added by ann\n")
	out, _, _ = h.cli(chatBob, "channels", "remove", "ch:plans", "me")
	assert.Equal(t, "bob is no longer in ch:alpha/plans.\n", out)

	out, errs, rc = h.cli(chatAnn, "message", "dm:bob", "psst")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Posted in the direct messages with bob: #1 (po_")
	out, _, _ = h.cli(chatBob, "history", "dm:ann")
	assert.Contains(t, out, "Direct messages with ann\n")
	out, _, _ = h.cli(chatBob, "channels", "ls")
	assert.Regexp(t, `dm:agt_\w+ +1 posts  ch_\w+  direct: ann`, out)
	out, _, _ = h.cli("", "channels", "ls", "--along")
	assert.Regexp(t, `direct: (ann, bob|bob, ann)`, out)
}
