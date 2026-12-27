package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

type chatFilteredPage struct {
	Posts []struct {
		ID, Body string
		Seq      int64
		Found    *struct {
			Post  string
			Piece []struct {
				Text  string
				Match bool
			}
		}
	}
	Filter struct {
		Matched, Total int
		HiddenNew      int   `json:"hidden_new"`
		HiddenNewFrom  int64 `json:"hidden_new_from"`
		Whole          bool
	}
	Gone             []string
	Older, Newer     bool
	NextChangedAfter int64 `json:"next_changed_after"`
}

func (p chatFilteredPage) texts() []string {
	out := []string{}
	for _, x := range p.Posts {
		text := x.Body
		if x.Found != nil {
			text += " <- "
			for _, piece := range x.Found.Piece {
				if piece.Match {
					text += "[" + piece.Text + "]"
				} else {
					text += piece.Text
				}
			}
		}
		out = append(out, text)
	}
	return out
}

func (h *chatFlow) filtered(conv, channel string, q url.Values) (page chatFilteredPage) {
	h.t.Helper()
	q.Set("channel", channel)
	rec := h.call(conv, http.MethodGet, "/v1/chat/history?"+q.Encode(), nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &page))
	return page
}

func (h *chatFlow) setPostTime(id, at string) {
	h.t.Helper()
	d, err := db.Open()
	require.NoError(h.t, err)
	_, err = d.Exec(`UPDATE chat_posts SET created_at = CAST(strftime('%s', ?) AS INTEGER) * 1000000000 WHERE id = ?`, at, id)
	require.NoError(h.t, err)
}

// Scenario: the operator looks for something in a channel. Each filter alone, all about one
// post, and a post that is there because of an answer says which.
func TestChatFilter_WhatFits(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	button := h.say(chatAnn, "The button is blue")
	h.send(chatBob, map[string]any{"thread": button.ID, "body": "make it green"})
	colour := h.say(chatBob, "Which colour?")
	h.send(chatAnn, map[string]any{"thread": colour.ID, "body": "a green button"})
	h.send(chatAnn, map[string]any{"thread": colour.ID, "body": "or a red button", "done": true})
	ask := h.send(chatAnn, map[string]any{"channel": main, "body": "Ready?", "ask": "operator"})
	gone := h.say(chatAnn, "a button to forget")
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+gone.ID, nil).Code)

	get := func(q url.Values) []string {
		t.Helper()
		page := h.filtered("", main, q)
		assert.Equal(t, 3, page.Filter.Total, "a deleted post without answers is none")
		assert.Equal(t, len(page.Posts), page.Filter.Matched)
		return page.texts()
	}
	assert.Equal(t, []string{"The button is blue", "Which colour? <- or a red [button]"}, get(url.Values{"q": {"button"}}), "the newest answer")
	assert.Equal(t, []string{"Which colour? <- a [green] [button]"}, get(url.Values{"q": {"green button"}}), "all the words in one post")
	assert.Equal(t, []string{"The button is blue <- make it [green]"}, get(url.Values{"q": {"green"}, "by": {"bob"}}), "that one wrote")
	assert.Empty(t, get(url.Values{"q": {"blue"}, "by": {"bob"}}))
	assert.Empty(t, get(url.Values{"by": {"nobody"}}))
	assert.Equal(t, []string{"The button is blue", "Ready?"}, get(url.Values{"open": {"1"}}))
	assert.Equal(t, []string{"The button is blue"}, get(url.Values{"open": {"1"}, "q": {"button"}}))
	assert.Equal(t, []string{"Ready?"}, get(url.Values{"for_me": {"1"}}))
	assert.Equal(t, []string{"Which colour?", "Ready?"}, get(url.Values{"for_me": {"1"}, "new_after": {seqOf(t, colour.ID)}}), "either")
	assert.True(t, h.filtered("", main, url.Values{"q": {"re"}}).Filter.Whole)

	h.setPostTime(button.ID, "2026-03-01T12:00:00Z")
	assert.Empty(t, get(url.Values{"from_time": {"2026-03-01T00:00:00Z"}, "to_time": {"2026-03-01T12:00:00Z"}}))
	assert.Equal(t, []string{"The button is blue"}, get(url.Values{"from_time": {"2026-03-01T00:00:00Z"}, "to_time": {"2026-03-02T00:00:00Z"}}))

	for _, bad := range []url.Values{{"q": {"x"}, "unread": {"1"}}, {"q": {"x"}, "notices": {"only"}}, {"open": {"maybe"}}, {"new_after": {"x"}}, {"from_time": {"today"}}} {
		bad.Set("channel", main)
		assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodGet, "/v1/chat/history?"+bad.Encode(), nil).Code, bad)
	}
	assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodGet, "/v1/chat/threads?post="+ask.ID+"&q=x", nil).Code)
}

