package agentd_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// along gives, by address, how the operator reads each channel of their list
// along; "" is one that they are in.
func (h *chatFlow) along(query string) map[string]string {
	h.t.Helper()
	rec := h.call("", http.MethodGet, "/v1/chat/channels"+query, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Channels []struct {
			Address, Kind, Along string
			Unread               *struct{ Posts int }
		}
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	list := map[string]string{}
	for _, c := range out.Channels {
		if c.Along != "" {
			assert.Nil(h.t, c.Unread, "%s is read along and never marks anything", c.Address)
		}
		if c.Along == "direct" {
			c.Address = "between"
		}
		list[c.Address] = c.Along
	}
	return list
}

// Scenario: the operator's list has what they are in. The rest comes only when
// they ask for it, and marks nothing.
func TestChatAlong_ListLeavesOutWhatTheOperatorIsNotIn(t *testing.T) {
	h := newChatFlow(t)
	h.private(chatAnn, "plans")
	h.mustPost(chatAnn, "ch:alpha/plans", "secret")
	h.mustPost(chatAnn, "dm:bob", "between us")
	h.create(chatAnn, "alpha", "ui")
	h.mustPost(chatAnn, "ch:alpha/ui", "hello")

	list := h.along("")
	assert.NotContains(t, list, "ch:alpha/plans")
	assert.NotContains(t, list, "between")
	assert.Contains(t, list, "ch:alpha/ui")
	list = h.along("?along=1")
	assert.Equal(t, "private", list["ch:alpha/plans"])
	assert.Equal(t, "direct", list["between"])

	// Leaving, and joining again: nothing from the time away is new.
	require.Equal(t, http.StatusOK, h.uninvite("", "ch:alpha/ui", "me"))
	assert.NotContains(t, h.along(""), "ch:alpha/ui")
	assert.Equal(t, "left", h.along("?along=1")["ch:alpha/ui"])
	h.mustPost(chatAnn, "ch:alpha/ui", "@operator are you there?")
	require.Equal(t, http.StatusOK, h.invite("", "ch:alpha/ui", "me"))
	assert.Contains(t, h.along(""), "ch:alpha/ui")
	assert.Empty(t, h.unread("ch:alpha/ui"))

	// Writing in it does the same.
	require.Equal(t, http.StatusOK, h.uninvite("", "ch:alpha/ui", "me"))
	h.mustPost("", "ch:alpha/ui", "here again")
	assert.Contains(t, h.along(""), "ch:alpha/ui")

	// The other agents' doors stay as they are.
	assert.Equal(t, http.StatusBadRequest, h.uninvite(chatAnn, "ch:alpha/plans", "operator"))
	assert.Equal(t, http.StatusBadRequest, h.invite(chatAnn, "ch:alpha/ui", "operator"))
	assert.Equal(t, http.StatusNotFound, h.invite(chatBob, "ch:alpha/plans", "operator"), "Bob is not in it")

	// An invitation to a private one: what comes from then on is new.
	require.Equal(t, http.StatusOK, h.invite(chatAnn, "ch:alpha/plans", "operator"))
	assert.Contains(t, h.along(""), "ch:alpha/plans")
	assert.Empty(t, h.unread("ch:alpha/plans"))
	h.mustPost(chatAnn, "ch:alpha/plans", "welcome")
	assert.Equal(t, "1 0", h.unread("ch:alpha/plans"))
	require.Equal(t, http.StatusOK, h.uninvite("", "ch:alpha/plans", "me"))
	assert.Equal(t, "left", h.along("?along=1")["ch:alpha/plans"])
}

// Scenario: a name does not reach the operator in a private channel that they are
// not in, and the sender is told so. A question does, and answering it puts them
// in the channel, where the rest reaches them too.
func TestChatAlong_ANameThatDoesNotReachIsSaid(t *testing.T) {
	h := newChatFlow(t)
	h.private(chatAnn, "plans")
	assert.Equal(t, []string{"@operator"}, h.send(chatAnn, map[string]any{"channel": "ch:alpha/plans", "body": "@operator it is down"}).Unresolved)

	asked := h.send(chatAnn, map[string]any{"channel": "ch:alpha/plans", "body": "@operator restart it?", "ask": "operator"})
	assert.Empty(t, asked.Unresolved, "the question reaches them")
	assert.Len(t, h.waiting("", "?on=me"), 1)
	assert.NotContains(t, h.along(""), "ch:alpha/plans")

	h.send("", map[string]any{"thread": asked.ID, "body": "Which one?"})
	assert.Contains(t, h.along(""), "ch:alpha/plans")
	assert.Empty(t, h.send(chatAnn, map[string]any{"thread": asked.ID, "body": "@operator prod, ok?"}).Unresolved)
	assert.Equal(t, "1 1 threads 1", h.unread("ch:alpha/plans"))
}

// chatListed is a list of channels with how many there are of what grows.
type chatListed struct {
	Channels []struct {
		ID, Name, Kind, Along string
		ReadOnly              bool `json:"read_only"`
	}
	Totals map[string]int
}

// of gives the names, that of a direct message with its two members in alphabetical order: they
// were added at the same moment, and then their random ids say who comes first.
func (l chatListed) of(along, kind string) (names []string) {
	for _, c := range l.Channels {
		if c.Along == along && c.Kind == kind {
			members := strings.Split(c.Name, ", ")
			slices.Sort(members)
			names = append(names, strings.Join(members, ", "))
		}
	}
	return names
}

func (h *chatFlow) listed(conv, query string) (out chatListed) {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/channels?"+query, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// Scenario: the dashboard asks for as many direct messages as it shows, and for the next page.
// Without a number they are all there.
func TestChatList_DirectMessagesInPages(t *testing.T) {
	h := newChatFlow(t)
	h.f.HaveConvWithTitle(chatCat, "cat")
	h.f.HaveMember("alpha", chatCat)
	h.mustPost(chatAnn, "dm:bob", "one")
	h.mustPost(chatAnn, "dm:cat", "two")
	h.mustPost(chatBob, "dm:cat", "three")
	first := h.listed("", "along=1&pairs=1&direct=10")
	assert.Equal(t, []string{"bob, cat"}, first.of("direct", "direct"), "the newest post first")
	assert.Equal(t, map[string]int{"pairs": 3, "direct": 0}, first.Totals)
	at := first.Channels[len(first.Channels)-1].ID
	next := h.listed("", "along=1&pairs=1&pairs_after="+at)
	assert.Equal(t, []string{"ann, cat"}, next.of("direct", "direct"))
	assert.Len(t, next.Channels, 1, "and nothing else")
	assert.Equal(t, 3, next.Totals["pairs"])
	last := h.listed("", "along=1&pairs=5&pairs_after="+next.Channels[0].ID)
	assert.Equal(t, []string{"ann, bob"}, last.of("direct", "direct"))
	assert.Empty(t, h.listed("", "along=1&pairs=5&pairs_after="+last.Channels[0].ID).Channels)
	assert.Equal(t, []string{"bob, cat", "ann, bob"}, h.listed("", "along=1&pairs=1&open="+last.Channels[0].ID).of("direct", "direct"), "what is open is there")
	assert.Len(t, h.listed("", "along=1").of("direct", "direct"), 3)
	assert.Empty(t, h.listed("", "pairs=5").of("direct", "direct"), "not without reading along")
	assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodGet, "/v1/chat/channels?along=1&pairs=many", nil).Code)

	// An agent has its own, whatever it asks for.
	for _, query := range []string{"along=1&pairs=5", "along=1&pairs=5&pairs_after=" + last.Channels[0].ID, "direct=0&pairs=0"} {
		assert.ElementsMatch(t, []string{"ann", "cat"}, h.listed(chatBob, query).of("", "direct"), query)
	}

	// The operator's own: the most recent, and those with something new or open.
	for _, name := range []string{"ann", "bob", "cat"} {
		h.mustPost("", "dm:"+name, "hello")
	}
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: true}, Chat: &config.ChatConfig{DirectShown: new(int)}}))
	assert.Len(t, h.listed("", "direct=1").of("", "direct"), 3, "0 is all")
	one := 1
	require.NoError(t, config.Save(&config.Config{Features: &config.FeaturesConfig{Chat: true}, Chat: &config.ChatConfig{DirectShown: &one}}))
	mine := h.listed("", "direct=1")
	assert.Equal(t, []string{"cat"}, mine.of("", "direct"))
	assert.Equal(t, map[string]int{"direct": 3}, mine.Totals)
	assert.ElementsMatch(t, []string{"cat", "ann"}, h.listed("", "direct=1&open=dm:"+chatAgentID(t, chatAnn)).of("", "direct"))
	h.mustPost(chatAnn, "dm:operator", "new")
	h.mustPost("", "dm:cat", "again")
	assert.ElementsMatch(t, []string{"cat", "ann"}, h.listed("", "direct=1").of("", "direct"), "one with news is always there")
	assert.Len(t, h.listed("", "").of("", "direct"), 3)
}

