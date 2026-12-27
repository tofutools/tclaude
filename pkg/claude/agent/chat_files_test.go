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
)

func TestChatFilesSavesIntoAFolderAndOverwritesNothing(t *testing.T) {
	stubAttachments(t)
	DaemonRequestImpl = func(_, path string, _, out any, _ DaemonOpts) error {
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
	DaemonRequestImpl = func(_, path string, _, out any, _ DaemonOpts) error {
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
