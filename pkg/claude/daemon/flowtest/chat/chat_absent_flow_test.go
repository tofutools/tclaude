package chat_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

const chatPosts, chatWouldWake = "/v1/chat/posts", "/v1/chat/wakes"

// Scenario: ann makes a private channel and names bob, who is not in it. Added for the post,
// bob is told of it once, and counts as named.
func TestChatAbsent_Add(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.Private(flowtest.ChatAnn, "plans")
	body := map[string]any{"channel": "ch:alpha/plans", "body": "@bob please look, @nobody too"}
	for _, path := range []string{chatWouldWake, chatPosts} {
		out := h.Naming(flowtest.ChatAnn, http.MethodPost, path, body)
		assert.Equal(t, map[string]string{"bob": "add invite dm"}, out.May(), path)
		assert.Equal(t, []string{"@nobody"}, out.Unresolved, path)
		assert.Empty(t, out.Mentioned, path)
	}
	post := h.Naming(flowtest.ChatAnn, http.MethodPost, chatPosts, body)
	other := h.Naming(flowtest.ChatAnn, http.MethodPost, chatPosts, map[string]any{"channel": "ch:alpha/plans", "body": "names nobody, `@bob`"})
	bob := flowtest.ChatAgentID(t, flowtest.ChatBob)

	assert.Equal(t, http.StatusBadRequest, h.LetIn(flowtest.ChatAnn, "members", "ch:alpha/plans", bob, other.ID), "a post that does not name bob")
	assert.Equal(t, http.StatusBadRequest, h.LetIn(flowtest.ChatAnn, "members", "ch:alpha/plans", bob, h.Say(flowtest.ChatAnn, "@bob here").ID), "a post elsewhere")
	assert.Zero(t, h.ToldOf(flowtest.ChatBob, "please look"))

	require.Equal(t, http.StatusOK, h.LetIn(flowtest.ChatAnn, "members", "ch:alpha/plans", bob, post.ID))
	require.Equal(t, http.StatusOK, h.LetIn(flowtest.ChatAnn, "members", "ch:alpha/plans", bob, post.ID), "again")
	assert.Equal(t, 1, h.ToldOf(flowtest.ChatBob, "please look"))
	rec := h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/history?channel=ch:alpha/plans", nil)
	assert.Contains(t, rec.Body.String(), `"mentions":[{"id":"`+bob+`"`)
}

// Scenario: bob is invited for two posts, the first when he was invited already. He is told of
// both when he joins or is added, but not of one that names him no more.
func TestChatAbsent_Invite(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	bob := flowtest.ChatAgentID(t, flowtest.ChatBob)
	for _, tc := range []struct {
		name string
		edit bool
		in   func(at string) int
		told int
	}{
		{"joins", false, func(at string) int { return h.Answer(flowtest.ChatBob, at, true) }, 1},
		{"edited", true, func(at string) int { return h.Answer(flowtest.ChatBob, at, true) }, 0},
		{"added", false, func(at string) int { return h.Invite("", at, bob) }, 1},
	} {
		h.Private(flowtest.ChatAnn, tc.name)
		at := "ch:alpha/" + tc.name
		post := h.Naming(flowtest.ChatAnn, http.MethodPost, chatPosts, map[string]any{"channel": at, "body": "@bob please look at " + tc.name})
		require.Equal(t, http.StatusOK, h.Ask(flowtest.ChatAnn, at, bob))
		require.Equal(t, http.StatusOK, h.LetIn(flowtest.ChatAnn, "invitations", at, bob, post.ID), "for a post, invited already")
		second := h.Naming(flowtest.ChatAnn, http.MethodPost, chatPosts, map[string]any{"channel": at, "body": "@bob and then " + tc.name})
		require.Equal(t, http.StatusOK, h.LetIn(flowtest.ChatAnn, "invitations", at, bob, second.ID))
		if tc.edit {
			h.Naming(flowtest.ChatAnn, http.MethodPatch, chatPosts, map[string]any{"post": post.ID, "body": "never mind"})
		}
		assert.Zero(t, h.ToldOf(flowtest.ChatBob, "please look at "+tc.name), tc.name)
		require.Equal(t, http.StatusOK, tc.in(at))
		assert.Equal(t, 1, h.ToldOf(flowtest.ChatBob, "and then "+tc.name), tc.name)
		assert.Equal(t, tc.told, h.ToldOf(flowtest.ChatBob, "please look at "+tc.name), tc.name)
	}
}

