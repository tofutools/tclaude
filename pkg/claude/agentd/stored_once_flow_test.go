package agentd_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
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

// Scenario: the same file comes in twice, by each way that there is. It takes the room of one.
func TestStoredOnce_EveryWayIn(t *testing.T) {
	size := 300 << 10 // the most that every way takes
	data := bytes.Repeat([]byte("0123456789abcdef"), size/16)
	upload := func(h *chatFileFlow, token string) string {
		require.NoError(t, os.MkdirAll(filepath.Join(h.staging, token), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(h.staging, token, "film.mp4"), data, 0o600))
		return token
	}
	ok := func(code int, body string) {
		t.Helper()
		require.Less(t, code, 300, body)
	}
	for name, send := range map[string]func(h *chatFileFlow, n int){
		"an agent's message": func(h *chatFileFlow, n int) {
			rec := h.withFiles(chatAnn, "/v1/messages", "message", map[string]any{"to": chatBob, "body": "look"}, chatTestFile{"film.mp4", string(data)})
			ok(rec.Code, rec.Body.String())
		},
		"a file inside the message": func(h *chatFileFlow, n int) {
			rec := h.call(chatAnn, http.MethodPost, "/v1/messages", map[string]any{"to": chatBob, "body": "look", "attachments": []map[string]any{{"name": "film.mp4", "data": data}}})
			ok(rec.Code, rec.Body.String())
		},
		"a post": func(h *chatFileFlow, n int) {
			rec := h.postFiles(chatAnn, map[string]any{"channel": "ch:alpha/main"}, chatTestFile{"film.mp4", string(data)})
			ok(rec.Code, rec.Body.String())
		},
		"a post from the dashboard": func(h *chatFileFlow, n int) {
			rec := h.call("", http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:alpha/main", "body": "look", "attachment_token": upload(h, fmt.Sprint("batch-", n))})
			ok(rec.Code, rec.Body.String())
		},
		"a message from the dashboard": func(h *chatFileFlow, n int) {
			rec := testharness.Serve(dashMessageMux(t), testharness.JSONRequest(t, http.MethodPost, "/api/operator-message", map[string]any{"to": chatBob, "body": "look", "attachment_token": upload(h, fmt.Sprint("batch-", n))}))
			ok(rec.Code, rec.Body.String())
		},
		"notify-human": func(h *chatFileFlow, n int) {
			meta, err := json.Marshal(map[string]any{"name": "film.mp4", "body": "look"})
			require.NoError(t, err)
			req := testharness.JSONRequest(t, http.MethodPost, "/v1/notify-human/attachment", nil)
			req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(data)), int64(len(data))
			req.Header.Set("Content-Type", "video/mp4")
			req.Header.Set("X-Tclaude-Notify-Metadata", base64.RawURLEncoding.EncodeToString(meta))
			rec := testharness.Serve(h.f.Mux, agentd.AsAgentPeer(req, chatAnn))
			ok(rec.Code, rec.Body.String())
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newChatFileFlow(t)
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
