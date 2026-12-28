package agentd_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// bigFile is more than a message held before, and of a type that it did not take.
func bigFile(t *testing.T, name, fill string) (path string, data []byte) {
	t.Helper()
	data = bytes.Repeat([]byte(fill), (700<<10)/len(fill))
	path = filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path, data
}

// Scenario: ann sends bob a large file, bob sends it back in a reply, and ann once more. The
// bytes are stored once; each message has its own name for them, and they go with the last.
func TestMessageFiles_LargeAndStoredOnce(t *testing.T) {
	h := newChatFileFlow(t)
	path, data := bigFile(t, "film.mp4", "frame ")
	_, errs, rc := h.Cli(chatAnn, "message", "bob", "look", "--attach", path)
	require.Zero(t, rc, errs)
	first, got := h.LastFile(chatBob)
	assert.Equal(t, "film.mp4", first.Filename)
	assert.True(t, bytes.Equal(data, got))

	_, errs, rc = h.Cli(chatBob, "reply", fmt.Sprint(first.MessageID), "back", "--attach", path)
	require.Zero(t, rc, errs)
	second, got := h.LastFile(chatAnn)
	assert.True(t, bytes.Equal(data, got))
	assert.NotEqual(t, first.StoragePath, second.StoragePath)
	a, err := os.Stat(first.StoragePath)
	require.NoError(t, err)
	b, err := os.Stat(second.StoragePath)
	require.NoError(t, err)
	assert.True(t, os.SameFile(a, b), "the same bytes are not stored twice")

	other, _ := bigFile(t, "film.mp4", "other ")
	_, errs, rc = h.Cli(chatAnn, "message", "bob", "another", "--attach", other)
	require.Zero(t, rc, errs)
	third, _ := h.LastFile(chatBob)
	c, err := os.Stat(third.StoragePath)
	require.NoError(t, err)
	assert.False(t, os.SameFile(a, c), "of the same size, with other bytes")

	require.Equal(t, http.StatusOK, h.Call(chatBob, http.MethodDelete, fmt.Sprintf("/v1/messages/%d", first.MessageID), nil).Code)
	_, got = h.LastFile(chatAnn)
	assert.True(t, bytes.Equal(data, got), "the other message keeps it")
}

// Scenario: files count for the agent that sent them, in messages and in the chat together: the
// bytes of the same one once, however often it is sent, also at the limit. Another one is refused
// there, and the refusal says how much there is.
func TestMessageFiles_CountTogether(t *testing.T) {
	h := newChatFileFlow(t)
	path, data := bigFile(t, "log.bin", "0123456789")
	_, errs, rc := h.Cli(chatAnn, "message", "bob", "look", "--attach", path)
	require.Zero(t, rc, errs)
	assert.Equal(t, int64(len(data)), h.StoredFiles().AgentsBytes)
	_, errs, rc = h.Cli(chatAnn, "post", "ch:alpha", "look", "--attach", path)
	require.Zero(t, rc, errs)
	used := h.StoredFiles()
	assert.Equal(t, int64(len(data)), used.AgentsBytes)
	assert.Equal(t, int64(2), used.AgentsFiles)

	t.Cleanup(agentd.SetAttachmentLimitsForTest(1<<30, 1<<30))
	agentd.SetAttachmentLimitsForTest(int64(len(data))+1000, 1<<30)
	_, errs, rc = h.Cli(chatAnn, "message", "bob", "again", "--attach", path)
	require.Zero(t, rc, errs)
	assert.Equal(t, int64(len(data)), h.StoredFiles().AgentsBytes)
	before := len(inboxOf(t, chatBob))
	other, _ := bigFile(t, "other.bin", "abcdefghij")
	_, errs, rc = h.Cli(chatAnn, "message", "bob", "another", "--attach", other)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "this agent has 700 KiB")
	assert.Contains(t, errs, "tclaude agent files ls")
	assert.Len(t, inboxOf(t, chatBob), before, "nothing is sent")
	// More than the limit is there already: it stays, and what has no files goes on.
	agentd.SetAttachmentLimitsForTest(10, 10)
	_, errs, rc = h.Cli(chatAnn, "message", "bob", "only text")
	assert.Zero(t, rc, errs)
	assert.Equal(t, int64(3), h.StoredFiles().AgentsFiles)
}

// Scenario: the bytes of a file with cc are there once and count once. In the number of files it
// counts for each recipient. The operator sees that they are one, also when removing one.
func TestMessageFiles_OnceForAllRecipients(t *testing.T) {
	h := newChatFileFlow(t)
	h.F.HaveMember("alpha", chatEve)
	path, data := bigFile(t, "film.mp4", "frame ")
	t.Cleanup(agentd.SetAttachmentLimitsForTest(1<<30, 1<<30))
	agentd.SetAttachmentLimitsForTest(int64(len(data))-1, 1<<30)
	_, errs, rc := h.Cli(chatAnn, "message", "bob", "look", "--cc", "eve", "--attach", path)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "quota is full")
	assert.Empty(t, inboxOf(t, chatBob))

	agentd.SetAttachmentLimitsForTest(int64(len(data)), 1<<30)
	_, errs, rc = h.Cli(chatAnn, "message", "bob", "look", "--cc", "eve", "--attach", path)
	require.Zero(t, rc, errs)
	files := h.StoredFiles()
	assert.Equal(t, int64(len(data)), files.AgentsBytes)
	assert.Equal(t, int64(2), files.AgentsFiles)
	require.Len(t, files.Files, 2)
	out, errs, rc := h.Cli("", "stored-files", "ls")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "stored once with 1 more")
	out, errs, rc = h.Cli("", "stored-files", "rm", files.Files[0].ID)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "on another message, post or notification")
	out, errs, rc = h.Cli("", "stored-files", "rm", files.Files[1].ID)
	require.Zero(t, rc, errs)
	assert.NotContains(t, out, "on another message, post or notification")
}

