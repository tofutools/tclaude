package chat_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: who began a thread names it. Everything that shows the thread has the name, and
// nothing is new by it.
func TestChatThreadName(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	first := h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "red or blue?"})
	answer := h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "blue"})
	h.Read(map[string]any{"channel": main, "all": true})
	rename := func(conv, post string, name any) (int, string) {
		t.Helper()
		rec := h.Call(conv, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": post, "name": name})
		var out struct{ Thread, Name string }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		if rec.Code == http.StatusOK {
			assert.Equal(t, first.ID, out.Thread)
		}
		return rec.Code, out.Name
	}
	code, name := rename(flowtest.ChatAnn, answer.ID, "  Kettle in Café colours ")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "Kettle in Café colours", name, "by any post in it")
	assert.Empty(t, h.Unread(main))
	code, _ = rename(flowtest.ChatBob, first.ID, "mine")
	assert.Equal(t, http.StatusForbidden, code, "bob only answered")
	for _, bad := range []string{"two\nlines", "a \x1b[31m red", strings.Repeat("é", 121)} {
		code, _ = rename(flowtest.ChatAnn, first.ID, bad)
		assert.Equal(t, http.StatusBadRequest, code)
	}

	has := func(what string, args ...string) {
		t.Helper()
		out, errs, rc := h.Cli(flowtest.ChatBob, args...)
		require.Zero(t, rc, errs)
		assert.Contains(t, out, what)
	}
	has("“Kettle in Café colours”  1 reply", "history", main)
	has("“Kettle in Café colours”  1 reply", "thread", answer.ID)
	has("“Kettle in Café colours”  1 reply", "threads", "--in", main)

	// Its words are found, with those of posts, the newest first and in pages.
	h.Say(flowtest.ChatAnn, "a cafe with a kettle")
	h.Say(flowtest.ChatAnn, "nothing")
	found := func(q string) []string { return h.Posts("", "q", q) }
	assert.Equal(t, []string{"a cafe with a kettle", "red or blue?"}, found("kettle cafe"))
	assert.Equal(t, []string{"red or blue?"}, found("café colo"), "a shorter beginning is a word")
	assert.Equal(t, []string{"red or blue?"}, found(`"kettle in" colou`))
	assert.Empty(t, found(`"in kettle"`))
	assert.Equal(t, []string{"red or blue?"}, h.Filtered("", main, url.Values{"q": {"colours"}}).Texts())

	rec := h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/refs?ids="+first.ID, nil)
	assert.Contains(t, rec.Body.String(), `"name":"Kettle in Café colours"`)

	code, name = rename("", first.ID, "Colours")
	assert.Equal(t, http.StatusOK, code, "the operator names any")
	assert.Equal(t, "Colours", name)
	code, name = rename("", first.ID, "")
	assert.Equal(t, http.StatusOK, code)
	assert.Empty(t, name)
	out, errs, rc := h.Cli(flowtest.ChatAnn, "rename", first.ID, "Kettle")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "is called “Kettle”")
	out, errs, rc = h.Cli(flowtest.ChatAnn, "rename", first.ID, "")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "has no name of its own")
	_, _, rc = h.Cli(flowtest.ChatAnn, "rename", first.ID)
	assert.NotZero(t, rc)
	_, errs, rc = h.Cli(flowtest.ChatAnn, "rename", first.ID, "Kettle")
	require.Zero(t, rc, errs)
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+first.ID, nil).Code)
	rec = h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/threads?post="+first.ID, nil)
	assert.NotContains(t, rec.Body.String(), "Kettle", "it went with the post")
}
