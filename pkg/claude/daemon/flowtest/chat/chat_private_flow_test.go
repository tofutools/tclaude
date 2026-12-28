package chat_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// in the group alpha too

// Scenario: Ann makes a private channel and invites Bob. Cat, in the same
// group, never learns of it, not even as its owner; the operator reads it.
func TestChatPrivate_OnlyForTheInvited(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	h.Private(flowtest.ChatAnn, "plans")
	h.MustPost(flowtest.ChatAnn, "ch:plans", "secret, @cat @bob")
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, flowtest.ChatCat, "test"))
	require.NoError(t, db.SetAgentPermissionOverrideWithScope(flowtest.ChatCat, agentd.PermChatRead, db.PermEffectGrant, `{"group":["alpha"]}`, "test"))
	hidden := func(conv string) {
		t.Helper()
		assert.NotContains(t, h.Channels(conv, ""), "ch:alpha/plans")
		code, _ := h.History(conv, "channel=ch:alpha/plans")
		assert.Equal(t, http.StatusNotFound, code)
		assert.Equal(t, http.StatusNotFound, h.Post(conv, "ch:alpha/plans", "x").Code)
		assert.Equal(t, http.StatusNotFound, h.Call(conv, http.MethodGet, "/v1/chat/members?channel=ch:alpha/plans", nil).Code)
		assert.Equal(t, http.StatusNotFound, h.Invite(conv, "ch:alpha/plans", "cat"))
	}
	hidden(flowtest.ChatCat)
	hidden(flowtest.ChatBob)
	assert.NotContains(t, h.Channels("", ""), "ch:alpha/plans", "the operator is not in it")
	assert.Contains(t, h.Channels("", "?along=1"), "ch:alpha/plans")
	_, texts := h.History("", "channel=ch:alpha/plans")
	assert.Equal(t, []string{"secret, @cat @bob"}, texts)

	require.Equal(t, http.StatusOK, h.Invite(flowtest.ChatAnn, "ch:plans", "bob"))
	_, texts = h.History(flowtest.ChatBob, "channel=ch:plans")
	assert.Len(t, texts, 1, "with all that was written before")
	assert.Equal(t, http.StatusOK, h.Post(flowtest.ChatBob, "ch:plans", "hello").Code)
	assert.Equal(t, []string{"bob"}, h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:plans", "body": "hi @bob @cat"}).Names(), "only who can read it is named")
	hidden(flowtest.ChatCat)

	assert.Equal(t, http.StatusForbidden, h.Uninvite(flowtest.ChatBob, "ch:plans", "ann"), "Bob is no admin and owns no group")
	assert.Equal(t, http.StatusForbidden, h.Invite(flowtest.ChatBob, "ch:plans", "cat"), "and lets nobody in")
	assert.Equal(t, http.StatusForbidden, h.Edit(flowtest.ChatBob, "ch:plans", map[string]any{"archived": true}))
	assert.Equal(t, http.StatusOK, h.Uninvite(flowtest.ChatBob, "ch:plans", "me"))
	hidden(flowtest.ChatBob)
	assert.Equal(t, http.StatusOK, h.Invite(flowtest.ChatAnn, "ch:plans", "bob"))
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatRead, db.PermEffectDeny, "test"))
	hidden(flowtest.ChatBob)
}

