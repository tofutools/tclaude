package chat_test

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: open threads go by their last answer and done ones by when they were marked.
func TestChatThreadList_OpenAndDone(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	a, b := h.Say(flowtest.ChatAnn, "a"), h.Say(flowtest.ChatAnn, "b")
	h.Say(flowtest.ChatAnn, "nobody answered")
	h.Send(flowtest.ChatBob, map[string]any{"thread": a.ID, "body": "to a"})
	h.Send(flowtest.ChatBob, map[string]any{"thread": b.ID, "body": strings.Repeat("long ", 100)})
	q := h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha", "body": "Which one?", "ask": "operator"})
	open := h.ThreadList(flowtest.ChatAnn, "")
	require.Equal(t, []string{"Which one?", "b", "a"}, open.Firsts(), "a question is a thread, other posts without an answer are not")
	assert.Nil(t, open.Threads[0].Last)
	assert.Equal(t, "operator", open.Threads[0].WaitsFor.Name)
	assert.Len(t, []rune(open.Threads[1].Last.Body), 201)
	assert.Equal(t, "bob", open.Threads[1].Last.AuthorName)
	assert.Equal(t, 1, open.Threads[2].Replies)
	assert.Empty(t, h.ThreadList(flowtest.ChatAnn, "?state=done").Threads)

	again := h.Send(flowtest.ChatAnn, map[string]any{"thread": a.ID, "body": "more"})
	assert.Equal(t, []string{"a", "Which one?", "b"}, h.ThreadList("", "").Firsts())
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+again.ID, nil).Code)
	assert.NotEmpty(t, h.ThreadList("", "").Threads[0].Last.DeletedAt)

	mark := func(id string, done bool) {
		t.Helper()
		require.Equal(t, http.StatusOK, h.Call(flowtest.ChatBob, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": id, "done": done}).Code)
	}
	mark(b.ID, true)
	mark(a.ID, true)
	h.Send(flowtest.ChatAnn, map[string]any{"thread": b.ID, "body": "one more word"})
	done := h.ThreadList("", "?state=done")
	assert.Equal(t, []string{"a", "b"}, done.Firsts(), "an answer does not move a done one")
	assert.Equal(t, "bob", done.Threads[0].UpdatedByName)
	assert.True(t, done.Threads[0].Done)
	assert.Equal(t, "one more word", done.Threads[1].Last.Body)
	h.Send(flowtest.ChatBob, map[string]any{"thread": q.ID, "body": "newer than the last in a"})
	mark(a.ID, false)
	assert.Equal(t, []string{"Which one?", "a"}, h.ThreadList("", "").Firsts(), "open again, it goes by its last answer and not by when it was opened")
}

// Scenario: the pages have each thread once, also when an answer comes between them.
func TestChatThreadList_Pages(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	var ids, want []string
	for i := range 7 {
		p := h.Say(flowtest.ChatAnn, fmt.Sprint(i))
		h.Send(flowtest.ChatBob, map[string]any{"thread": p.ID, "body": "x"})
		ids, want = append(ids, p.ID), append([]string{fmt.Sprint(i)}, want...)
	}
	var got []string
	query := "?limit=3"
	for pages := 0; ; pages++ {
		require.Less(t, pages, 5)
		page := h.ThreadList(flowtest.ChatAnn, query)
		got = append(got, page.Firsts()...)
		if !page.More {
			assert.Empty(t, page.Next)
			break
		}
		// One that was shown already moves to the top.
		h.Send(flowtest.ChatBob, map[string]any{"thread": ids[6], "body": "y"})
		query = "?limit=3&before=" + page.Next
	}
	assert.Equal(t, want, got)
	for _, bad := range []string{"?state=closed", "?limit=0", "?limit=101", "?before=po_1", "?before=9999999999999999999.po_1"} {
		assert.Equal(t, http.StatusBadRequest, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/threads"+bad, nil).Code, bad)
	}
}

// Scenario: an agent sees threads only where it can read, and the operator what they
// only read along when they ask for it.
func TestChatThreadList_WhoSeesWhat(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	p := h.Say(flowtest.ChatAnn, "for alpha")
	h.Send(flowtest.ChatBob, map[string]any{"thread": p.ID, "body": "x"})
	d := h.Send(flowtest.ChatAnn, map[string]any{"channel": "dm:bob", "body": "for bob"})
	h.Send(flowtest.ChatBob, map[string]any{"thread": d.ID, "body": "x"})
	assert.Equal(t, []string{"for bob", "for alpha"}, h.ThreadList(flowtest.ChatBob, "").Firsts())
	assert.Empty(t, h.ThreadList(flowtest.ChatEve, "").Threads)
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatEve, http.MethodGet, "/v1/chat/threads?channel=ch:alpha/main", nil).Code)
	assert.Equal(t, []string{"for alpha"}, h.ThreadList(flowtest.ChatBob, "?channel=ch:alpha").Firsts())
	assert.Equal(t, []string{"for alpha"}, h.ThreadList("", "").Firsts())
	along := h.ThreadList("", "?along=1")
	require.Equal(t, []string{"for bob", "for alpha"}, along.Firsts())
	assert.Equal(t, "direct", along.Threads[0].Channel.Along)
	assert.Equal(t, []string{"for alpha"}, h.ThreadList(flowtest.ChatAnn, "?along=1&channel=ch:alpha").Firsts())

	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+
		h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha", "body": "Never mind?", "ask": "bob"}).ID, nil).Code)
	assert.Equal(t, []string{"for alpha"}, h.ThreadList("", "").Firsts(), "a deleted question that nobody answered is not listed")
}

func TestChatThreadList_CLI(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	out, errs, rc := h.Cli(flowtest.ChatAnn, "threads")
	require.Zero(t, rc, errs)
	assert.Equal(t, "No threads.\n", out)
	for _, text := range []string{"one", "two"} {
		p := h.Say(flowtest.ChatAnn, text)
		h.Send(flowtest.ChatBob, map[string]any{"thread": p.ID, "body": "answer to " + text})
	}
	out, errs, rc = h.Cli(flowtest.ChatAnn, "threads", "--in", "ch:alpha", "-n", "1")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "  ch:alpha/main  1 reply\n  ann: two\n  last: bob: answer to two\n")
	next := regexp.MustCompile(`More: tclaude agent chat (threads --in ch:alpha -n 1 --before \S+)\n`).FindStringSubmatch(out)
	require.NotNil(t, next, out)
	out, errs, rc = h.Cli(flowtest.ChatAnn, strings.Fields(next[1])...)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "  ann: one\n")
	assert.NotContains(t, out, "More: ")
	id := regexp.MustCompile(`po_\w+`).FindString(out)
	_, _, rc = h.Cli(flowtest.ChatBob, "done", id)
	require.Zero(t, rc)
	out, _, _ = h.Cli(flowtest.ChatAnn, "threads", "--done")
	assert.Contains(t, out, "  1 reply  done, marked by bob\n  ann: one\n")
}
