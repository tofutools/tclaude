package filelink

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFind(t *testing.T) {
	type want struct{ covers, label, path string }
	for name, tc := range map[string]struct {
		text string
		want []want
	}{
		"path in prose":           {"See /home/a/film.mp4, it is new.", []want{{"/home/a/film.mp4", "", "/home/a/film.mp4"}}},
		"in parentheses":          {"The film (/home/a/film.mp4).", []want{{"/home/a/film.mp4", "", "/home/a/film.mp4"}}},
		"balanced parentheses":    {"/home/a/film(1).mp4", []want{{"/home/a/film(1).mp4", "", "/home/a/film(1).mp4"}}},
		"ellipsis":                {"/home/a/film.mp4…", []want{{"/home/a/film.mp4", "", "/home/a/film.mp4"}}},
		"bold":                    {"**/home/a/film.mp4**", []want{{"/home/a/film.mp4", "", "/home/a/film.mp4"}}},
		"bold with full stop":     {"**/home/a/film.mp4.**", []want{{"/home/a/film.mp4", "", "/home/a/film.mp4"}}},
		"curly quotes":            {"“/home/a/film.mp4”", []want{{"/home/a/film.mp4", "", "/home/a/film.mp4"}}},
		"labelled file URL":       {"Watch [the film](file:///home/a/film.mp4)!", []want{{"[the film](file:///home/a/film.mp4)", "the film", "/home/a/film.mp4"}}},
		"labelled path":           {"[the film](/home/a/film.mp4)", []want{{"[the film](/home/a/film.mp4)", "the film", "/home/a/film.mp4"}}},
		"labelled, parentheses":   {"[x](/a/film(1).mp4) y", []want{{"[x](/a/film(1).mp4)", "x", "/a/film(1).mp4"}}},
		"labelled with spaces":    {"[x](</a/my film.mp4>)", []want{{"[x](</a/my film.mp4>)", "x", "/a/my film.mp4"}}},
		"escaped URL":             {"file:///a/my%20film.mp4", []want{{"file:///a/my%20film.mp4", "", "/a/my film.mp4"}}},
		"localhost URL":           {"file://localhost/a/b.mp4", []want{{"file://localhost/a/b.mp4", "", "/a/b.mp4"}}},
		"percent stays in a path": {"/a/100%25.mp4", []want{{"/a/100%25.mp4", "", "/a/100%25.mp4"}}},
		"code span with spaces":   {"`/a/my film.mp4`", []want{{"/a/my film.mp4", "", "/a/my film.mp4"}}},
		"not ASCII":               {"→ /hem/å/ö.mp4 🎬", []want{{"/hem/å/ö.mp4", "", "/hem/å/ö.mp4"}}},
		"two on a line": {"/a/b.mp4 and [c](/a/c.mp4)", []want{
			{"/a/b.mp4", "", "/a/b.mp4"}, {"[c](/a/c.mp4)", "c", "/a/c.mp4"}}},

		"web URL":                {"https://example.com/home/a/film.mp4 https://e.com/?f=/home/a/b", nil},
		"web Markdown link":      {"[x](https://example.com/a/b.mp4)", nil},
		"path in a web label":    {"[/a/b.mp4](https://example.com/)", nil},
		"another host":           {"file://server/a/b.mp4", nil},
		"credentials":            {"file://me@localhost/a/b.mp4", nil},
		"network path":           {"//server/share/b.mp4", nil},
		"command":                {"run /compact and and/or 24/12/2026", nil},
		"relative":               {"out/film.mp4 ./a/b.mp4", nil},
		"directory":              {"look in /home/a/", nil},
		"right-to-left override": {"/a/\u202e4pm.exe", nil},
		"zero-width":             {"/a/b\u200b.mp4", nil},
		"escaped NUL":            {"file:///a/b%00.mp4", nil},
	} {
		t.Run(name, func(t *testing.T) {
			var got []want
			for _, l := range Find(tc.text) {
				got = append(got, want{tc.text[l.Start:l.End], l.Label, l.Path})
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestFind_LabelWithBidiControlLosesTheLabel(t *testing.T) {
	for _, l := range Find("[ok\u202e](file:///a/b.mp4)") {
		assert.Empty(t, l.Label)
	}
}

func TestClean(t *testing.T) {
	for path, want := range map[string]bool{
		"/a/b": true, "/a/../b": false, "/a/./b": false, "/a//b": false, "/a/": false, "a/b": false, "": false,
		"/a/\u202eb": false, "/" + strings.Repeat("a", maxPathBytes): false,
	} {
		assert.Equal(t, want, Clean(path), path)
	}
}

func TestPaths(t *testing.T) {
	kept, over := Paths(Find("/a/1 /a/2 /a/1 /a/3"), 2)
	assert.Equal(t, []string{"/a/1", "/a/2"}, kept)
	assert.Equal(t, []string{"/a/3"}, over)
}

func TestProve(t *testing.T) {
	nonce := bytes.Repeat([]byte{7}, NonceBytes)
	prove := func(nonce []byte, path string, content []byte) string {
		p, err := Prove(nonce, path, bytes.NewReader(content), int64(len(content)))
		require.NoError(t, err)
		return p
	}
	small := []byte("hello")
	base := prove(nonce, "/a/b", small)
	assert.Equal(t, base, prove(nonce, "/a/b", small))
	assert.NotEqual(t, base, prove(nonce, "/a/b", []byte("hellO")), "content")
	assert.NotEqual(t, base, prove(nonce, "/a/c", small), "path")
	assert.NotEqual(t, base, prove(bytes.Repeat([]byte{8}, NonceBytes), "/a/b", small), "nonce")

	// Every byte of a file at the whole-read limit counts.
	whole := make([]byte, wholeBytes)
	p := prove(nonce, "/a/b", whole)
	whole[wholeBytes-blockBytes-1] = 1
	assert.NotEqual(t, p, prove(nonce, "/a/b", whole))

	// A large file is sampled, its ends always.
	large := make([]byte, 3*wholeBytes+17)
	p = prove(nonce, "/a/b", large)
	for _, at := range []int{0, len(large) - 1} {
		large[at] = 1
		assert.NotEqual(t, p, prove(nonce, "/a/b", large))
		large[at] = 0
	}
	counted := &countingReader{r: bytes.NewReader(large)}
	_, err := Prove(nonce, "/a/b", counted, int64(len(large)))
	require.NoError(t, err)
	assert.LessOrEqual(t, counted.n, int64(wholeBytes))

	_, err = Prove(nonce, "/a/b", bytes.NewReader(small), 6)
	assert.Error(t, err, "a file shorter than its size")
	_, err = Prove(nonce, "/a/b", bytes.NewReader(nil), 0)
	assert.ErrorIs(t, err, ErrNotLinkable)
}

type countingReader struct {
	r *bytes.Reader
	n int64
}

func (c *countingReader) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	c.n += int64(n)
	return n, err
}

func TestOpenTakesOnlyRegularFilesWithContent(t *testing.T) {
	dir := t.TempDir()
	empty, fifo := filepath.Join(dir, "empty"), filepath.Join(dir, "fifo")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	for _, path := range []string{dir, empty, fifo} {
		_, _, err := Open(path)
		assert.ErrorIs(t, err, ErrNotLinkable, strings.TrimPrefix(path, dir))
	}
}