// Scenario: an agent from another group is let into one channel, and into
// nothing else of the group.
func TestChatPrivate_Guests(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	h.Create(flowtest.ChatAnn, "alpha", "ui")
	h.MustPost(flowtest.ChatAnn, "ch:ui", "hi")
	assert.Equal(t, http.StatusForbidden, h.Invite(flowtest.ChatBob, "ch:ui", "eve"), "Bob does not manage it")
	assert.Equal(t, http.StatusForbidden, h.Invite(flowtest.ChatAnn, "ch:ui", "eve"), "Ann may not message Eve")
	assert.Equal(t, http.StatusBadRequest, h.Invite(flowtest.ChatAnn, "ch:ui", "bob"), "in it already")
	require.Equal(t, http.StatusOK, h.Invite("", "ch:alpha/ui", "eve"))
	assert.ElementsMatch(t, []string{"ch:beta/main", "ch:alpha/ui"}, h.Channels(flowtest.ChatEve, ""))
	_, texts := h.History(flowtest.ChatEve, "channel=ch:ui")
	assert.Equal(t, []string{"hi"}, texts)
	assert.Equal(t, http.StatusOK, h.Post(flowtest.ChatEve, "ch:ui", "thanks").Code)
	assert.Equal(t, http.StatusNotFound, h.Post(flowtest.ChatEve, "ch:alpha/main", "x").Code)
	assert.Equal(t, http.StatusForbidden,
		h.Call(flowtest.ChatEve, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "x"}).Code)
	assert.Equal(t, []string{"eve"}, h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:ui", "body": "welcome @eve"}).Names())
	require.Equal(t, http.StatusOK, h.Uninvite(flowtest.ChatAnn, "ch:ui", "eve"))
	// A guest brings in nobody it may not write to.
	h.Private(flowtest.ChatAnn, "plans")
	require.Equal(t, http.StatusOK, h.Invite("", "ch:alpha/plans", "eve"))
	assert.Equal(t, http.StatusForbidden, h.Invite(flowtest.ChatEve, "ch:plans", "cat"))
	require.Equal(t, http.StatusOK, h.Invite(flowtest.ChatAnn, "ch:plans", "cat"))
	assert.Equal(t, http.StatusOK, h.Invite(flowtest.ChatEve, "ch:plans", "cat"), "in it already")
	// An owner who is no member is of the group too.
	const owner = "chat-owner-aaaa-bbbb-cccc-000000000006"
	h.F.HaveConvWithTitle(owner, "owner")
	h.F.HaveEnrolledAgent(owner)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, owner, "test"))
	assert.Equal(t, http.StatusOK, h.Invite(flowtest.ChatAnn, "ch:plans", "owner"))
	require.Equal(t, http.StatusOK, h.Uninvite(flowtest.ChatEve, "ch:plans", "me"))
	assert.Equal(t, []string{"ch:beta/main"}, h.Channels(flowtest.ChatEve, ""))
}

