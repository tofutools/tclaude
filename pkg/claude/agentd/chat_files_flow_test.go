package agentd_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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

type chatTestFile struct{ name, data string }

// postFiles sends a post with files behind it, as the CLI does.
func (h *chatFileFlow) postFiles(conv string, body map[string]any, files ...chatTestFile) *httptest.ResponseRecorder {
	h.t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	post, err := json.Marshal(body)
	require.NoError(h.t, err)
	require.NoError(h.t, w.WriteField("post", string(post)))
	for _, f := range files {
		part, err := w.CreateFormFile("files", f.name)
		require.NoError(h.t, err)
		_, err = part.Write([]byte(f.data))
		require.NoError(h.t, err)
	}
	require.NoError(h.t, w.Close())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/posts", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if conv == "" {
		return testharness.Serve(h.f.Mux, agentd.AsHumanPeer(req))
	}
	return testharness.Serve(h.f.Mux, agentd.AsAgentPeer(req, conv))
}

// sentFiles reads the post and its files from an answer.
func (h *chatFileFlow) sentFiles(rec *httptest.ResponseRecorder) (post string, files []chatSentFile) {
	h.t.Helper()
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

// Scenario: an agent posts a file. Who reads the channel gets it, and nobody
// else; the cleanup leaves it, and it goes with its post.
func TestChatFiles_FollowTheirPost(t *testing.T) {
	h := newChatFileFlow(t)
	sent := map[string]any{"channel": "ch:alpha/main", "body": "", "key": "k1"}
	notes := chatTestFile{"notes.md", "# hi"}
	post, files := h.sentFiles(h.postFiles(chatAnn, sent, notes))
	require.Len(t, files, 1)
	url := files[0].URL

	again, same := h.sentFiles(h.postFiles(chatAnn, sent, notes))
	assert.Equal(t, post, again)
	assert.Equal(t, files, same)
	assert.Equal(t, 1, h.inStore(), "a retry stores nothing")
	sent["body"] = "x"
	assert.Equal(t, http.StatusConflict, h.postFiles(chatAnn, sent, notes).Code)
	assert.Equal(t, 1, h.inStore())

	history := h.call(chatBob, http.MethodGet, "/v1/chat/history?channel=ch:alpha/main", nil).Body.String()
	assert.Contains(t, history, `"filename":"notes.md"`)
	assert.Contains(t, history, `"markdown":true`)
	assert.NotContains(t, history, h.stored, "nobody is told where it lies")
	old := time.Now().Add(-time.Hour)
	stored, err := filepath.Glob(filepath.Join(h.stored, "*", "*"))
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
	refused := func(want int, rec *httptest.ResponseRecorder) {
		t.Helper()
		assert.Equal(t, want, rec.Code, rec.Body.String())
	}
	post := func(conv string, body map[string]any) *httptest.ResponseRecorder {
		return h.call(conv, http.MethodPost, "/v1/chat/posts", body)
	}
	in := func(more ...string) map[string]any {
		body := map[string]any{"channel": "ch:alpha/main", "body": "x"}
		for i := 0; i < len(more); i += 2 {
			body[more[i]] = more[i+1]
		}
		return body
	}
	file := chatTestFile{"a.txt", "x"}
	refused(http.StatusBadRequest, post(chatAnn, in("attachment_token", "batch-1")))
	refused(http.StatusBadRequest, h.postFiles("", in("attachment_token", "batch-1"), file))
	refused(http.StatusBadRequest, post("", in("attachment_token", "../x")))
	refused(http.StatusBadRequest, h.postFiles(chatAnn, in()))
	refused(http.StatusBadRequest, h.postFiles(chatAnn, in(), slices.Repeat([]chatTestFile{file}, 21)...))
	refused(http.StatusBadRequest, post(chatAnn, in("body", " ")))
	refused(http.StatusNotFound, h.postFiles(chatEve, in(), file))
	refused(http.StatusNotFound, post("", in("attachment_token", "batch-1", "ask", "nobody")))
	assert.Zero(t, h.inStore())

	// The limits are each agent's own, and the operator's files do not count.
	t.Cleanup(agentd.SetAttachmentLimitsForTest(10, 15))
	six := chatTestFile{"six.txt", "123456"}
	_, files := h.sentFiles(h.postFiles("", in(), six, six))
	assert.Len(t, files, 2)
	h.sentFiles(h.postFiles(chatAnn, in(), six))
	rec := h.postFiles(chatAnn, in(), six)
	refused(http.StatusRequestEntityTooLarge, rec)
	assert.Contains(t, rec.Body.String(), "quota")
	h.sentFiles(h.postFiles(chatBob, in(), six))
	assert.Equal(t, 4, h.inStore())

	_, files = h.sentFiles(post("", in("body", "", "attachment_token", "batch-1")))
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
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("hello "), 200<<10), 0o600), "more than a message takes")
	out, errs, rc := h.cli(chatAnn, "message", "ch:alpha/main", "--attach", path)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "[file] notes.txt  text/plain")
	out, _, _ = h.cli(chatBob, "history", "ch:alpha/main")
	assert.Contains(t, out, "[file] notes.txt  text/plain")
	_, errs, rc = h.cli(chatAnn, "message", "ch:alpha/main")
	assert.NotZero(t, rc, errs)
}
