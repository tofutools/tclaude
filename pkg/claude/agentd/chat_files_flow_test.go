package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

type chatSentFile struct {
	ID       int64
	Filename string
	URL      string
}

type chatFileFlow struct {
	*chatFlow
	staging, stored string
}

func newChatFileFlow(t *testing.T) *chatFileFlow {
	h := &chatFileFlow{newChatFlow(t), t.TempDir(), t.TempDir()}
	t.Cleanup(agentd.SetOperatorMessageAttachmentBasesForTest(h.staging, h.stored))
	return h
}

// upload stages files as the dashboard's upload does.
func (h *chatFileFlow) upload(token string, names ...string) {
	h.t.Helper()
	require.NoError(h.t, os.MkdirAll(filepath.Join(h.staging, token), 0o700))
	for _, name := range names {
		require.NoError(h.t, os.WriteFile(filepath.Join(h.staging, token, name), []byte("bytes of "+name), 0o600))
	}
}

// sendFiles posts and returns the files that the answer lists.
func (h *chatFileFlow) sendFiles(conv string, body map[string]any) (post string, files []chatSentFile) {
	h.t.Helper()
	rec := h.call(conv, http.MethodPost, "/v1/chat/posts", body)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		ID    string
		Files []chatSentFile
	}
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.ID, out.Files
}

// inStore counts the files that are stored.
func (h *chatFileFlow) inStore() (n int) {
	h.t.Helper()
	require.NoError(h.t, filepath.WalkDir(h.stored, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return err
	}))
	return n
}

func agentFile(name, data string) map[string]any {
	return map[string]any{"name": name, "data": []byte(data)}
}

// Scenario: an agent posts a file. Who reads the channel gets it, and nobody
// else; the cleanup leaves it, and it goes with its post.
func TestChatFiles_FollowTheirPost(t *testing.T) {
	h := newChatFileFlow(t)
	sent := map[string]any{"channel": "ch:alpha/main", "body": "", "key": "k1", "attachments": []any{agentFile("notes.md", "# hi")}}
	post, files := h.sendFiles(chatAnn, sent)
	require.Len(t, files, 1)
	url := files[0].URL

	again, same := h.sendFiles(chatAnn, sent)
	assert.Equal(t, post, again)
	assert.Equal(t, files, same)
	assert.Equal(t, 1, h.inStore(), "a retry stores nothing")
	sent["attachments"] = []any{agentFile("notes.md", "# other")}
	assert.Equal(t, http.StatusConflict, h.call(chatAnn, http.MethodPost, "/v1/chat/posts", sent).Code)

	history := h.call(chatBob, http.MethodGet, "/v1/chat/history?channel=ch:alpha/main", nil).Body.String()
	assert.Contains(t, history, `"filename":"notes.md"`)
	assert.Contains(t, history, `"markdown":true`)
	assert.NotContains(t, history, h.stored, "nobody is told where it lies")
	old := time.Now().Add(-time.Hour)
	stored, err := filepath.Glob(filepath.Join(h.stored, "*", "notes.md"))
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.NoError(t, os.Chtimes(stored[0], old, old))
	agentd.ReconcileMessageAttachmentsForTest()
	for _, conv := range []string{chatBob, ""} {
		rec := h.call(conv, http.MethodGet, url, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "# hi", rec.Body.String())
	}
	assert.Equal(t, http.StatusNotFound, h.call(chatEve, http.MethodGet, url, nil).Code)
	assert.Equal(t, http.StatusNotFound, h.call(chatEve, http.MethodGet, "/v1/chat/posts/"+post+"/files", nil).Code)
	other := h.say(chatAnn, "another post")
	_, id := filepath.Split(url)
	assert.Equal(t, http.StatusNotFound, h.call(chatAnn, http.MethodGet, "/v1/chat/posts/"+other.ID+"/files/"+id, nil).Code)

	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": post, "body": "a text"}).Code)
	assert.Equal(t, http.StatusOK, h.call(chatBob, http.MethodGet, url, nil).Code, "an edit leaves it")
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodDelete, "/v1/chat/posts?post="+post, nil).Code)
	assert.Equal(t, http.StatusGone, h.call(chatBob, http.MethodGet, url, nil).Code)
	assert.Zero(t, h.inStore())
	assert.NotContains(t, h.call(chatBob, http.MethodGet, "/v1/chat/history?channel=ch:alpha/main", nil).Body.String(), "notes.md")
}