func seqOf(t *testing.T, post string) string {
	t.Helper()
	p, err := db.GetChatPost(post)
	require.NoError(t, err)
	return strconv.FormatInt(p.Seq, 10)
}

// Scenario: threads that were done long ago are left out. It counts from when each was marked, and
// what is open always shows.
func TestChatFilter_DoneSince(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	now := time.Now()
	daysAgo := func(n int) time.Time { return now.AddDate(0, 0, -n) }
	mark := func(id string, done bool) {
		t.Helper()
		_, err := db.SetChatThreadDone(id, db.ChatOperator, done)
		require.NoError(t, err)
	}
	markedAt := func(id string, at time.Time) {
		t.Helper()
		d, err := db.Open()
		require.NoError(t, err)
		_, err = d.Exec(`UPDATE chat_threads SET updated_at = ? WHERE root_id = ?`, at.UnixNano(), id)
		require.NoError(t, err)
	}
	thread := func(text string, days int) string {
		t.Helper()
		id := h.say(chatAnn, text).ID
		mark(id, true)
		markedAt(id, daysAgo(days))
		return id
	}
	h.setPostTime(h.say(chatAnn, "old and open").ID, "2020-03-01T12:00:00Z")
	thread("done 6 days ago", 6)
	thread("done 8 days ago", 8)
	h.send(chatBob, map[string]any{"thread": thread("answered since", 8), "body": "thanks"})
	mark(thread("open again", 8), false)
	again := thread("done again", 8)
	mark(again, false)
	mark(again, true)

	week := daysAgo(7).UTC().Format(time.RFC3339Nano)
	get := func(q url.Values) []string {
		t.Helper()
		page := h.filtered("", main, q)
		assert.Equal(t, 6, page.Filter.Total)
		return page.texts()
	}
	assert.Equal(t, []string{"old and open", "done 6 days ago", "open again", "done again"}, get(url.Values{"done_since": {week}}))
	assert.Equal(t, []string{"old and open", "open again"}, get(url.Values{"done_since": {week}, "open": {"1"}}), "nothing that is done")
	assert.Equal(t, []string{"done 6 days ago", "open again", "done again"}, get(url.Values{"done_since": {week}, "from_time": {week}}), "each does its own")
	assert.Equal(t, []string{"done 6 days ago"}, get(url.Values{"done_since": {week}, "q": {"6"}}))
	for _, bad := range []string{"7", "last week", "1000d"} {
		assert.Equal(t, http.StatusBadRequest, h.call("", http.MethodGet, "/v1/chat/history?"+url.Values{"channel": {main}, "done_since": {bad}}.Encode(), nil).Code, bad)
	}
}

