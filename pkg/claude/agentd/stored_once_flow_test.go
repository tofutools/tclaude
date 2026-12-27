package agentd_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

// onDisk is what the files under the folders take: their names, the files behind those, and the
// blocks of these.
func onDisk(t *testing.T, folders ...string) (names, files int, taken int64) {
	t.Helper()
	seen := map[[2]uint64]bool{}
	for _, folder := range folders {
		err := filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			names++
			st := info.Sys().(*syscall.Stat_t)
			if key := [2]uint64{uint64(st.Dev), st.Ino}; !seen[key] {
				seen[key] = true
				files++
				taken += int64(st.Blocks) * 512
			}
			return nil
		})
		if !os.IsNotExist(err) {
			require.NoError(t, err)
		}
	}
	return names, files, taken
}

// Scenario: a file goes to six agents at once, and it takes the room of one.
func TestStoredOnce_ForManyRecipients(t *testing.T) {
	h := newChatFileFlow(t)
	var cc []string
	for i := range 5 {
		conv := fmt.Sprintf("chat-many-aaaa-bbbb-cccc-%012d", i)
		h.f.HaveConvWithTitle(conv, fmt.Sprint("many", i))
		h.f.HaveMember("alpha", conv)
		cc = append(cc, conv)
	}
	data := bytes.Repeat([]byte("0123456789abcdef"), (300<<10)/16)
	rec := h.withFiles(chatAnn, "/v1/messages", "message", map[string]any{"to": chatBob, "cc": cc, "body": "look"}, chatTestFile{"film.mp4", string(data)})
	require.Less(t, rec.Code, 300, rec.Body.String())
	names, files, taken := onDisk(t, h.stored)
	used := h.storedFiles()
	t.Logf("%-30s once:  %d names, %d files, %d KiB, counted %d KiB", "to six agents", names, files, taken>>10, used.AgentsBytes>>10)
	assert.Equal(t, 6, names)
	assert.Equal(t, 1, files)
	assert.EqualValues(t, len(data), used.AgentsBytes)
}

// Scenario: the same file comes in twice, by each way that there is. It takes the room of one.
func TestStoredOnce_EveryWayIn(t *testing.T) {
	size := 300 << 10 // the most that every way takes
	data := bytes.Repeat([]byte("0123456789abcdef"), size/16)
	upload := func(h *chatFileFlow, token string) string {
		require.NoError(t, os.MkdirAll(filepath.Join(h.staging, token), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(h.staging, token, "film.mp4"), data, 0o600))
		return token
	}
	ok := func(h *chatFileFlow, rec *httptest.ResponseRecorder) {
		h.t.Helper()
		require.Less(h.t, rec.Code, 300, rec.Body.String())
	}
	for name, send := range map[string]func(h *chatFileFlow, n int){
		"an agent's message": func(h *chatFileFlow, n int) {
			rec := h.withFiles(chatAnn, "/v1/messages", "message", map[string]any{"to": chatBob, "body": "look"}, chatTestFile{"film.mp4", string(data)})
			ok(h, rec)
		},
		"a file inside the message": func(h *chatFileFlow, n int) {
			rec := h.call(chatAnn, http.MethodPost, "/v1/messages", map[string]any{"to": chatBob, "body": "look", "attachments": []map[string]any{{"name": "log.txt", "data": data}}})
			ok(h, rec)
		},
		"a post": func(h *chatFileFlow, n int) {
			rec := h.postFiles(chatAnn, map[string]any{"channel": "ch:alpha/main"}, chatTestFile{"film.mp4", string(data)})
			ok(h, rec)
		},
		"a post from the dashboard": func(h *chatFileFlow, n int) {
			rec := h.call("", http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha/main", "body": "look", "attachment_token": upload(h, fmt.Sprint("batch-", n))})
			ok(h, rec)
		},
		"a message from the dashboard": func(h *chatFileFlow, n int) {
			rec := testharness.Serve(dashMessageMux(h.t), testharness.JSONRequest(h.t, http.MethodPost, "/api/operator-message", map[string]any{"to": chatBob, "body": "look", "attachment_token": upload(h, fmt.Sprint("batch-", n))}))
			ok(h, rec)
		},
		"notify-human": func(h *chatFileFlow, n int) {
			meta, err := json.Marshal(map[string]any{"name": "film.mp4", "body": "look"})
			require.NoError(t, err)
			req := testharness.JSONRequest(t, http.MethodPost, "/v1/notify-human/attachment", nil)
			req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(data)), int64(len(data))
			req.Header.Set("Content-Type", "video/mp4")
			req.Header.Set("X-Tclaude-Notify-Metadata", base64.RawURLEncoding.EncodeToString(meta))
			rec := testharness.Serve(h.f.Mux, agentd.AsAgentPeer(req, chatAnn))
			ok(h, rec)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newChatFileFlow(t)
			require.NoError(t, db.SetAgentPermissionOverride(chatAnn, agentd.PermHumanNotify, db.PermEffectGrant, "test"))
			human := filepath.Join(config.DataDir(), "human-message-files")
			send(h, 1)
			names, files, one := onDisk(t, h.stored, human)
			require.Equal(t, 1, files, "%d names", names)
			send(h, 2)
			names, files, two := onDisk(t, h.stored, human)
			t.Logf("%-30s twice: %d names, %d files, %d KiB", name, names, files, two>>10)
			assert.Equal(t, 2, names)
			assert.Equal(t, one, two, "it takes no more room")
		})
	}
}