// Scenario: a name with an "@" is still an agent on this machine, which takes large files. When
// one of two recipients is on another machine, nobody gets the message.
func TestMessageFiles_WhoIsHere(t *testing.T) {
	h := newChatFileFlow(t)
	h.F.HaveMember("alpha", chatEve)
	path, data := bigFile(t, "film.mp4", "frame ")
	h.F.HaveConvWithTitle(chatBob, "bob@desk")
	_, errs, rc := h.Cli(chatAnn, "message", "bob@desk", "look", "--attach", path)
	require.Zero(t, rc, errs)
	_, got := h.LastFile(chatBob)
	assert.True(t, bytes.Equal(data, got))

	const home = "this node" // without federation
	require.NoError(t, db.DepartFederationIdentity(chatEve, home, "elsewhere", "away",
		db.FederationIdentity{Agent: chatAgentID(t, chatEve), Home: home, Hops: 1, Mail: true, Proofs: map[string]string{home: "nonce"}}))
	before := len(inboxOf(t, chatBob))
	_, errs, rc = h.Cli(chatAnn, "message", chatBob, "look", "--cc", chatAgentID(t, chatEve), "--attach", path)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "on another machine")
	assert.Len(t, inboxOf(t, chatBob), before)
	assert.Equal(t, int64(1), h.StoredFiles().AgentsFiles)
}

// Scenario: the operator sees whose files there are and removes one. The message stays.
// An agent does neither.
func TestMessageFiles_TheOperatorRemovesOne(t *testing.T) {
	h := newChatFileFlow(t)
	path, _ := bigFile(t, "film.mp4", "frame ")
	_, errs, rc := h.Cli(chatAnn, "message", "bob", "look", "--attach", path)
	require.Zero(t, rc, errs)
	files := h.StoredFiles().Files
	require.Len(t, files, 1)
	assert.Equal(t, "ann", files[0].AgentName)
	assert.NotZero(t, files[0].MessageID)
	assert.NotEmpty(t, files[0].Post)
	stored, _ := h.LastFile(chatBob)

	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		assert.Equal(t, http.StatusForbidden, h.Call(chatAnn, method, "/v1/message-files?file="+files[0].ID, nil).Code)
	}
	assert.Equal(t, http.StatusNotFound, h.Call("", http.MethodDelete, "/v1/message-files?file=../db.sqlite", nil).Code)
	out, _, rc := h.Cli("", "stored-files", "ls")
	require.Zero(t, rc)
	assert.Contains(t, out, "film.mp4  from ann")
	out, errs, rc = h.Cli("", "stored-files", "rm", files[0].ID)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Removed film.mp4")
	assert.NoFileExists(t, stored.StoragePath)
	assert.Zero(t, h.StoredFiles().AgentsBytes)
	rec := h.Call(chatBob, http.MethodGet, fmt.Sprintf("/v1/messages/%d", files[0].MessageID), nil)
	assert.Contains(t, rec.Body.String(), "look")
	assert.Equal(t, http.StatusOK, h.Call(chatBob, http.MethodGet, "/v1/chat/history?channel=dm:ann", nil).Code)
}

// Scenario: elsewhere and with an older daemon the old limits hold, and nothing is sent.
func TestMessageFiles_WhereLessIsTaken(t *testing.T) {
	h := newChatFileFlow(t)
	path, _ := bigFile(t, "notes.txt", "note ")
	_, errs, rc := h.Cli(chatAnn, "message", "carl@elsewhere", "look", "--attach", path)
	assert.NotZero(t, rc, errs)
	rec := h.WithFiles(chatAnn, "/v1/messages", "message", map[string]any{"to": "group:alpha", "body": "look"}, chatTestFile{Name: "a.txt", Data: "a"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "group messages")

	h.Cli(chatAnn, "message", "bob", "hello") // sets the bridge
	bridged := agentwire.DaemonRequestImpl
	t.Cleanup(func() { agentwire.DaemonRequestImpl = bridged })
	agentwire.DaemonRequestImpl = func(method, path string, in, out any, opts agentwire.DaemonOpts) error {
		if path == "/v1/info" {
			return json.Unmarshal([]byte(`{"idempotency":"v1"}`), out)
		}
		return bridged(method, path, in, out, opts)
	}
	small := filepath.Join(t.TempDir(), "small.txt")
	require.NoError(t, os.WriteFile(small, []byte("small"), 0o600))
	for name, tc := range map[string]struct {
		file, says string
		fails      bool
	}{"large": {path, "agentd is older", true}, "small": {small, "", false}} {
		var out, stderr strings.Builder
		rc := agent.RunChatCLI([]string{"message", "bob", name, "--attach", tc.file}, &out, &stderr)
		assert.Equal(t, tc.fails, rc != 0, stderr.String())
		assert.Contains(t, stderr.String(), tc.says)
	}
	_, got := h.LastFile(chatBob)
	assert.Equal(t, "small", string(got))
}