// Scenario: pages of what fits, and what changes while the filter is on.
func TestChatFilter_PagesAndChanges(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	var posts []string
	for i := range 9 {
		text := "tea " + strconv.Itoa(i)
		if i%2 == 1 {
			text = "coffee " + strconv.Itoa(i)
		}
		posts = append(posts, h.say(chatAnn, text).ID)
	}
	tea := func(more url.Values) chatFilteredPage {
		more.Set("q", "tea")
		return h.filtered("", main, more)
	}
	last := tea(url.Values{"limit": {"2"}})
	assert.Equal(t, []string{"tea 6", "tea 8"}, last.texts())
	assert.Equal(t, []any{5, 9, true, false}, []any{last.Filter.Matched, last.Filter.Total, last.Older, last.Newer})
	before := tea(url.Values{"limit": {"2"}, "before": {strconv.FormatInt(last.Posts[0].Seq, 10)}})
	assert.Equal(t, []string{"tea 2", "tea 4"}, before.texts())
	assert.True(t, before.Newer)
	assert.Equal(t, []string{"tea 6", "tea 8"}, tea(url.Values{"after": {strconv.FormatInt(before.Posts[1].Seq, 10)}}).texts())
	assert.Equal(t, []string{"tea 2", "tea 4"}, tea(url.Values{"limit": {"2"}, "around": {posts[3]}}).texts(), "around one that does not fit")

	version := func() string {
		c, err := db.GetChatChannel(func() string { p, err := db.GetChatPost(posts[0]); require.NoError(t, err); return p.ChannelID }())
		require.NoError(t, err)
		return strconv.FormatInt(c.Version, 10)
	}
	since := version()
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": posts[0], "body": "water"}).Code)
	h.send(chatBob, map[string]any{"thread": posts[1], "body": "no, tea"})
	h.say(chatAnn, "milk")
	page := tea(url.Values{"changed_after": {since}})
	assert.Equal(t, []string{"coffee 1 <- no, [tea]"}, page.texts())
	assert.Len(t, page.Gone, 2, "the edited one, and the new one that does not fit")
	assert.Contains(t, page.Gone, posts[0])
	assert.Equal(t, version(), strconv.FormatInt(page.NextChangedAfter, 10))

	// An answer is edited so that it fits, and deleted.
	since = version()
	answer := h.send(chatBob, map[string]any{"thread": posts[3], "body": "well"})
	require.Equal(t, http.StatusOK, h.call(chatBob, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": answer.ID, "body": "well, tea"}).Code)
	assert.Equal(t, []string{"coffee 3 <- well, [tea]"}, tea(url.Values{"changed_after": {since}}).texts())
	since = version()
	require.Equal(t, http.StatusOK, h.call(chatBob, http.MethodDelete, "/v1/chat/posts?post="+answer.ID, nil).Code)
	assert.Equal(t, []string{posts[3]}, tea(url.Values{"changed_after": {since}}).Gone)
}

// Scenario: new posts that do not fit are told, and stay unread.
func TestChatFilter_HiddenNewStaysUnread(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	h.say(chatAnn, "tea")
	h.read(map[string]any{"channel": main})
	h.say(chatAnn, "tea again")
	hidden := h.say(chatAnn, "coffee")
	h.say(chatAnn, "more coffee")
	from, err := strconv.ParseInt(seqOf(t, hidden.ID), 10, 64)
	require.NoError(t, err)
	h.send("", map[string]any{"channel": main, "body": "my own coffee", "read_to": from - 1})
	page := h.filtered("", main, url.Values{"q": {"tea"}})
	assert.Equal(t, 2, page.Filter.HiddenNew)
	assert.Equal(t, seqOf(t, hidden.ID), strconv.FormatInt(page.Filter.HiddenNewFrom, 10))
	assert.Zero(t, h.filtered("", main, url.Values{"open": {"1"}}).Filter.HiddenNew)
	h.send(chatBob, map[string]any{"thread": hidden.ID, "body": "with milk"})
	assert.Equal(t, 3, h.filtered("", main, url.Values{"q": {"tea"}}).Filter.HiddenNew, "an answer in a hidden thread")
	h.read(map[string]any{"thread": hidden.ID})
	assert.Equal(t, 1, h.filtered("", main, url.Values{"q": {"tea"}}).Filter.HiddenNew, "the thread was read, with the post above it")

	// A filtered page leaves the channel unread for an agent.
	out, errs, rc := h.cli(chatBob, "history", main, "--grep", "tea", "--open", "-n", "1")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "2 of 5 posts fit")
	assert.Contains(t, out, "--grep tea --open")
	out, errs, rc = h.cli(chatBob, "history", main, "--unread")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "coffee")
}

// Scenario: in a direct message, only files, and with the command.
func TestChatFilter_FilesInADirectMessage(t *testing.T) {
	h := newChatFileFlow(t)
	first := h.send(chatAnn, map[string]any{"channel": "dm:bob", "body": "how does it look?"})
	h.sentFiles(h.postFiles(chatBob, map[string]any{"thread": first.ID, "body": "so"}, chatTestFile{"a.png", "picture"}))
	h.send(chatAnn, map[string]any{"channel": "dm:bob", "body": "thanks"})
	out, errs, rc := h.cli(chatAnn, "history", "dm:bob", "--files", "--since", "1h")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "1 of 2 posts fit")
	assert.Contains(t, out, "how does it look?")
	assert.Contains(t, out, "in the thread, #")
	assert.False(t, strings.Contains(out, "thanks"))
	_, errs, rc = h.cli(chatAnn, "history", "dm:bob", "--files", "--unread")
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "leave out")
}