// Scenario: ann sends the same film to bob and to the operator, and eve posts it. There is one
// file. Removing it from the message leaves the others theirs, and nobody sees by its time that
// it was sent again. At the limit of all, it still goes through, and another one doesn't.
func TestStoredOnce_AcrossMessagesAndNotifications(t *testing.T) {
	h := newChatFileFlow(t)
	h.f.HaveMember("alpha", chatEve)
	require.NoError(t, db.SetAgentPermissionOverride(chatAnn, agentd.PermHumanNotify, db.PermEffectGrant, "test"))
	path, data := bigFile(t, "film.mp4", "frame ")
	_, errs, rc := h.cli(chatAnn, "message", "bob", "look", "--attach", path)
	require.Zero(t, rc, errs)
	toBob, _ := h.lastFile(chatBob)

	meta, err := json.Marshal(map[string]any{"name": "film.mp4", "body": "look"})
	require.NoError(t, err)
	req := testharness.JSONRequest(t, http.MethodPost, "/v1/notify-human/attachment", nil)
	req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(data)), int64(len(data))
	req.Header.Set("Content-Type", "video/mp4")
	req.Header.Set("X-Tclaude-Notify-Metadata", base64.RawURLEncoding.EncodeToString(meta))
	rec := testharness.Serve(h.f.Mux, agentd.AsAgentPeer(req, chatAnn))
	require.Less(t, rec.Code, 300, rec.Body.String())

	t.Cleanup(agentd.SetAttachmentLimitsForTest(1<<30, 1<<30))
	agentd.SetAttachmentLimitsForTest(1<<30, int64(len(data))+1000)
	_, errs, rc = h.cli(chatEve, "post", "ch:alpha", "look", "--attach", path)
	require.Zero(t, rc, errs)
	other, _ := bigFile(t, "other.mp4", "other ")
	_, errs, rc = h.cli(chatEve, "post", "ch:alpha", "look", "--attach", other)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "quota is full")

	names, files, _ := onDisk(t, h.stored, filepath.Join(config.DataDir(), "human-message-files"))
	assert.Equal(t, 3, names)
	assert.Equal(t, 1, files)
	rec = h.call(chatBob, http.MethodGet, fmt.Sprintf("/v1/messages/%d/attachments/%d", toBob.MessageID, toBob.ID), nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Header().Get("Last-Modified"))

	for _, f := range h.storedFiles().Files {
		out, errs, rc := h.cli("", "stored-files", "rm", f.ID)
		require.Zero(t, rc, errs)
		assert.Contains(t, out, "The same bytes are on another", "the operator's message still has it")
	}
	agentd.ReconcileMessageAttachmentsForTest()
	sent, err := db.ListHumanMessageAttachments()
	require.NoError(t, err)
	require.Len(t, sent, 1)
	got, err := os.ReadFile(sent[0].StoragePath)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(data, got))
}
