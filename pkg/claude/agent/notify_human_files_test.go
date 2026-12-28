package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/filelink"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestRunNotifyHuman_OffersTheFilesItCanRead(t *testing.T) {
	dir := testutil.CanonicalTempDir(t)
	film, missing := filepath.Join(dir, "film.mp4"), filepath.Join(dir, "none.mp4")
	require.NoError(t, os.WriteFile(film, []byte("frames"), 0o600))
	nonce := bytes.Repeat([]byte{3}, filelink.NonceBytes)

	prevAvail, prevReq := DaemonAvailableImpl, agentwire.DaemonRequestImpl
	t.Cleanup(func() { DaemonAvailableImpl, agentwire.DaemonRequestImpl = prevAvail, prevReq })
	DaemonAvailableImpl = func() bool { return true }
	var posted map[string]any
	agentwire.DaemonRequestImpl = func(_, path string, in, out any, _ agentwire.DaemonOpts) error {
		if path == "/v1/notify-human/file-proofs" {
			posted = in.(map[string]any)
			return nil
		}
		raw, err := json.Marshal(map[string]any{"id": 7, "file_links": map[string]any{
			"nonce": base64.StdEncoding.EncodeToString(nonce), "paths": []string{film, missing}, "over": []string{"/a/eleventh"}}})
		require.NoError(t, err)
		return json.Unmarshal(raw, out)
	}

	var stdout, stderr bytes.Buffer
	require.Equal(t, rcOK, runNotifyHuman(&notifyHumanParams{Body: "x"}, strings.NewReader(""), &stdout, &stderr), stderr.String())
	want, err := filelink.Prove(nonce, film, strings.NewReader("frames"), 6)
	require.NoError(t, err)
	assert.Equal(t, int64(7), posted["id"])
	assert.Equal(t, map[string]filelink.Proof{film: {Path: film, MAC: want}}, posted["proofs"], "a path it cannot read is not sent")
	out := stdout.String()
	assert.Contains(t, out, "offered as a download link: "+film)
	assert.Contains(t, out, "you cannot read it as a file with content: "+missing)
	assert.Contains(t, out, "at most 10 files: /a/eleventh")
	assert.Contains(t, out, "You are not told whether it did.")
}