// Scenario: who the author cannot see stays a name like any other, and who may not let
// anybody in is offered the direct message alone. An edit offers only new names.
func TestChatAbsent_WhoAndWhat(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	eve := flowtest.ChatAgentID(t, flowtest.ChatEve)
	out := h.Naming(flowtest.ChatAnn, http.MethodPost, chatPosts, map[string]any{"channel": "ch:alpha", "body": "@eve and @" + eve})
	assert.Empty(t, out.Absent)
	assert.Equal(t, []string{"@eve", "@" + eve}, out.Unresolved)

	// The operator sees everybody, and may do everything.
	out = h.Naming("", http.MethodPost, chatPosts, map[string]any{"channel": "ch:alpha", "body": "look, @eve, @bob"})
	assert.Equal(t, map[string]string{"eve": "add invite dm"}, out.May())
	assert.Len(t, out.Mentioned, 1)

	h.Private(flowtest.ChatAnn, "plans")
	require.Equal(t, http.StatusOK, h.Invite(flowtest.ChatAnn, "ch:alpha/plans", flowtest.ChatAgentID(t, flowtest.ChatBob)))
	out = h.Naming(flowtest.ChatBob, http.MethodPost, chatPosts, map[string]any{"channel": "ch:alpha/plans", "body": "hello"})
	edited := h.Naming(flowtest.ChatBob, http.MethodPatch, chatPosts, map[string]any{"post": out.ID, "body": "hello @cat"})
	assert.Equal(t, map[string]string{"cat": "dm"}, edited.May())
	edited = h.Naming(flowtest.ChatBob, http.MethodPatch, chatPosts, map[string]any{"post": out.ID, "body": "hello again @cat"})
	assert.Empty(t, edited.Absent, "offered already")
	assert.Empty(t, edited.Unresolved)
	assert.Equal(t, http.StatusForbidden, h.LetIn(flowtest.ChatBob, "members", "ch:alpha/plans", flowtest.ChatAgentID(t, flowtest.ChatCat), out.ID))

	// cat comes in without the post. A reader cannot have it count, its author can.
	require.Equal(t, http.StatusOK, h.Invite(flowtest.ChatAnn, "ch:alpha/plans", flowtest.ChatAgentID(t, flowtest.ChatCat)))
	for _, who := range []struct {
		conv string
		told int
	}{{flowtest.ChatAnn, 0}, {flowtest.ChatBob, 1}} {
		require.Equal(t, http.StatusOK, h.LetIn(who.conv, "members", "ch:alpha/plans", flowtest.ChatAgentID(t, flowtest.ChatCat), out.ID))
		assert.Equal(t, who.told, h.ToldOf(flowtest.ChatCat, "hello again"))
	}

	out = h.Naming(flowtest.ChatAnn, http.MethodPost, chatPosts, map[string]any{"channel": "dm:bob", "body": "ask @cat"})
	assert.Equal(t, map[string]string{"cat": "dm"}, out.May(), "nobody comes into a direct message")
}

// Scenario: the command says who is not there and how to change it, and --absent does it.
func TestChatAbsent_CLI(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.Private(flowtest.ChatAnn, "plans")
	bob := flowtest.ChatAgentID(t, flowtest.ChatBob)
	out, _, rc := h.Cli(flowtest.ChatAnn, "post", "ch:alpha/plans", "@bob look", "--dry-run", "--absent", "dm")
	require.Zero(t, rc, out)
	assert.Contains(t, out, "bob ("+bob+") is not in")
	assert.Contains(t, out, "--absent dm would")

	out, _, rc = h.Cli(flowtest.ChatAnn, "post", "ch:alpha/plans", "@bob look")
	require.Zero(t, rc, out)
	assert.Contains(t, out, "tclaude agent chat channels add ch:alpha/plans "+bob+" --post po_")
	assert.Contains(t, out, "tclaude agent chat channels invite ch:alpha/plans "+bob+" --post po_")

	out, _, rc = h.Cli(flowtest.ChatAnn, "post", "ch:alpha/plans", "@bob look\nagain", "--absent", "dm", "--json")
	require.Zero(t, rc, out)
	assert.Contains(t, out, `"done":"dm"`)
	rec := h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/history?channel=dm:ann", nil)
	assert.Contains(t, rec.Body.String(), `I named you in #plans (alpha), where you are not a member:\n\n\u003e @bob look\n\u003e again`)
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/history?channel=ch:alpha/plans", nil).Code)

	_, stderr, rc := h.Cli(flowtest.ChatAnn, "post", "ch:alpha/plans", "@bob look", "--absent", "tell")
	assert.NotZero(t, rc)
	assert.Contains(t, stderr, "--absent takes add, invite or dm")

	// The answer to the first did not come through: the same again does what is left.
	_, _, rc = h.Cli(flowtest.ChatAnn, "post", "ch:alpha/plans", "@bob look", "--key", "k1")
	require.Zero(t, rc)
	out, _, rc = h.Cli(flowtest.ChatAnn, "post", "ch:alpha/plans", "@bob look", "--key", "k1", "--absent", "add")
	require.Zero(t, rc, out)
	assert.Contains(t, out, "bob is in the channel now and is told of the post")
	assert.Equal(t, http.StatusOK, h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/history?channel=ch:alpha/plans", nil).Code)
}
