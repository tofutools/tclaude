package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type chatAbsentAnswer struct {
	ID         string   `json:"id"`
	Unresolved []string `json:"unresolved"`
	Mentioned  []struct {
		ID string `json:"id"`
	} `json:"mentioned"`
	Absent []struct {
		ID   string   `json:"id"`
		Name string   `json:"name"`
		May  []string `json:"may"`
	} `json:"absent"`
}

// may is what the author may do for each that is absent, by name.
func (a chatAbsentAnswer) may() map[string]string {
	out := map[string]string{}
	for _, one := range a.Absent {
		out[one.Name] = strings.Join(one.May, " ")
	}
	return out
}

func (h *chatFlow) naming(conv, method, path string, body map[string]any) (out chatAbsentAnswer) {
	h.t.Helper()
	rec := h.call(conv, method, path, body)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (h *chatFlow) letIn(conv, path, channel, who, post string) int {
	return h.call(conv, http.MethodPost, "/v1/chat/"+path, map[string]any{"channel": channel, "agent": who, "post": post}).Code
}

// toldOf counts the agent's messages with the post's text.
func (h *chatFlow) toldOf(conv, text string) (n int) {
	h.t.Helper()
	for _, m := range inboxOf(h.t, conv) {
		rec := h.call(conv, http.MethodGet, "/v1/messages/"+fmt.Sprint(m.ID), nil)
		require.Equal(h.t, http.StatusOK, rec.Code)
		if strings.Contains(rec.Body.String(), text) {
			n++
		}
	}
	return n
}

const chatPosts, chatWouldWake = "/v1/chat/posts", "/v1/chat/wakes"

// Scenario: ann makes a private channel and names bob, who is not in it. Added for the post,
// bob is told of it once, and counts as named.
func TestChatAbsent_Add(t *testing.T) {
	h := newChatFlow(t)
	h.private(chatAnn, "plans")
	body := map[string]any{"channel": "ch:alpha/plans", "body": "@bob please look, @nobody too"}
	for _, path := range []string{chatWouldWake, chatPosts} {
		out := h.naming(chatAnn, http.MethodPost, path, body)
		assert.Equal(t, map[string]string{"bob": "add invite dm"}, out.may(), path)
		assert.Equal(t, []string{"@nobody"}, out.Unresolved, path)
		assert.Empty(t, out.Mentioned, path)
	}
	post := h.naming(chatAnn, http.MethodPost, chatPosts, body)
	other := h.naming(chatAnn, http.MethodPost, chatPosts, map[string]any{"channel": "ch:alpha/plans", "body": "names nobody, `@bob`"})
	bob := chatAgentID(t, chatBob)

	assert.Equal(t, http.StatusBadRequest, h.letIn(chatAnn, "members", "ch:alpha/plans", bob, other.ID), "a post that does not name bob")
	assert.Equal(t, http.StatusBadRequest, h.letIn(chatAnn, "members", "ch:alpha/plans", bob, h.say(chatAnn, "@bob here").ID), "a post elsewhere")
	assert.Zero(t, h.toldOf(chatBob, "please look"))

	require.Equal(t, http.StatusOK, h.letIn(chatAnn, "members", "ch:alpha/plans", bob, post.ID))
	require.Equal(t, http.StatusOK, h.letIn(chatAnn, "members", "ch:alpha/plans", bob, post.ID), "again")
	assert.Equal(t, 1, h.toldOf(chatBob, "please look"))
	rec := h.call(chatAnn, http.MethodGet, "/v1/chat/history?channel=ch:alpha/plans", nil)
	assert.Contains(t, rec.Body.String(), `"mentions":[{"id":"`+bob+`"`)
}

// Scenario: bob is invited for two posts, the first when he was invited already. He is told of
// both when he joins or is added, but not of one that names him no more.
func TestChatAbsent_Invite(t *testing.T) {
	h := newChatFlow(t)
	bob := chatAgentID(t, chatBob)
	for _, tc := range []struct {
		name string
		edit bool
		in   func(at string) int
		told int
	}{
		{"joins", false, func(at string) int { return h.answer(chatBob, at, true) }, 1},
		{"edited", true, func(at string) int { return h.answer(chatBob, at, true) }, 0},
		{"added", false, func(at string) int { return h.invite("", at, bob) }, 1},
	} {
		h.private(chatAnn, tc.name)
		at := "ch:alpha/" + tc.name
		post := h.naming(chatAnn, http.MethodPost, chatPosts, map[string]any{"channel": at, "body": "@bob please look at " + tc.name})
		require.Equal(t, http.StatusOK, h.ask(chatAnn, at, bob))
		require.Equal(t, http.StatusOK, h.letIn(chatAnn, "invitations", at, bob, post.ID), "for a post, invited already")
		second := h.naming(chatAnn, http.MethodPost, chatPosts, map[string]any{"channel": at, "body": "@bob and then " + tc.name})
		require.Equal(t, http.StatusOK, h.letIn(chatAnn, "invitations", at, bob, second.ID))
		if tc.edit {
			h.naming(chatAnn, http.MethodPatch, chatPosts, map[string]any{"post": post.ID, "body": "never mind"})
		}
		assert.Zero(t, h.toldOf(chatBob, "please look at "+tc.name), tc.name)
		require.Equal(t, http.StatusOK, tc.in(at))
		assert.Equal(t, 1, h.toldOf(chatBob, "and then "+tc.name), tc.name)
		assert.Equal(t, tc.told, h.toldOf(chatBob, "please look at "+tc.name), tc.name)
	}
}

// Scenario: who the author cannot see stays a name like any other, and who may not let
// anybody in is offered the direct message alone. An edit offers only new names.
func TestChatAbsent_WhoAndWhat(t *testing.T) {
	h := newChatFlowWithCat(t)
	eve := chatAgentID(t, chatEve)
	out := h.naming(chatAnn, http.MethodPost, chatPosts, map[string]any{"channel": "ch:alpha", "body": "@eve and @" + eve})
	assert.Empty(t, out.Absent)
	assert.Equal(t, []string{"@eve", "@" + eve}, out.Unresolved)

	// The operator sees everybody, and may do everything.
	out = h.naming("", http.MethodPost, chatPosts, map[string]any{"channel": "ch:alpha", "body": "look, @eve, @bob"})
	assert.Equal(t, map[string]string{"eve": "add invite dm"}, out.may())
	assert.Len(t, out.Mentioned, 1)

	h.private(chatAnn, "plans")
	require.Equal(t, http.StatusOK, h.invite(chatAnn, "ch:alpha/plans", chatAgentID(t, chatBob)))
	out = h.naming(chatBob, http.MethodPost, chatPosts, map[string]any{"channel": "ch:alpha/plans", "body": "hello"})
	edited := h.naming(chatBob, http.MethodPatch, chatPosts, map[string]any{"post": out.ID, "body": "hello @cat"})
	assert.Equal(t, map[string]string{"cat": "dm"}, edited.may())
	edited = h.naming(chatBob, http.MethodPatch, chatPosts, map[string]any{"post": out.ID, "body": "hello again @cat"})
	assert.Empty(t, edited.Absent, "offered already")
	assert.Empty(t, edited.Unresolved)
	assert.Equal(t, http.StatusForbidden, h.letIn(chatBob, "members", "ch:alpha/plans", chatAgentID(t, chatCat), out.ID))

	// cat comes in without the post. A reader cannot have it count, its author can.
	require.Equal(t, http.StatusOK, h.invite(chatAnn, "ch:alpha/plans", chatAgentID(t, chatCat)))
	for _, who := range []struct {
		conv string
		told int
	}{{chatAnn, 0}, {chatBob, 1}} {
		require.Equal(t, http.StatusOK, h.letIn(who.conv, "members", "ch:alpha/plans", chatAgentID(t, chatCat), out.ID))
		assert.Equal(t, who.told, h.toldOf(chatCat, "hello again"))
	}

	out = h.naming(chatAnn, http.MethodPost, chatPosts, map[string]any{"channel": "dm:bob", "body": "ask @cat"})
	assert.Equal(t, map[string]string{"cat": "dm"}, out.may(), "nobody comes into a direct message")
}

// Scenario: the command says who is not there and how to change it, and --absent does it.
func TestChatAbsent_CLI(t *testing.T) {
	h := newChatFlow(t)
	h.private(chatAnn, "plans")
	bob := chatAgentID(t, chatBob)
	out, _, rc := h.cli(chatAnn, "post", "ch:alpha/plans", "@bob look", "--dry-run", "--absent", "dm")
	require.Zero(t, rc, out)
	assert.Contains(t, out, "bob ("+bob+") is not in")
	assert.Contains(t, out, "--absent dm would")

	out, _, rc = h.cli(chatAnn, "post", "ch:alpha/plans", "@bob look")
	require.Zero(t, rc, out)
	assert.Contains(t, out, "tclaude agent chat channels add ch:alpha/plans "+bob+" --post po_")
	assert.Contains(t, out, "tclaude agent chat channels invite ch:alpha/plans "+bob+" --post po_")

	out, _, rc = h.cli(chatAnn, "post", "ch:alpha/plans", "@bob look\nagain", "--absent", "dm", "--json")
	require.Zero(t, rc, out)
	assert.Contains(t, out, `"done":"dm"`)
	rec := h.call(chatBob, http.MethodGet, "/v1/chat/history?channel=dm:ann", nil)
	assert.Contains(t, rec.Body.String(), `I named you in #plans (alpha), where you are not a member:\n\n\u003e @bob look\n\u003e again`)
	assert.Equal(t, http.StatusNotFound, h.call(chatBob, http.MethodGet, "/v1/chat/history?channel=ch:alpha/plans", nil).Code)

	_, stderr, rc := h.cli(chatAnn, "post", "ch:alpha/plans", "@bob look", "--absent", "tell")
	assert.NotZero(t, rc)
	assert.Contains(t, stderr, "--absent takes add, invite or dm")

	// The answer to the first did not come through: the same again does what is left.
	_, _, rc = h.cli(chatAnn, "post", "ch:alpha/plans", "@bob look", "--key", "k1")
	require.Zero(t, rc)
	out, _, rc = h.cli(chatAnn, "post", "ch:alpha/plans", "@bob look", "--key", "k1", "--absent", "add")
	require.Zero(t, rc, out)
	assert.Contains(t, out, "bob is in the channel now and is told of the post")
	assert.Equal(t, http.StatusOK, h.call(chatBob, http.MethodGet, "/v1/chat/history?channel=ch:alpha/plans", nil).Code)
}