// Scenario: a post with files is refused. Nothing is stored for it.
func TestChatFiles_Refused(t *testing.T) {
	h := newChatFileFlow(t)
	h.upload("batch-1", "a.txt")
	refused := func(want int, conv string, body map[string]any) {
		t.Helper()
		rec := h.call(conv, http.MethodPost, "/v1/chat/posts", body)
		assert.Equal(t, want, rec.Code, rec.Body.String())
	}
	file := []any{agentFile("a.txt", "x")}
	refused(http.StatusBadRequest, chatAnn, map[string]any{"channel": "ch:alpha/main", "body": "x", "attachment_token": "batch-1"})
	refused(http.StatusBadRequest, "", map[string]any{"channel": "ch:alpha/main", "body": "x", "attachment_token": "batch-1", "attachments": file})
	refused(http.StatusBadRequest, "", map[string]any{"channel": "ch:alpha/main", "body": "x", "attachment_token": "../x"})
	refused(http.StatusBadRequest, chatAnn, map[string]any{"channel": "ch:alpha/main", "body": "x", "attachments": []any{agentFile("run.exe", "x")}})
	refused(http.StatusBadRequest, chatAnn, map[string]any{"channel": "ch:alpha/main", "body": " "})
	refused(http.StatusNotFound, chatEve, map[string]any{"channel": "ch:alpha/main", "body": "x", "attachments": file})
	refused(http.StatusNotFound, "", map[string]any{"channel": "ch:alpha/main", "body": "x", "attachment_token": "batch-1", "ask": "nobody"})
	assert.Zero(t, h.inStore())
	_, files := h.sendFiles("", map[string]any{"channel": "ch:alpha/main", "attachment_token": "batch-1"})
	assert.Len(t, files, 1, "the upload is still there")
}

// Scenario: the operator sends an upload from the dashboard, in a thread and
// twice. A file that is lost says so.
func TestChatFiles_FromTheDashboard(t *testing.T) {
	h := newChatFileFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	dash := agentd.BuildDashboardHandlerForTest()
	send := func(method, path string, body any) *httptest.ResponseRecorder {
		return testharness.Serve(dash, testharness.JSONRequest(t, method, path, body))
	}
	first := h.say(chatAnn, "show me")
	h.upload("batch-1", "a.txt", "b.txt")
	body := map[string]any{"thread": first.ID, "body": "", "key": "k", "attachment_token": "batch-1"}
	rec := send(http.MethodPost, "/v1/chat/posts", body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NoDirExists(t, filepath.Join(h.staging, "batch-1"), "used up")
	var out struct {
		ID    string
		Files []chatSentFile
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out.Files, 2)
	rec = send(http.MethodPost, "/v1/chat/posts", body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), out.ID)
	assert.Contains(t, rec.Body.String(), `"created":false`)

	rec = send(http.MethodGet, out.Files[1].URL, nil)
	assert.Equal(t, "bytes of b.txt", rec.Body.String())
	assert.Contains(t, rec.Header().Get("Content-Disposition"), "b.txt")
	assert.Equal(t, http.StatusOK, send(http.MethodHead, out.Files[1].URL, nil).Code)
	f, err := db.GetChatFile(out.ID, out.Files[1].ID)
	require.NoError(t, err)
	require.NoError(t, os.Remove(f.StoragePath))
	assert.Equal(t, http.StatusGone, send(http.MethodHead, out.Files[1].URL, nil).Code)
}

// Scenario: an agent attaches a file from the CLI, without a text.
func TestChatFiles_CLI(t *testing.T) {
	h := newChatFileFlow(t)
	path := filepath.Join(t.TempDir(), "notes.txt")
	require.NoError(t, os.WriteFile(path, []byte("hello"), 0o600))
	out, errs, rc := h.cli(chatAnn, "message", "ch:alpha/main", "--attach", path)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "[file] notes.txt  text/plain")
	out, _, _ = h.cli(chatBob, "history", "ch:alpha/main")
	assert.Contains(t, out, "[file] notes.txt  text/plain")
	_, errs, rc = h.cli(chatAnn, "message", "ch:alpha/main")
	assert.NotZero(t, rc, errs)
}
