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

// Scenario: one word is in a channel of each kind. Everybody finds it where they can
// read, and nothing tells them of the rest. The operator finds it everywhere.
func TestChatSearch_OnlyWhatTheCallerMayRead(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	h.MustPost(flowtest.ChatAnn, "ch:alpha", "needle in alpha")
	h.MustPost(flowtest.ChatEve, "ch:beta", "needle in beta")
	h.Private(flowtest.ChatAnn, "plans")
	require.Equal(t, http.StatusOK, h.Invite(flowtest.ChatAnn, "ch:alpha/plans", "bob"))
	h.MustPost(flowtest.ChatAnn, "ch:alpha/plans", "needle in plans")
	h.MustPost(flowtest.ChatAnn, "dm:bob", "needle between ann and bob")

	everything := []string{"needle between ann and bob", "needle in plans", "needle in beta", "needle in alpha"}
	assert.Equal(t, everything, h.Posts("", "q", "needle"), "the operator, who is in neither the private channel nor the direct messages")
	assert.Equal(t, []string{"needle between ann and bob", "needle in plans", "needle in alpha"}, h.Posts(flowtest.ChatAnn, "q", "needle"))
	assert.Equal(t, []string{"needle between ann and bob", "needle in plans", "needle in alpha"}, h.Posts(flowtest.ChatBob, "q", "needle"))
	assert.Equal(t, []string{"needle in alpha"}, h.Posts(flowtest.ChatCat, "q", "needle"), "in the group, but not invited")
	assert.Equal(t, []string{"needle in beta"}, h.Posts(flowtest.ChatEve, "q", "needle"), "not in the group")

	// What the operator is not in says so.
	along := []string{}
	for _, hit := range h.Search("", "q", "needle", "messages", "1").Hits {
		along = append(along, hit.Channel.Along)
		assert.Empty(t, hit.Post.Body)
	}
	assert.Equal(t, []string{"direct", "private", "", ""}, along)

	// The id of a post, a channel or an author that is hidden is like one that is not there.
	secret := h.Search("", "q", "plans", "messages", "1").Hits[0].Post.ID
	assert.Len(t, h.Search("", "q", secret).Hits, 1, "an id finds its post without the search for messages")
	assert.Len(t, h.Search(flowtest.ChatBob, "q", secret).Hits, 1)
	hidden := h.Call(flowtest.ChatEve, http.MethodGet, "/v1/chat/search?messages=1&q="+secret, nil)
	none := h.Call(flowtest.ChatEve, http.MethodGet, "/v1/chat/search?messages=1&q=po_00000000000000000000000000000000", nil)
	assert.Equal(t, none.Code, hidden.Code)
	assert.JSONEq(t, none.Body.String(), hidden.Body.String())
	assert.Empty(t, h.Posts(flowtest.ChatEve, "from", "ann"))
	assert.Empty(t, h.Posts(flowtest.ChatEve, "from", "nobody"))
	assert.Empty(t, h.Posts(flowtest.ChatEve, "q", "needle", "before", secret), "nor does a page before a hidden post tell of it")
	assert.Equal(t, []string{"needle in beta", "needle in alpha"}, h.Posts("", "q", "needle", "before", secret))
	assert.Equal(t, []string{"needle in alpha"}, h.Posts(flowtest.ChatCat, "from", h.AgentID(flowtest.ChatAnn)[:12]), "the beginning of an id")
	for _, address := range []string{"ch:alpha/plans", "ch:alpha/nothing"} {
		assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatCat, http.MethodGet, "/v1/chat/search?in="+address, nil).Code)
	}

	// Permissions: one with a scope, and one denied.
	flowtest.GrantScoped(t, h.F, flowtest.ChatEve, agentd.PermChatRead, map[string]any{"group": []string{"alpha"}})
	assert.Equal(t, []string{"needle in beta", "needle in alpha"}, h.Posts(flowtest.ChatEve, "q", "needle"), "a private channel stays closed, and so do others' direct messages")
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatCat, agentd.PermChatRead, db.PermEffectDeny, "test"))
	assert.Empty(t, h.Posts(flowtest.ChatCat, "q", "needle"))

	// Out of the group: what was there is gone, the direct messages stay.
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.RemoveAgentGroupMember(g.ID, flowtest.ChatBob))
	assert.NotContains(t, h.Posts(flowtest.ChatBob, "q", "needle"), "needle in alpha")
	assert.Contains(t, h.Posts(flowtest.ChatBob, "q", "needle"), "needle between ann and bob")
}