// Scenario: access that came through the group ends with it, whether the agent
// is taken out, moved or retired. A guest stays, and a successor inherits.
func TestChatPrivate_EndsWithTheGroup(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	h.F.HaveAliveSession(flowtest.ChatBob, "spwn-chat-bob", "tmux-chat-bob", "/tmp/chat-bob")
	h.Private(flowtest.ChatAnn, "plans")
	for _, who := range []string{"bob", "cat", "eve"} {
		require.Equal(t, http.StatusOK, h.Invite("", "ch:alpha/plans", who))
	}
	reads := func(conv string) bool {
		t.Helper()
		code, _ := h.History(conv, "channel=ch:alpha/plans")
		return code == http.StatusOK
	}
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)

	heir := h.F.Reincarnate(flowtest.ChatBob, "go on").NewConv
	require.NotEmpty(t, heir)
	assert.True(t, reads(heir), "a successor inherits")

	h.F.HaveMember("beta", flowtest.ChatCat)
	require.True(t, reads(flowtest.ChatCat))
	require.NoError(t, db.RemoveAgentGroupMember(g.ID, flowtest.ChatCat))
	assert.False(t, reads(flowtest.ChatCat), "moved to beta")
	assert.NotContains(t, h.Channels(flowtest.ChatCat, ""), "ch:alpha/plans")
	assert.Equal(t, []string{"@cat"}, h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:plans", "body": "hi @cat"}).Unresolved)
	assert.NotContains(t, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/members?channel=ch:plans", nil).Body.String(), flowtest.ChatAgentID(t, flowtest.ChatCat))
	require.Equal(t, http.StatusOK, h.Invite("", "ch:alpha/plans", "cat"))
	assert.True(t, reads(flowtest.ChatCat), "as a guest now")
	assert.True(t, reads(flowtest.ChatEve), "always a guest")

	_, err = db.RetireAgentAuthorizationByConv(heir, "test", "")
	require.NoError(t, err)
	assert.False(t, reads(heir), "retired")

	require.NoError(t, db.RemoveAgentGroupMember(g.ID, flowtest.ChatAnn))
	assert.False(t, reads(flowtest.ChatAnn), "also whoever made it")
	assert.NotEqual(t, http.StatusOK, h.Edit(flowtest.ChatAnn, "ch:alpha/plans", map[string]any{"name": "mine"}))
}

// Scenario: two agents write to each other. Nobody else can read it, whatever
// they were granted, but the operator, who cannot write in it.
func TestChatDirect_BetweenTwoAgents(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/history?channel=dm:bob", nil).Code)
	first := h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:bob", "body": "psst"})
	h.MustPost(flowtest.ChatBob, "dm:ann", "yes?")
	code, texts := h.History(flowtest.ChatAnn, "channel=dm:bob")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"psst", "yes?"}, texts, "one conversation for both")
	assert.Contains(t, h.Channels(flowtest.ChatAnn, ""), "dm:"+flowtest.ChatAgentID(t, flowtest.ChatBob))
	assert.Contains(t, h.Channels(flowtest.ChatBob, ""), "dm:"+flowtest.ChatAgentID(t, flowtest.ChatAnn))
	h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "in a thread", "ask": "ann"})
	assert.Equal(t, []string{first.ID}, h.Waiting(flowtest.ChatAnn, "?on=me"))

	p, err := db.GetChatPost(first.ID)
	require.NoError(t, err)
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatCat, agentd.PermChatRead, db.PermEffectGrant, "test"))
	require.NoError(t, db.SetAgentPermissionOverrideWithScope(flowtest.ChatCat, agentd.PermChatPost, db.PermEffectGrant, `{"channel":["`+p.ChannelID+`"]}`, "test"))
	code, _ = h.History(flowtest.ChatCat, "channel="+p.ChannelID)
	assert.Equal(t, http.StatusNotFound, code)
	assert.Equal(t, http.StatusNotFound, h.Post(flowtest.ChatCat, p.ChannelID, "x").Code)
	assert.Empty(t, h.Waiting(flowtest.ChatCat, ""))
	assert.Equal(t, http.StatusBadRequest, h.Invite(flowtest.ChatAnn, "dm:bob", "cat"))

	assert.NotContains(t, h.Channels("", ""), p.ChannelID)
	assert.Contains(t, h.Channels("", "?along=1"), p.ChannelID)
	assert.NotContains(t, h.Channels(flowtest.ChatCat, "?along=1"), p.ChannelID)
	_, texts = h.History("", "channel="+p.ChannelID)
	assert.Equal(t, []string{"psst", "yes?"}, texts)
	assert.Equal(t, http.StatusForbidden, h.Post("", p.ChannelID, "x").Code)
	assert.Equal(t, http.StatusForbidden, h.Call("", http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": first.ID, "done": true}).Code)
	assert.Equal(t, http.StatusBadRequest, h.Post(flowtest.ChatAnn, "dm:ann", "x").Code)
	assert.Equal(t, http.StatusNotFound,
		h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "dm:bob", "body": "x", "ask": "operator"}).Code,
		"the operator could not answer here")
	assert.Equal(t, []string{"@operator"}, h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:bob", "body": "hi @operator @bob"}).Unresolved)

	// What the two wrote stays readable when one of them is deleted.
	bobID := flowtest.ChatAgentID(t, flowtest.ChatBob)
	_, err = db.DeleteAgentByConvID(flowtest.ChatBob)
	require.NoError(t, err)
	code, texts = h.History(flowtest.ChatAnn, "channel=dm:"+bobID)
	assert.Equal(t, http.StatusOK, code)
	assert.Len(t, texts, 3)
	assert.Equal(t, http.StatusNotFound, h.Post(flowtest.ChatAnn, "dm:"+bobID, "are you there?").Code)
}

