package chat_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// Scenario: the operator's list has what they are in. The rest comes only when
// they ask for it, and marks nothing.
func TestChatAlong_ListLeavesOutWhatTheOperatorIsNotIn(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.Private(flowtest.ChatAnn, "plans")
	h.MustPost(flowtest.ChatAnn, "ch:alpha/plans", "secret")
	h.MustPost(flowtest.ChatAnn, "dm:bob", "between us")
	h.Create(flowtest.ChatAnn, "alpha", "ui")
	h.MustPost(flowtest.ChatAnn, "ch:alpha/ui", "hello")

	list := h.Along("")
	assert.NotContains(t, list, "ch:alpha/plans")
	assert.NotContains(t, list, "between")
	assert.Contains(t, list, "ch:alpha/ui")
	list = h.Along("?along=1")
	assert.Equal(t, "private", list["ch:alpha/plans"])
	assert.Equal(t, "direct", list["between"])

	// Leaving, and joining again: nothing from the time away is new.
	require.Equal(t, http.StatusOK, h.Uninvite("", "ch:alpha/ui", "me"))
	assert.NotContains(t, h.Along(""), "ch:alpha/ui")
	assert.Equal(t, "left", h.Along("?along=1")["ch:alpha/ui"])
	h.MustPost(flowtest.ChatAnn, "ch:alpha/ui", "@operator are you there?")
	require.Equal(t, http.StatusOK, h.Invite("", "ch:alpha/ui", "me"))
	assert.Contains(t, h.Along(""), "ch:alpha/ui")
	assert.Empty(t, h.Unread("ch:alpha/ui"))

	// Writing in it does the same.
	require.Equal(t, http.StatusOK, h.Uninvite("", "ch:alpha/ui", "me"))
	h.MustPost("", "ch:alpha/ui", "here again")
	assert.Contains(t, h.Along(""), "ch:alpha/ui")

	// The other agents' doors stay as they are.
	assert.Equal(t, http.StatusBadRequest, h.Uninvite(flowtest.ChatAnn, "ch:alpha/plans", "operator"))
	assert.Equal(t, http.StatusBadRequest, h.Invite(flowtest.ChatAnn, "ch:alpha/ui", "operator"))
	assert.Equal(t, http.StatusNotFound, h.Invite(flowtest.ChatBob, "ch:alpha/plans", "operator"), "Bob is not in it")

	// An invitation to a private one: what comes from then on is new.
	require.Equal(t, http.StatusOK, h.Invite(flowtest.ChatAnn, "ch:alpha/plans", "operator"))
	assert.Contains(t, h.Along(""), "ch:alpha/plans")
	assert.Empty(t, h.Unread("ch:alpha/plans"))
	h.MustPost(flowtest.ChatAnn, "ch:alpha/plans", "welcome")
	assert.Equal(t, "1 0", h.Unread("ch:alpha/plans"))
	require.Equal(t, http.StatusOK, h.Uninvite("", "ch:alpha/plans", "me"))
	assert.Equal(t, "left", h.Along("?along=1")["ch:alpha/plans"])
}