// Scenario: archived channels by themselves, in pages, what was archived last first.
func TestChatList_ArchivedInPages(t *testing.T) {
	h := newChatFlow(t)
	for _, name := range []string{"one", "two", "three"} {
		h.create(chatAnn, "alpha", name)
		require.Equal(t, http.StatusOK, h.edit(chatAnn, "ch:alpha/"+name, map[string]any{"archived": true}))
	}
	d, err := db.Open()
	require.NoError(t, err)
	for i, name := range []string{"one", "two", "three"} {
		_, err := d.Exec(`UPDATE chat_channels SET archived_at = archived_at + ? WHERE name = ?`, int64(i)*int64(time.Minute), name)
		require.NoError(t, err)
	}
	h.mustPost("", "dm:ann", "hello")
	all := h.listed("", "along=1&archived=only")
	require.Len(t, all.Channels, 3)
	seen, after := []string{}, ""
	for range 2 {
		page := h.listed("", "along=1&archived=only&archived_max=2&archived_after="+after)
		assert.Equal(t, 3, page.Totals["archived"])
		for _, c := range page.Channels {
			assert.True(t, c.ReadOnly)
			seen, after = append(seen, c.Name), c.ID
		}
	}
	assert.Equal(t, []string{"three", "two", "one"}, seen)
	some := h.listed("", "along=1&archived=1&archived_max=1")
	assert.Contains(t, some.of("", "direct"), "ann", "the others are there as before")
	assert.Equal(t, 3, some.Totals["archived"])
}