// Scenario: who may write a direct message to an agent is the rule for messages.
// An agent that was written to can always answer, in the thread, as with a reply.
func TestChatDirect_FollowsTheMessageRule(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	assert.Equal(t, http.StatusForbidden, h.Post(flowtest.ChatAnn, "dm:eve", "hi").Code, "no shared group")
	kept, err := db.ListChatDirectChannels()
	require.NoError(t, err)
	assert.Empty(t, kept)
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatAnn, agentd.PermMessageDirect, db.PermEffectGrant, "test"))
	hi := h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:eve", "body": "hi"})
	rewrite := func(want int) {
		t.Helper()
		assert.Equal(t, want, h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": hi.ID, "body": "new text"}).Code)
	}
	_, err = db.RevokeAgentPermission(flowtest.ChatAnn, agentd.PermMessageDirect)
	require.NoError(t, err)
	rewrite(http.StatusForbidden)
	assert.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": hi.ID, "body": "hi"}).Code, "nothing changes")
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatAnn, agentd.PermMessageDirect, db.PermEffectGrant, "test"))
	rewrite(http.StatusOK)
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+hi.ID, nil).Code)
	again := h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:eve", "body": "are you there?"})
	_, err = db.RevokeAgentPermission(flowtest.ChatAnn, agentd.PermMessageDirect)
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, h.Post(flowtest.ChatEve, "dm:ann", "something else").Code, "as with a message")
	h.Send(flowtest.ChatEve, map[string]any{"thread": again.ID, "body": "an answer"})
	h.Send(flowtest.ChatAnn, map[string]any{"thread": again.ID, "body": "I was answered"})
	assert.Equal(t, http.StatusForbidden, h.Post(flowtest.ChatAnn, "dm:eve", "one more thing").Code)

	// The operator and an agent write to each other.
	require.Equal(t, http.StatusOK, h.Post(flowtest.ChatBob, "dm:operator", "question").Code)
	require.Equal(t, http.StatusOK, h.Post("", "dm:bob", "answer").Code)
	_, texts := h.History("", "channel=dm:bob")
	assert.Equal(t, []string{"question", "answer"}, texts)
	assert.Contains(t, h.Channels("", ""), "dm:"+flowtest.ChatAgentID(t, flowtest.ChatBob))
	const loner = "chat-loner-aaaa-bbbb-cccc-000000000005"
	h.F.HaveConvWithTitle(loner, "loner")
	h.F.HaveEnrolledAgent(loner)
	assert.Equal(t, http.StatusForbidden, h.Post(loner, "dm:operator", "hi").Code)
	require.Equal(t, http.StatusOK, h.Post("", "dm:loner", "hello").Code)
	assert.Equal(t, http.StatusOK, h.Post(loner, "dm:operator", "hi").Code)

	// A deny of posting is for channels. For direct messages it is the one of
	// messages, and to the operator that of notify-human.
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatPost, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusForbidden, h.Post(flowtest.ChatBob, "ch:alpha/main", "x").Code)
	assert.Equal(t, http.StatusOK, h.Post(flowtest.ChatBob, "dm:operator", "x").Code)
	assert.Equal(t, http.StatusOK, h.Post(flowtest.ChatBob, "dm:cat", "x").Code)
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermHumanNotify, db.PermEffectDeny, "test"))
	assert.Equal(t, http.StatusForbidden, h.Post(flowtest.ChatBob, "dm:operator", "y").Code)
}

// Scenario: agents use private channels and direct messages from the CLI.
func TestChatPrivate_CLI(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	_, errs, rc := h.Cli(flowtest.ChatAnn, "channels", "create", "plans", "--private")
	require.Zero(t, rc, errs)
	out, _, _ := h.Cli(flowtest.ChatAnn, "channels", "add", "ch:plans", "bob")
	assert.Equal(t, "bob is now in ch:alpha/plans.\n", out)
	out, _, _ = h.Cli(flowtest.ChatAnn, "channels", "add", "ch:plans", "bob")
	assert.Equal(t, "bob was already in ch:alpha/plans.\n", out)
	out, _, rc = h.Cli(flowtest.ChatBob, "channels", "members", "ch:plans")
	require.Zero(t, rc)
	assert.Contains(t, out, "ch:alpha/plans (private)\n  ann ("+flowtest.ChatAgentID(t, flowtest.ChatAnn)+")  admin  offline\n  bob ("+flowtest.ChatAgentID(t, flowtest.ChatBob)+")  offline  1 waiting for it  added by ann\n")
	out, _, _ = h.Cli(flowtest.ChatBob, "channels", "remove", "ch:plans", "me")
	assert.Equal(t, "bob is no longer in ch:alpha/plans.\n", out)

	out, errs, rc = h.Cli(flowtest.ChatAnn, "message", "dm:bob", "psst")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Posted in the direct messages with bob: #1 (po_")
	out, _, _ = h.Cli(flowtest.ChatBob, "history", "dm:ann")
	assert.Contains(t, out, "Direct messages with ann\n")
	out, _, _ = h.Cli(flowtest.ChatBob, "channels", "ls")
	assert.Regexp(t, `dm:agt_\w+ +1 posts  ch_\w+  direct: ann`, out)
	out, _, _ = h.Cli("", "channels", "ls", "--along")
	assert.Regexp(t, `direct: (ann, bob|bob, ann)`, out)
}