// Scenario: a name does not reach the operator in a private channel that they are
// not in, and the sender is told so. A question does, and answering it puts them
// in the channel, where the rest reaches them too.
func TestChatAlong_ANameThatDoesNotReachIsSaid(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.Private(flowtest.ChatAnn, "plans")
	assert.Equal(t, []string{"@operator"}, h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha/plans", "body": "@operator it is down"}).Unresolved)

	asked := h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha/plans", "body": "@operator restart it?", "ask": "operator"})
	assert.Empty(t, asked.Unresolved, "the question reaches them")
	assert.Len(t, h.Waiting("", "?on=me"), 1)
	assert.NotContains(t, h.Along(""), "ch:alpha/plans")

	h.Send("", map[string]any{"thread": asked.ID, "body": "Which one?"})
	assert.Contains(t, h.Along(""), "ch:alpha/plans")
	assert.Empty(t, h.Send(flowtest.ChatAnn, map[string]any{"thread": asked.ID, "body": "@operator prod, ok?"}).Unresolved)
	assert.Equal(t, "1 1 threads 1", h.Unread("ch:alpha/plans"))
}

// Scenario: the dashboard asks for as many direct messages as it shows, and for the next page.
// Without a number they are all there.
func TestChatList_DirectMessagesInPages(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.F.HaveConvWithTitle(flowtest.ChatCat, "cat")
	h.F.HaveMember("alpha", flowtest.ChatCat)
	h.MustPost(flowtest.ChatAnn, "dm:bob", "one")
	h.MustPost(flowtest.ChatAnn, "dm:cat", "two")
	h.MustPost(flowtest.ChatBob, "dm:cat", "three")
	first := h.Listed("", "along=1&pairs=1&direct=10")
	assert.Equal(t, []string{"bob, cat"}, first.Of("direct", "direct"), "the newest post first")
	assert.Equal(t, map[string]int{"pairs": 3, "direct": 0}, first.Totals)
	at := first.Channels[len(first.Channels)-1].ID
	next := h.Listed("", "along=1&pairs=1&pairs_after="+at)
	assert.Equal(t, []string{"ann, cat"}, next.Of("direct", "direct"))
	assert.Len(t, next.Channels, 1, "and nothing else")
	assert.Equal(t, 3, next.Totals["pairs"])
	last := h.Listed("", "along=1&pairs=5&pairs_after="+next.Channels[0].ID)
	assert.Equal(t, []string{"ann, bob"}, last.Of("direct", "direct"))
	assert.Empty(t, h.Listed("", "along=1&pairs=5&pairs_after="+last.Channels[0].ID).Channels)
	assert.Equal(t, []string{"bob, cat", "ann, bob"}, h.Listed("", "along=1&pairs=1&open="+last.Channels[0].ID).Of("direct", "direct"), "what is open is there")
	assert.Len(t, h.Listed("", "along=1").Of("direct", "direct"), 3)
	assert.Empty(t, h.Listed("", "pairs=5").Of("direct", "direct"), "not without reading along")
	assert.Equal(t, http.StatusBadRequest, h.Call("", http.MethodGet, "/v1/chat/channels?along=1&pairs=many", nil).Code)

	// An agent has its own, whatever it asks for.
	for _, query := range []string{"along=1&pairs=5", "along=1&pairs=5&pairs_after=" + last.Channels[0].ID, "direct=0&pairs=0"} {
		assert.ElementsMatch(t, []string{"ann", "cat"}, h.Listed(flowtest.ChatBob, query).Of("", "direct"), query)
	}

	// The operator's own: the most recent, and those with something new or open.
	for _, name := range []string{"ann", "bob", "cat"} {
		h.MustPost("", "dm:"+name, "hello")
	}
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: new(true)}, Chat: &config.ChatConfig{DirectShown: new(int)}}))
	assert.Len(t, h.Listed("", "direct=1").Of("", "direct"), 3, "0 is all")
	one := 1
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: new(true)}, Chat: &config.ChatConfig{DirectShown: &one}}))
	mine := h.Listed("", "direct=1")
	assert.Equal(t, []string{"cat"}, mine.Of("", "direct"))
	assert.Equal(t, map[string]int{"direct": 3}, mine.Totals)
	assert.ElementsMatch(t, []string{"cat", "ann"}, h.Listed("", "direct=1&open=dm:"+flowtest.ChatAgentID(t, flowtest.ChatAnn)).Of("", "direct"))
	h.MustPost(flowtest.ChatAnn, "dm:operator", "new")
	h.MustPost("", "dm:cat", "again")
	assert.ElementsMatch(t, []string{"cat", "ann"}, h.Listed("", "direct=1").Of("", "direct"), "one with news is always there")
	assert.Len(t, h.Listed("", "").Of("", "direct"), 3)
}

// Scenario: archived channels by themselves, in pages, what was archived last first.
func TestChatList_ArchivedInPages(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	for _, name := range []string{"one", "two", "three"} {
		h.Create(flowtest.ChatAnn, "alpha", name)
		require.Equal(t, http.StatusOK, h.Edit(flowtest.ChatAnn, "ch:alpha/"+name, map[string]any{"archived": true}))
	}
	d, err := db.Open()
	require.NoError(t, err)
	for i, name := range []string{"one", "two", "three"} {
		_, err := d.Exec(`UPDATE chat_channels SET archived_at = archived_at + ? WHERE name = ?`, int64(i)*int64(time.Minute), name)
		require.NoError(t, err)
	}
	h.MustPost("", "dm:ann", "hello")
	all := h.Listed("", "along=1&archived=only")
	require.Len(t, all.Channels, 3)
	seen, after := []string{}, ""
	for range 2 {
		page := h.Listed("", "along=1&archived=only&archived_max=2&archived_after="+after)
		assert.Equal(t, 3, page.Totals["archived"])
		for _, c := range page.Channels {
			assert.True(t, c.ReadOnly)
			seen, after = append(seen, c.Name), c.ID
		}
	}
	assert.Equal(t, []string{"three", "two", "one"}, seen)
	some := h.Listed("", "along=1&archived=1&archived_max=1")
	assert.Contains(t, some.Of("", "direct"), "ann", "the others are there as before")
	assert.Equal(t, 3, some.Totals["archived"])
}