// Scenario: names are found without the messages, and an agent finds only those that
// `chat channels` and `agent ls` give it.
func TestChatSearch_Names(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	h.Private(flowtest.ChatAnn, "plans")
	h.Create(flowtest.ChatAnn, "alpha", "ui-plans")
	h.MustPost(flowtest.ChatAnn, "ch:alpha/plans", "plans are not searched")
	h.MustPost(flowtest.ChatAnn, "dm:bob", "hello")
	ann, bob := h.AgentID(flowtest.ChatAnn), h.AgentID(flowtest.ChatBob)

	all := h.Search("", "q", "plans")
	assert.Equal(t, []string{"ch:alpha/plans", "ch:alpha/ui-plans"}, all.Names())
	assert.False(t, all.Messages)
	assert.Empty(t, all.Hits)
	assert.Equal(t, []string{"ch:alpha/ui-plans"}, h.Search(flowtest.ChatCat, "q", "plans").Names())
	assert.Empty(t, h.Search(flowtest.ChatEve, "q", "plans").Names())

	assert.Contains(t, h.Search("", "q", "BOB").Names(), "bob")
	assert.Len(t, h.Search("", "q", "bob").Direct, 1, "the operator is not in it")
	assert.Equal(t, []string{"bob", "dm:" + bob}, h.Search(flowtest.ChatAnn, "q", "bob").Names())
	assert.Equal(t, []string{"bob"}, h.Search(flowtest.ChatCat, "q", "bob").Names(), "nothing about others' direct messages")
	assert.Empty(t, h.Search(flowtest.ChatEve, "q", "bob").Names())
	assert.Empty(t, h.Search(flowtest.ChatEve, "q", bob).Names(), "nor by the id")
	assert.Contains(t, h.Search(flowtest.ChatCat, "q", ann[:12]).Names(), "ann")

	// A retired one only the operator finds, by its name, marked.
	_, err := db.RetireAgent(flowtest.ChatAnn, "test", "")
	require.NoError(t, err)
	found := h.Search("", "q", "ann").Agents
	require.Len(t, found, 1)
	assert.True(t, found[0].Retired)
	assert.Empty(t, h.Search(flowtest.ChatCat, "q", "ann").Agents)
}

// Scenario: the command says what it did not do, and gives the next page.
func TestChatSearch_CLI(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	for _, text := range []string{"release one", "release two", "release three"} {
		h.MustPost(flowtest.ChatAnn, "ch:alpha", text)
	}
	out, errs, rc := h.Cli(flowtest.ChatBob, "search", "release")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Nothing found.")
	assert.Contains(t, out, "Messages were not searched: add --messages")

	out, errs, rc = h.Cli(flowtest.ChatBob, "search", "release", "--messages", "--limit", "2")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "**release** three")
	assert.NotContains(t, out, "**release** one")
	assert.NotContains(t, out, "not searched")
	last := h.Search(flowtest.ChatBob, "q", "two", "messages", "1").Hits[0].Post.ID
	assert.Contains(t, out, "Older: tclaude agent chat search release --messages --before "+last+" --limit 2")
	out, _, _ = h.Cli(flowtest.ChatBob, "search", "release", "--messages", "--before", last)
	assert.Contains(t, out, "**release** one")
	assert.NotContains(t, out, "three")

	out, _, _ = h.Cli(flowtest.ChatBob, "search", "rel", "-m")
	assert.Contains(t, out, "Words of up to 3 letters are searched whole.")
	out, _, _ = h.Cli(flowtest.ChatBob, "search", "--from", "ann", "--since", "2020-01-01")
	assert.Contains(t, out, "release one", "a filter is for messages alone")
	out, _, _ = h.Cli(flowtest.ChatBob, "search", "--from", "ann", "--until", "2020-01-01")
	assert.Contains(t, out, "Nothing found.")
	recent, _, rc := h.Cli(flowtest.ChatBob, "search", "--from", "ann", "--since", "2h")
	require.Zero(t, rc)
	all, _, _ := h.Cli(flowtest.ChatBob, "search", "--from", "ann", "--since", "2020-01-01")
	assert.Equal(t, all, recent)
	_, errs, rc = h.Cli(flowtest.ChatBob, "search", "x", "--since", "yesterday")
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "--since: \"yesterday\" is no time")
	_, errs, rc = h.Cli(flowtest.ChatBob, "search", "*", "--messages")
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "no word to search for")
}
