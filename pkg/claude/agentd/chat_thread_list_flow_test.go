package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type chatThreadListPage struct {
	Threads []struct {
		Thread        string
		Replies       int
		Done          bool
		At            string
		UpdatedByName string                 `json:"updated_by_name"`
		WaitsFor      *struct{ Name string } `json:"waits_for"`
		Channel       struct{ Address, Along string }
		First         struct{ Body string }
		Last          *struct {
			ID, Body   string
			AuthorName string `json:"author_name"`
			DeletedAt  string `json:"deleted_at"`
		}
	}
	More bool
	Next string
}

func (h *chatFlow) threadList(conv, query string) chatThreadListPage {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/threads"+query, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out chatThreadListPage
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (p chatThreadListPage) firsts() []string {
	out := []string{}
	for _, t := range p.Threads {
		out = append(out, t.First.Body)
	}
	return out
}

// Scenario: open threads go by their last answer and done ones by when they were marked.
func TestChatThreadList_OpenAndDone(t *testing.T) {
	h := newChatFlow(t)
	a, b := h.say(chatAnn, "a"), h.say(chatAnn, "b")
	h.say(chatAnn, "nobody answered")
	h.send(chatBob, map[string]any{"thread": a.ID, "body": "to a"})
	h.send(chatBob, map[string]any{"thread": b.ID, "body": strings.Repeat("long ", 100)})
	q := h.send(chatAnn, map[string]any{"channel": "ch:alpha", "body": "Which one?", "ask": "operator"})
	open := h.threadList(chatAnn, "")
	require.Equal(t, []string{"Which one?", "b", "a"}, open.firsts(), "a question is a thread, other posts without an answer are not")
	assert.Nil(t, open.Threads[0].Last)
	assert.Equal(t, "operator", open.Threads[0].WaitsFor.Name)
	assert.Len(t, []rune(open.Threads[1].Last.Body), 201)
	assert.Equal(t, "bob", open.Threads[1].Last.AuthorName)
	assert.Equal(t, 1, open.Threads[2].Replies)
	assert.Empty(t, h.threadList(chatAnn, "?state=done").Threads)

	again := h.send(chatAnn, map[string]any{"thread": a.ID, "body": "more"})
	assert.Equal(t, []string{"a", "Which one?", "b"}, h.threadList("", "").firsts())
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+again.ID, nil).Code)
	assert.NotEmpty(t, h.threadList("", "").Threads[0].Last.DeletedAt)

	mark := func(id string, done bool) {
		t.Helper()
		require.Equal(t, http.StatusOK, h.call(chatBob, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": id, "done": done}).Code)
	}
	mark(b.ID, true)
	mark(a.ID, true)
	h.send(chatAnn, map[string]any{"thread": b.ID, "body": "one more word"})
	done := h.threadList("", "?state=done")
	assert.Equal(t, []string{"a", "b"}, done.firsts(), "an answer does not move a done one")
	assert.Equal(t, "bob", done.Threads[0].UpdatedByName)
	assert.True(t, done.Threads[0].Done)
	assert.Equal(t, "one more word", done.Threads[1].Last.Body)
	h.send(chatBob, map[string]any{"thread": q.ID, "body": "newer than the last in a"})
	mark(a.ID, false)
	assert.Equal(t, []string{"Which one?", "a"}, h.threadList("", "").firsts(), "open again, it goes by its last answer and not by when it was opened")
}

// Scenario: the pages have each thread once, also when an answer comes between them.
func TestChatThreadList_Pages(t *testing.T) {
	h := newChatFlow(t)
	var ids, want []string
	for i := range 7 {
		p := h.say(chatAnn, fmt.Sprint(i))
		h.send(chatBob, map[string]any{"thread": p.ID, "body": "x"})
		ids, want = append(ids, p.ID), append([]string{fmt.Sprint(i)}, want...)
	}
	var got []string
	query := "?limit=3"
	for pages := 0; ; pages++ {
		require.Less(t, pages, 5)
		page := h.threadList(chatAnn, query)
		got = append(got, page.firsts()...)
		if !page.More {
			assert.Empty(t, page.Next)
			break
		}
		// One that was shown already moves to the top.
		h.send(chatBob, map[string]any{"thread": ids[6], "body": "y"})
		query = "?limit=3&before=" + page.Next
	}
	assert.Equal(t, want, got)
	for _, bad := range []string{"?state=closed", "?limit=0", "?limit=101", "?before=po_1", "?before=9999999999999999999.po_1"} {
		assert.Equal(t, http.StatusBadRequest, h.call(chatAnn, http.MethodGet, "/v1/chat/threads"+bad, nil).Code, bad)
	}
}

// Scenario: an agent sees threads only where it can read, and the operator what they
// only read along when they ask for it.
func TestChatThreadList_WhoSeesWhat(t *testing.T) {
	h := newChatFlow(t)
	p := h.say(chatAnn, "for alpha")
	h.send(chatBob, map[string]any{"thread": p.ID, "body": "x"})
	d := h.send(chatAnn, map[string]any{"channel": "dm:bob", "body": "for bob"})
	h.send(chatBob, map[string]any{"thread": d.ID, "body": "x"})
	assert.Equal(t, []string{"for bob", "for alpha"}, h.threadList(chatBob, "").firsts())
	assert.Empty(t, h.threadList(chatEve, "").Threads)
	assert.Equal(t, http.StatusNotFound, h.call(chatEve, http.MethodGet, "/v1/chat/threads?channel=ch:alpha/main", nil).Code)
	assert.Equal(t, []string{"for alpha"}, h.threadList(chatBob, "?channel=ch:alpha").firsts())
	assert.Equal(t, []string{"for alpha"}, h.threadList("", "").firsts())
	along := h.threadList("", "?along=1")
	require.Equal(t, []string{"for bob", "for alpha"}, along.firsts())
	assert.Equal(t, "direct", along.Threads[0].Channel.Along)
	assert.Equal(t, []string{"for alpha"}, h.threadList(chatAnn, "?along=1&channel=ch:alpha").firsts())

	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+
		h.send(chatAnn, map[string]any{"channel": "ch:alpha", "body": "Never mind?", "ask": "bob"}).ID, nil).Code)
	assert.Equal(t, []string{"for alpha"}, h.threadList("", "").firsts(), "a deleted question that nobody answered is not listed")
}

func TestChatThreadList_CLI(t *testing.T) {
	h := newChatFlow(t)
	out, errs, rc := h.cli(chatAnn, "threads")
	require.Zero(t, rc, errs)
	assert.Equal(t, "No threads.\n", out)
	for _, text := range []string{"one", "two"} {
		p := h.say(chatAnn, text)
		h.send(chatBob, map[string]any{"thread": p.ID, "body": "answer to " + text})
	}
	out, errs, rc = h.cli(chatAnn, "threads", "--in", "ch:alpha", "-n", "1")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "  ch:alpha/main  1 reply\n  ann: two\n  last: bob: answer to two\n")
	next := regexp.MustCompile(`More: tclaude agent chat (threads --in ch:alpha -n 1 --before \S+)\n`).FindStringSubmatch(out)
	require.NotNil(t, next, out)
	out, errs, rc = h.cli(chatAnn, strings.Fields(next[1])...)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "  ann: one\n")
	assert.NotContains(t, out, "More: ")
	id := regexp.MustCompile(`po_\w+`).FindString(out)
	_, _, rc = h.cli(chatBob, "done", id)
	require.Zero(t, rc)
	out, _, _ = h.cli(chatAnn, "threads", "--done")
	assert.Contains(t, out, "  1 reply  done, marked by bob\n  ann: one\n")
}
