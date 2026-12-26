package agent

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An upload arrives whole, with its length known before, and again when it is opened again. A
// file that became shorter meanwhile fails it, and one that grew is sent as it was announced.
func TestFileUpload(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, data, 0o600))
		return path
	}
	big := bytes.Repeat([]byte("0123456789"), 50_000)
	files := []string{write("big.bin", big), write("empty.txt", nil), write("a.txt", []byte("a"))}
	u, err := newFileUpload("message", []byte(`{"body":"x"}`), files, int64(len(big))+1)
	require.NoError(t, err)

	got := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, u.Size, r.ContentLength)
		parts, err := r.MultipartReader()
		if !assert.NoError(t, err) {
			return
		}
		for {
			part, err := parts.NextPart()
			if err != nil {
				assert.ErrorIs(t, err, io.EOF)
				return
			}
			data, err := io.ReadAll(part)
			assert.NoError(t, err)
			got[part.FormName()+":"+part.FileName()] = data
		}
	}))
	defer srv.Close()
	send := func() error {
		req, err := http.NewRequest(http.MethodPost, srv.URL, nil)
		require.NoError(t, err)
		req.Body, err = u.Open()
		require.NoError(t, err)
		req.ContentLength = u.Size
		req.Header.Set("Content-Type", u.ContentType)
		resp, err := srv.Client().Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}
	for range 2 {
		clear(got)
		require.NoError(t, send())
		assert.Len(t, got, 4)
		assert.Equal(t, `{"body":"x"}`, string(got["message:"]))
		assert.True(t, bytes.Equal(big, got["files:big.bin"]))
		assert.Equal(t, "a", string(got["files:a.txt"]))
		write("a.txt", []byte("and more"))
	}
	write("big.bin", big[:100])
	r, err := u.Open()
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, r)
	assert.ErrorContains(t, err, "shorter")
	require.NoError(t, r.Close())

	_, err = newFileUpload("message", nil, files, 100)
	assert.ErrorIs(t, err, errUploadTooLarge)
}
