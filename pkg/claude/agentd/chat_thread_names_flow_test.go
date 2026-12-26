package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Scenario: who began a thread names it. Everything that shows the thread has the name, and
// nothing is new by it.
func TestChatThreadName(t *testing.T) {
	const main = "ch:alpha/main"
	h := newChatFlow(t)
	first := h.send(chatAnn, map[string]any{"channel": main, "body": "red or blue?"})
	answer := h.send(chatBob, map[string]any{"thread": first.ID, "body": "blue"})
	h.read(map[string]any{"channel": main, "all": true})
	rename := func(conv, post string, name any) (int, string) {
		t.Helper()
		rec := h.call(conv, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": post, "name": name})
		var out struct{ Thread, Name string }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		if rec.Code == http.StatusOK {
			assert.Equal(t, first.ID, out.Thread)
		}
		return rec.Code, out.Name
	}
	code, name := rename(chatAnn, answer.ID, "  Kettle in Café colours ")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "Kettle in Café colours", name, "by any post in it")
	assert.Empty(t, h.unread(main))
	code, _ = rename(chatBob, first.ID, "mine")
	assert.Equal(t, http.StatusForbidden, code, "bob only answered")
	for _, bad := range []string{"two\nlines", "a \x1b[31m red", strings.Repeat("é", 121)} {
		code, _ = rename(chatAnn, first.ID, bad)
		assert.Equal(t, http.StatusBadRequest, code)
	}

	has := func(what string, args ...string) {
		t.Helper()
		out, errs, rc := h.cli(chatBob, args...)
		require.Zero(t, rc, errs)
		assert.Contains(t, out, what)
	}
	has("“Kettle in Café colours”  1 reply", "history", main)
	has("“Kettle in Café colours”  1 reply", "thread", answer.ID)
	has("“Kettle in Café colours”  1 reply", "threads", "--in", main)

	// Its words are found, with those of posts, the newest first and in pages.
	h.say(chatAnn, "a cafe with a kettle")
	h.say(chatAnn, "nothing")
	found := func(q ...string) (posts []string) {
		t.Helper()
		for _, hit := range h.search("", append([]string{"messages", "1"}, q...)...).Hits {
			posts = append(posts, hit.Post.Body)
		}
		return posts
	}
	assert.Equal(t, []string{"a cafe with a kettle", "red or blue?"}, found("q", "kettle cafe"))
	assert.Equal(t, []string{"red or blue?"}, found("q", "café colo"), "a shorter beginning is a word")
	assert.Equal(t, []string{"red or blue?"}, found("q", `"kettle in" colou`))
	assert.Empty(t, found("q", `"in kettle"`))
	assert.Equal(t, []string{"red or blue?"}, h.filtered("", main, url.Values{"q": {"colours"}}).texts())

	rec := h.call(chatBob, http.MethodGet, "/v1/chat/refs?ids="+first.ID, nil)
	assert.Contains(t, rec.Body.String(), `"name":"Kettle in Café colours"`)

	code, name = rename("", first.ID, "Colours")
	assert.Equal(t, http.StatusOK, code, "the operator names any")
	assert.Equal(t, "Colours", name)
	code, name = rename("", first.ID, "")
	assert.Equal(t, http.StatusOK, code)
	assert.Empty(t, name)
	out, errs, rc := h.cli(chatAnn, "rename", first.ID, "Kettle")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "is called “Kettle”")
	out, errs, rc = h.cli(chatAnn, "rename", first.ID, "")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "has no name of its own")
	_, _, rc = h.cli(chatAnn, "rename", first.ID)
	assert.NotZero(t, rc)
	_, errs, rc = h.cli(chatAnn, "rename", first.ID, "Kettle")
	require.Zero(t, rc, errs)
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+first.ID, nil).Code)
	rec = h.call(chatBob, http.MethodGet, "/v1/chat/threads?post="+first.ID, nil)
	assert.NotContains(t, rec.Body.String(), "Kettle", "it went with the post")
}
