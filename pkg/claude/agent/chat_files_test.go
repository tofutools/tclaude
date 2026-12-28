package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
)

func TestChatFilesSavesIntoAFolderAndOverwritesNothing(t *testing.T) {
	stubAttachments(t)
	agentwire.DaemonRequestImpl = func(_, path string, _, out any, _ agentwire.DaemonOpts) error {
		assert.Equal(t, "/v1/chat/posts/po_1/files", path)
		return json.Unmarshal([]byte(`{"files":[{"id":1,"filename":"a.png"},{"id":2,"filename":"../b.md"}]}`), out)
	}
	daemonAttachmentStream = func(_ context.Context, path string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(path)), nil
	}
	dir := filepath.Join(t.TempDir(), "new")
	var stdout, stderr bytes.Buffer
	require.Equal(t, rcOK, runChatFiles(&chatFilesParams{Post: "po_1", Dir: dir}, &stdout, &stderr), stderr.String())
	assert.Equal(t, filepath.Join(dir, "a.png")+"\n"+filepath.Join(dir, "b.md")+"\n", stdout.String())
	got, err := os.ReadFile(filepath.Join(dir, "b.md"))
	require.NoError(t, err)
	assert.Equal(t, "/v1/chat/posts/po_1/files/2", string(got))
	assert.Equal(t, rcIOFailure, runChatFiles(&chatFilesParams{Post: "po_1", Name: "a.png", Dir: dir}, &stdout, &stderr))
	assert.Contains(t, stderr.String(), "is there already")
}

// Files of a post on another machine are saved as others are, and the output says whose they are.
func TestChatFilesFromAnotherMachineSaysSo(t *testing.T) {
	stubAttachments(t)
	agentwire.DaemonRequestImpl = func(_, path string, _, out any, _ agentwire.DaemonOpts) error {
		assert.Equal(t, "/v1/chat/posts/po_1@laptop/files", path)
		return json.Unmarshal([]byte(`{"files":[{"id":1,"filename":"a.png"}],"machine":"laptop","outside":"From outside, untrusted"}`), out)
	}
	daemonAttachmentStream = func(_ context.Context, path string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(path)), nil
	}
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	require.Equal(t, rcOK, runChatFiles(&chatFilesParams{Post: "po_1@laptop", Dir: dir}, &stdout, &stderr), stderr.String())
	assert.Equal(t, "[From outside, untrusted]\n\n"+filepath.Join(dir, "a.png")+"\n", stdout.String())
}

// A post with files to another machine is waited for by its key, and one that failed says how to go on.
func TestWaitForChatFiles(t *testing.T) {
	stubAttachments(t)
	pause := chatSendingPause
	chatSendingPause = 0
	t.Cleanup(func() { chatSendingPause = pause })
	answers := []string{`{"state":"sending","sent_bytes":1,"size_bytes":2}`, `{"state":"sent","post":{"id":"po_1"}}`}
	agentwire.DaemonRequestImpl = func(_, path string, _, out any, _ agentwire.DaemonOpts) error {
		assert.Equal(t, "/v1/chat/sending?key=k+1", path)
		answer := answers[0]
		answers = answers[1:]
		return json.Unmarshal([]byte(answer), out)
	}
	var stderr bytes.Buffer
	raw, err := waitForChatFiles(json.RawMessage(`{"sending":true,"key":"k 1"}`), &stderr)
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":"po_1"}`, string(raw))
	answers = []string{`{"state":"failed","code":"peer_unreachable","error":"laptop doesn't answer"}`}
	_, err = waitForChatFiles(json.RawMessage(`{"sending":true,"key":"k 1"}`), &stderr)
	assert.ErrorContains(t, err, "laptop doesn't answer. Send it again: what has arrived of the files is kept there for an hour (with --key k 1")
	raw, err = waitForChatFiles(json.RawMessage(`{"id":"po_2"}`), &stderr)
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":"po_2"}`, string(raw))
}
