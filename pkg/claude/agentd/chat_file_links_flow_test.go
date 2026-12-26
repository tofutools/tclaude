package agentd_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testutil"
)

type chatLinksPage struct {
	Posts []struct {
		ID        string          `json:"id"`
		Body      string          `json:"body"`
		Version   int64           `json:"version"`
		FileLinks []shownFileLink `json:"file_links"`
	} `json:"posts"`
}

func (h *chatFlow) linksIn(conv, channel, more string) (out chatLinksPage) {
	h.t.Helper()
	agentd.WaitForBackgroundForTest()
	rec := h.call(conv, http.MethodGet, "/v1/chat/history?channel="+channel+more, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// Scenario: ann names a large file in a post and in a message to bob and eve. The operator
// downloads it from where it lies. Bob sees a path, and so does the operator once the file
// or the text is another.
func TestChatFileLinks(t *testing.T) {
	h := newChatFlow(t)
	h.f.HaveMember("alpha", chatEve)
	t.Cleanup(agentd.ShowFileLinksAtOnceForTest())
	t.Cleanup(agentd.WaitForBackgroundForTest)
	dash := dashHandlerForTest(t)
	open := func(url string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		dash.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
		return rec
	}
	path := filepath.Join(testutil.CanonicalTempDir(t), "core.dump")
	data := bytes.Repeat([]byte("0123456789"), 600_000)
	require.NoError(t, os.WriteFile(path, data, 0o600))

	out, errs, rc := h.cli(chatAnn, "message", "ch:alpha", "Ö: see "+path+" now")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "offered a download link")
	page := h.linksIn("", "ch:alpha", "")
	require.Len(t, page.Posts, 1)
	post := page.Posts[0]
	require.Len(t, post.FileLinks, 1)
	link := post.FileLinks[0]
	assert.Equal(t, path, link.Path)
	assert.Equal(t, len("O: see "), link.Start, "in UTF-16 units")
	assert.Equal(t, int64(len(data)), link.SizeBytes)
	rec := open(link.URL)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, bytes.Equal(data, rec.Body.Bytes()))
	assert.Empty(t, h.linksIn("", "ch:alpha", "&max_chars=9").Posts[0].FileLinks, "the text ends before it")

	for _, conv := range []string{chatAnn, chatBob} {
		seen := h.linksIn(conv, "ch:alpha", "").Posts[0]
		assert.Contains(t, seen.Body, path)
		assert.Empty(t, seen.FileLinks)
	}
	rec = h.call(chatBob, http.MethodGet, link.URL, nil)
	assert.NotEqual(t, http.StatusOK, rec.Code)

	_, errs, rc = h.cli(chatAnn, "message", "bob", path, "--cc", "eve")
	require.Zero(t, rc, errs)
	for _, who := range []string{chatBob, chatEve} {
		agentd.WaitForBackgroundForTest()
		direct := h.direct(chatAnn, map[string]string{chatBob: "bob", chatEve: "eve"}[who], "")
		require.Len(t, direct, 1)
		p, err := db.GetChatPost(direct[0].ID)
		require.NoError(t, err)
		assert.Len(t, p.FileLinks, 1, "each has the link")
	}
	_, errs, rc = h.cli(chatBob, "message", "ann", "you mean "+path+"?")
	require.Zero(t, rc, errs)

	// Another text has no links until the files that it names are proven.
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": post.ID, "body": "gone from " + path}).Code)
	assert.Empty(t, h.linksIn("", "ch:alpha", "").Posts[0].FileLinks)
	assert.Equal(t, http.StatusNotFound, open(link.URL).Code)
	_, errs, rc = h.cli(chatAnn, "edit", post.ID, "again "+path)
	require.Zero(t, rc, errs)
	require.Len(t, h.linksIn("", "ch:alpha", "").Posts[0].FileLinks, 1)

	require.NoError(t, os.WriteFile(path, []byte("another"), 0o600))
	assert.Equal(t, http.StatusConflict, open(link.URL).Code)
	require.NoError(t, os.Remove(path))
	assert.Equal(t, http.StatusGone, open(link.URL).Code)
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+post.ID, nil).Code)
	assert.Equal(t, http.StatusNotFound, open(link.URL).Code)
}

// Scenario: what the operator writes, and what names no file that its author can read, has no
// link. A page that has the post already gets the links as a change of it.
func TestChatFileLinks_OnlyProven(t *testing.T) {
	h := newChatFlow(t)
	t.Cleanup(agentd.ShowFileLinksAtOnceForTest())
	t.Cleanup(agentd.WaitForBackgroundForTest)
	path := filepath.Join(testutil.CanonicalTempDir(t), "a.log")
	require.NoError(t, os.WriteFile(path, []byte("log"), 0o600))
	_, errs, rc := h.cli("", "message", "ch:alpha", "look at "+path)
	require.Zero(t, rc, errs)
	out, errs, rc := h.cli(chatAnn, "message", "ch:alpha", "no such file: "+path+".gone")
	require.Zero(t, rc, errs)
	assert.NotContains(t, out, "download link")
	rec := h.call(chatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "unproven " + path})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, strings.Contains(rec.Body.String(), `"nonce"`), "it is asked for a proof")
	// A wrong proof changes as much as a right one, for all that an agent sees.
	var sent sentFileLinks
	require.NoError(t, json.Unmarshal([]byte(strings.Replace(rec.Body.String(), `"id":"po_`, `"post":"po_`, 1)), &sent))
	before := h.linksIn(chatAnn, "ch:alpha", "").Posts[2]
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodPost, "/v1/notify-human/file-proofs", map[string]any{"post": before.ID, "nonce": sent.FileLinks.Nonce,
		"proofs": map[string]any{path: map[string]any{"path": path, "mac": "guessed"}}}).Code)
	assert.Equal(t, before.Version+1, h.linksIn(chatAnn, "ch:alpha", "").Posts[2].Version)
	posts := h.linksIn("", "ch:alpha", "").Posts
	require.Len(t, posts, 3)
	for _, p := range posts {
		assert.Empty(t, p.FileLinks, p.Body)
	}
	_, errs, rc = h.cli(chatAnn, "message", "ch:alpha", path)
	require.Zero(t, rc, errs)
	posts = h.linksIn("", "ch:alpha", "").Posts
	require.Len(t, posts, 4)
	assert.Equal(t, posts[2].Version+2, posts[3].Version, "the links came as a change of the post")
	assert.Len(t, posts[3].FileLinks, 1)
}
