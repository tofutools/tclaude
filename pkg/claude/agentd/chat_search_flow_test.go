package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

type chatFound struct {
	Agents []struct {
		ID      string `json:"agent_id"`
		Name    string
		Retired bool
	}
	Channels, Direct []struct{ Address, Name, Along string }
	Messages, More   bool
	Hits             []struct {
		Post struct {
			ID, Thread, Body string
			AuthorName       string `json:"author_name"`
		}
		Channel struct{ Address, Name, Along string }
		Piece   []struct {
			Text  string
			Match bool
		}
	}
}

func (h *chatFlow) search(conv string, query ...string) (out chatFound) {
	h.t.Helper()
	q := url.Values{}
	for i := 0; i < len(query); i += 2 {
		q.Set(query[i], query[i+1])
	}
	rec := h.call(conv, http.MethodGet, "/v1/chat/search?"+q.Encode(), nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// posts gives the texts that a search for messages finds.
func (h *chatFlow) posts(conv string, query ...string) []string {
	h.t.Helper()
	texts := []string{}
	for _, hit := range h.search(conv, append(query, "messages", "1")...).Hits {
		text := ""
		for _, piece := range hit.Piece {
			text += piece.Text
		}
		texts = append(texts, text)
	}
	return texts
}

func (f chatFound) names() []string {
	names := []string{}
	for _, a := range f.Agents {
		names = append(names, a.Name)
	}
	for _, c := range append(f.Channels, f.Direct...) {
		names = append(names, c.Address)
	}
	return names
}

func (h *chatFlow) agentID(conv string) string {
	h.t.Helper()
	id, err := db.AgentIDForConv(conv)
	require.NoError(h.t, err)
	require.NotEmpty(h.t, id)
	return id
}

// Scenario: one word is in a channel of each kind. Everybody finds it where they can
// read, and nothing tells them of the rest. The operator finds it everywhere.
func TestChatSearch_OnlyWhatTheCallerMayRead(t *testing.T) {
	h := newChatFlowWithCat(t)
	h.mustPost(chatAnn, "ch:alpha", "needle in alpha")
	h.mustPost(chatEve, "ch:beta", "needle in beta")
	h.private(chatAnn, "plans")
	require.Equal(t, http.StatusOK, h.invite(chatAnn, "ch:alpha/plans", "bob"))
	h.mustPost(chatAnn, "ch:alpha/plans", "needle in plans")
	h.mustPost(chatAnn, "dm:bob", "needle between ann and bob")

	everything := []string{"needle between ann and bob", "needle in plans", "needle in beta", "needle in alpha"}
	assert.Equal(t, everything, h.posts("", "q", "needle"), "the operator, who is in neither the private channel nor the direct messages")
	assert.Equal(t, []string{"needle between ann and bob", "needle in plans", "needle in alpha"}, h.posts(chatAnn, "q", "needle"))
	assert.Equal(t, []string{"needle between ann and bob", "needle in plans", "needle in alpha"}, h.posts(chatBob, "q", "needle"))
	assert.Equal(t, []string{"needle in alpha"}, h.posts(chatCat, "q", "needle"), "in the group, but not invited")
	assert.Equal(t, []string{"needle in beta"}, h.posts(chatEve, "q", "needle"), "not in the group")

	// What the operator is not in says so.
	along := []string{}
	for _, hit := range h.search("", "q", "needle", "messages", "1").Hits {
		along = append(along, hit.Channel.Along)
		assert.Empty(t, hit.Post.Body)
	}
	assert.Equal(t, []string{"direct", "private", "", ""}, along)

	// The id of a post, a channel or an author that is hidden is like one that is not there.
	secret := h.search("", "q", "plans", "messages", "1").Hits[0].Post.ID
	assert.Len(t, h.search("", "q", secret).Hits, 1, "an id finds its post without the search for messages")
	assert.Len(t, h.search(chatBob, "q", secret).Hits, 1)
	hidden := h.call(chatEve, http.MethodGet, "/v1/chat/search?messages=1&q="+secret, nil)
	none := h.call(chatEve, http.MethodGet, "/v1/chat/search?messages=1&q=po_00000000000000000000000000000000", nil)
	assert.Equal(t, none.Code, hidden.Code)
	assert.JSONEq(t, none.Body.String(), hidden.Body.String())
	assert.Empty(t, h.posts(chatEve, "from", "ann"))
	assert.Empty(t, h.posts(chatEve, "from", "nobody"))
	assert.Empty(t, h.posts(chatEve, "q", "needle", "before", secret), "nor does a page before a hidden post tell of it")
	assert.Equal(t, []string{"needle in beta", "needle in alpha"}, h.posts("", "q", "needle", "before", secret))
	assert.Equal(t, []string{"needle in alpha"}, h.posts(chatCat, "from", h.agentID(chatAnn)[:12]), "the beginning of an id")
	for _, address := range []string{"ch:alpha/plans", "ch:alpha/nothing"} {
		assert.Equal(t, http.StatusNotFound, h.call(chatCat, http.MethodGet, "/v1/chat/search?in="+address, nil).Code)
	}

	// Permissions: one with a scope, and one denied.
	grantScoped(t, h.f, chatEve, agentd.PermChatRead, map[string]any{"group": []string{"alpha"}})
	assert.Equal(t, []string{"needle in beta", "needle in alpha"}, h.posts(chatEve, "q", "needle"), "a private channel stays closed, and so do others' direct messages")
	require.NoError(t, db.SetAgentPermissionOverride(chatCat, agentd.PermChatRead, db.PermEffectDeny, "test"))
	assert.Empty(t, h.posts(chatCat, "q", "needle"))

	// Out of the group: what was there is gone, the direct messages stay.
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.RemoveAgentGroupMember(g.ID, chatBob))
	assert.NotContains(t, h.posts(chatBob, "q", "needle"), "needle in alpha")
	assert.Contains(t, h.posts(chatBob, "q", "needle"), "needle between ann and bob")
}

// Scenario: names are found without the messages, and an agent finds only those that
// `chat channels` and `agent ls` give it.
func TestChatSearch_Names(t *testing.T) {
	h := newChatFlowWithCat(t)
	h.private(chatAnn, "plans")
	h.create(chatAnn, "alpha", "ui-plans")
	h.mustPost(chatAnn, "ch:alpha/plans", "plans are not searched")
	h.mustPost(chatAnn, "dm:bob", "hello")
	ann, bob := h.agentID(chatAnn), h.agentID(chatBob)

	all := h.search("", "q", "plans")
	assert.Equal(t, []string{"ch:alpha/plans", "ch:alpha/ui-plans"}, all.names())
	assert.False(t, all.Messages)
	assert.Empty(t, all.Hits)
	assert.Equal(t, []string{"ch:alpha/ui-plans"}, h.search(chatCat, "q", "plans").names())
	assert.Empty(t, h.search(chatEve, "q", "plans").names())

	assert.Contains(t, h.search("", "q", "BOB").names(), "bob")
	assert.Len(t, h.search("", "q", "bob").Direct, 1, "the operator is not in it")
	assert.Equal(t, []string{"bob", "dm:" + bob}, h.search(chatAnn, "q", "bob").names())
	assert.Equal(t, []string{"bob"}, h.search(chatCat, "q", "bob").names(), "nothing about others' direct messages")
	assert.Empty(t, h.search(chatEve, "q", "bob").names())
	assert.Empty(t, h.search(chatEve, "q", bob).names(), "nor by the id")
	assert.Contains(t, h.search(chatCat, "q", ann[:12]).names(), "ann")

	// A retired one only the operator finds, by its name, marked.
	_, err := db.RetireAgent(chatAnn, "test", "")
	require.NoError(t, err)
	found := h.search("", "q", "ann").Agents
	require.Len(t, found, 1)
	assert.True(t, found[0].Retired)
	assert.Empty(t, h.search(chatCat, "q", "ann").Agents)
}

// Scenario: the command says what it did not do, and gives the next page.
func TestChatSearch_CLI(t *testing.T) {
	h := newChatFlow(t)
	for _, text := range []string{"release one", "release two", "release three"} {
		h.mustPost(chatAnn, "ch:alpha", text)
	}
	out, errs, rc := h.cli(chatBob, "search", "release")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Nothing found.")
	assert.Contains(t, out, "Messages were not searched: add --messages")

	out, errs, rc = h.cli(chatBob, "search", "release", "--messages", "--limit", "2")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "**release** three")
	assert.NotContains(t, out, "**release** one")
	assert.NotContains(t, out, "not searched")
	last := h.search(chatBob, "q", "two", "messages", "1").Hits[0].Post.ID
	assert.Contains(t, out, "Older: tclaude agent chat search release --messages --before "+last+" --limit 2")
	out, _, _ = h.cli(chatBob, "search", "release", "--messages", "--before", last)
	assert.Contains(t, out, "**release** one")
	assert.NotContains(t, out, "three")

	out, _, _ = h.cli(chatBob, "search", "rel", "-m")
	assert.Contains(t, out, "Words of up to 3 letters are searched whole.")
	out, _, _ = h.cli(chatBob, "search", "--from", "ann", "--since", "2020-01-01")
	assert.Contains(t, out, "release one", "a filter is for messages alone")
	out, _, _ = h.cli(chatBob, "search", "--from", "ann", "--until", "2020-01-01")
	assert.Contains(t, out, "Nothing found.")
	recent, _, rc := h.cli(chatBob, "search", "--from", "ann", "--since", "2h")
	require.Zero(t, rc)
	all, _, _ := h.cli(chatBob, "search", "--from", "ann", "--since", "2020-01-01")
	assert.Equal(t, all, recent)
	_, errs, rc = h.cli(chatBob, "search", "x", "--since", "yesterday")
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "--since: \"yesterday\" is no time")
	_, errs, rc = h.cli(chatBob, "search", "*", "--messages")
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "no word to search for")
}
