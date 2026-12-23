package agentd_test

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/filelink"
	"github.com/tofutools/tclaude/pkg/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const fileLinkConv = "flnk-1111-2222-3333-4444"

type fileLinkFlow struct {
	t    *testing.T
	f    *testharness.Flow
	dash http.Handler
	dir  string
}

type sentFileLinks struct {
	ID        int64 `json:"id"`
	FileLinks *struct {
		Nonce string   `json:"nonce"`
		Paths []string `json:"paths"`
		Over  []string `json:"over"`
	} `json:"file_links"`
}

type shownFileLink struct {
	Start       int    `json:"start"`
	End         int    `json:"end"`
	Label       string `json:"label"`
	Path        string `json:"path"`
	SizeBytes   int64  `json:"size_bytes"`
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	Video       bool   `json:"video"`
}

func newFileLinkFlow(t *testing.T) *fileLinkFlow {
	f := newFlow(t)
	f.HaveConvWithTitle(fileLinkConv, "film-maker")
	require.NoError(t, db.GrantAgentPermission(fileLinkConv, agentd.PermHumanNotify, "test"))
	t.Cleanup(agentd.WaitForBackgroundForTest)
	return &fileLinkFlow{t: t, f: f, dash: dashHandlerForTest(t), dir: testutil.CanonicalTempDir(t)}
}

func (l *fileLinkFlow) file(name, content string) string {
	l.t.Helper()
	path := filepath.Join(l.dir, name)
	require.NoError(l.t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func (l *fileLinkFlow) send(body string) sentFileLinks {
	l.t.Helper()
	rec := testharness.Serve(l.f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(l.t, http.MethodPost, "/v1/notify-human", map[string]any{"body": body}), fileLinkConv))
	require.Equal(l.t, http.StatusOK, rec.Code, rec.Body.String())
	var out sentFileLinks
	testharness.DecodeJSON(l.t, rec, &out)
	return out
}

func (l *fileLinkFlow) post(conv string, id int64, nonce string, proofs map[string]filelink.Proof) *httptest.ResponseRecorder {
	l.t.Helper()
	rec := testharness.Serve(l.f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(l.t, http.MethodPost, "/v1/notify-human/file-proofs",
			map[string]any{"id": id, "nonce": nonce, "proofs": proofs}), conv))
	agentd.WaitForBackgroundForTest()
	return rec
}

// proofOf is the proof of a sender that sees content at path.
func (l *fileLinkFlow) proofOf(nonce, path, content string) filelink.Proof {
	l.t.Helper()
	raw, err := base64.StdEncoding.DecodeString(nonce)
	require.NoError(l.t, err)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	mac, err := filelink.Prove(raw, path, strings.NewReader(content), int64(len(content)))
	require.NoError(l.t, err)
	return filelink.Proof{Path: path, MAC: mac}
}

// link sends a message naming path by a sender that can read content there.
func (l *fileLinkFlow) link(path, content string) int64 {
	l.t.Helper()
	sent := l.send("See " + path)
	require.NotNil(l.t, sent.FileLinks)
	l.post(fileLinkConv, sent.ID, sent.FileLinks.Nonce, map[string]filelink.Proof{path: l.proofOf(sent.FileLinks.Nonce, path, content)})
	return sent.ID
}

func (l *fileLinkFlow) shown(id int64) []shownFileLink {
	l.t.Helper()
	var links [2][]shownFileLink
	for i, url := range []string{"/api/snapshot", "/api/mailbox?id=human"} {
		var out struct {
			Messages []struct {
				ID        int64           `json:"id"`
				FileLinks []shownFileLink `json:"file_links"`
			} `json:"messages"`
		}
		testharness.DecodeJSON(l.t, testharness.Serve(l.dash, testharness.JSONRequest(l.t, http.MethodGet, url, nil)), &out)
		for _, m := range out.Messages {
			if m.ID == id {
				links[i] = m.FileLinks
			}
		}
	}
	assert.Equal(l.t, links[0], links[1], "the snapshot and the mailbox agree")
	return links[0]
}

func (l *fileLinkFlow) get(url string, header ...string) *httptest.ResponseRecorder {
	l.t.Helper()
	req := testharness.JSONRequest(l.t, http.MethodGet, url, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	return testharness.Serve(l.dash, req)
}

func fileLinkURL(id int64) string {
	return "/api/human-messages/" + strconv.FormatInt(id, 10) + "/file-links/0"
}

// Scenario: an agent names two files it can read, one by a label. The operator
// gets both as downloads from where they lie, and a video plays with seeking.
func TestFileLinks_ReadableFilesBecomeDownloads(t *testing.T) {
	l := newFileLinkFlow(t)
	film, notes := l.file("film.mp4", mp4Header), l.file("notes.html", "<script>alert(1)</script>")
	body := "🎬 [the film](file://" + film + ") and " + notes + "."
	sent := l.send(body)
	require.NotNil(t, sent.FileLinks)
	assert.Equal(t, []string{film, notes}, sent.FileLinks.Paths)
	assert.Empty(t, l.shown(sent.ID), "nothing is a link before the proof")

	l.post(fileLinkConv, sent.ID, sent.FileLinks.Nonce, map[string]filelink.Proof{
		film:  l.proofOf(sent.FileLinks.Nonce, film, mp4Header),
		notes: l.proofOf(sent.FileLinks.Nonce, notes, "<script>alert(1)</script>"),
	})
	links := l.shown(sent.ID)
	require.Len(t, links, 2)
	assert.Equal(t, "the film", links[0].Label)
	assert.Equal(t, film, links[0].Path, "a label never hides the path")
	assert.Equal(t, 3, links[0].Start, "offsets count UTF-16 units: the emoji is two")
	assert.Equal(t, int64(len(mp4Header)), links[0].SizeBytes)
	assert.True(t, links[0].Video)
	assert.False(t, links[1].Video)
	assert.NotContains(t, links[0].URL, "film", "the URL names the message and the link, not the path")

	ranged := l.get(links[0].URL, "Range", "bytes=4-11")
	assert.Equal(t, http.StatusPartialContent, ranged.Code)
	assert.Equal(t, "ftypisom", ranged.Body.String())
	assert.Equal(t, "video/mp4", ranged.Header().Get("Content-Type"))

	page := l.get(links[1].URL)
	assert.Equal(t, http.StatusOK, page.Code)
	assert.Equal(t, "<script>alert(1)</script>", page.Body.String())
	assert.Equal(t, "application/octet-stream", page.Header().Get("Content-Type"), "HTML is never served as HTML")
	assert.Equal(t, "nosniff", page.Header().Get("X-Content-Type-Options"))
	assert.Contains(t, page.Header().Get("Content-Disposition"), "attachment")
	assert.Contains(t, page.Header().Get("Content-Disposition"), "notes.html")

	assert.Equal(t, http.StatusNotFound, l.get(strings.TrimSuffix(links[1].URL, "1")+"2").Code)
	assert.Equal(t, http.StatusNotFound, l.get(strings.TrimSuffix(links[1].URL, "1")+"-1").Code)
}

// Scenario: a sandboxed agent names files it cannot read, or that are not there.
// No link appears, and its answers are byte for byte those of a good proof, so
// the command is no way to probe the disk or to confirm a guess at a content.
func TestFileLinks_SenderLearnsNothing(t *testing.T) {
	l := newFileLinkFlow(t)
	secret := l.file("secret.txt", "the secret")
	unreadable := l.file("unreadable.txt", "x")
	require.NoError(t, os.Chmod(unreadable, 0))
	empty := l.file("empty.txt", "")
	symlink := filepath.Join(l.dir, "mine.txt")
	require.NoError(t, os.Symlink(secret, symlink))

	var offers, answers []string
	for name, tc := range map[string]struct {
		path, seen string
		linked     bool
	}{
		"readable":                       {secret, "the secret", true},
		"content it cannot read":         {secret, "a guess at", false},
		"symlink to what it cannot read": {symlink, "a guess at", false},
		"missing":                        {filepath.Join(l.dir, "none.txt"), "x", false},
		"unreadable for the daemon":      {unreadable, "x", false},
		"empty, as /proc files look":     {empty, "x", false},
		"directory":                      {l.dir, "x", false},
	} {
		rec := testharness.Serve(l.f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost,
			"/v1/notify-human", map[string]any{"body": tc.path}), fileLinkConv))
		var sent sentFileLinks
		testharness.DecodeJSON(t, rec, &sent)
		require.NotNil(t, sent.FileLinks, name)
		offers = append(offers, strings.NewReplacer(sent.FileLinks.Nonce, "NONCE", tc.path, "PATH",
			`"id":`+strconv.FormatInt(sent.ID, 10), `"id":ID`).Replace(rec.Body.String()))
		got := l.post(fileLinkConv, sent.ID, sent.FileLinks.Nonce,
			map[string]filelink.Proof{tc.path: l.proofOf(sent.FileLinks.Nonce, tc.path, tc.seen)})
		answers = append(answers, strconv.Itoa(got.Code)+got.Body.String())
		assert.Equal(t, tc.linked, len(l.shown(sent.ID)) == 1, name)
	}
	for i := range offers {
		assert.Equal(t, offers[0], offers[i])
		assert.Equal(t, answers[0], answers[i])
	}
}

// Scenario: a nonce works once, for its message, its sender and a minute. A
// proof for a deleted message does nothing. The answer never tells.
func TestFileLinks_NonceIsSpentOnce(t *testing.T) {
	l := newFileLinkFlow(t)
	const other = "othr-1111-2222-3333-4444"
	l.f.HaveConvWithTitle(other, "other")
	path := l.file("a.txt", "content")
	now := time.Now()
	t.Cleanup(agentd.SetFileLinkNowForTest(func() time.Time { return now }))
	good := func(sent sentFileLinks) map[string]filelink.Proof {
		return map[string]filelink.Proof{path: l.proofOf(sent.FileLinks.Nonce, path, "content")}
	}

	sent := l.send(path)
	want := l.post(other, sent.ID, sent.FileLinks.Nonce, good(sent)).Body.String()
	assert.Empty(t, l.shown(sent.ID), "another agent's proof")
	again := l.send(path)
	assert.Equal(t, want, l.post(fileLinkConv, sent.ID, again.FileLinks.Nonce, good(again)).Body.String())
	assert.Empty(t, l.shown(sent.ID), "another message's nonce")

	assert.Equal(t, want, l.post(fileLinkConv, sent.ID, sent.FileLinks.Nonce, map[string]filelink.Proof{path: {Path: path, MAC: "wrong"}}).Body.String())
	assert.Equal(t, want, l.post(fileLinkConv, sent.ID, sent.FileLinks.Nonce, good(sent)).Body.String())
	assert.Empty(t, l.shown(sent.ID), "the first proof spent the nonce")

	now = now.Add(2 * time.Minute)
	assert.Equal(t, want, l.post(fileLinkConv, again.ID, again.FileLinks.Nonce, good(again)).Body.String())
	assert.Empty(t, l.shown(again.ID), "too late")

	gone := l.send(path)
	_, err := db.DeleteHumanMessage(gone.ID)
	require.NoError(t, err)
	assert.Equal(t, want, l.post(fileLinkConv, gone.ID, gone.FileLinks.Nonce, good(gone)).Body.String())
}

// Scenario: the file changes after it was checked. The click says so and
// serves nothing of what is there now.
func TestFileLinks_OnlyThePinnedFileIsServed(t *testing.T) {
	l := newFileLinkFlow(t)
	secret := l.file("secret.txt", "the secret")
	code := func(id int64) (int, string) {
		rec := l.get(fileLinkURL(id))
		assert.NotContains(t, rec.Body.String(), "the secret")
		var out struct{ Code string }
		testharness.DecodeJSON(t, rec, &out)
		return rec.Code, out.Code
	}
	for name, tc := range map[string]struct {
		change func(path string)
		status int
		code   string
	}{
		"swapped for a symlink": {func(p string) {
			require.NoError(t, os.Remove(p))
			require.NoError(t, os.Symlink(secret, p))
		}, http.StatusConflict, "changed"},
		"replaced by another file": {func(p string) {
			info, err := os.Stat(p)
			require.NoError(t, err)
			require.NoError(t, os.Rename(p, p+".old")) // keeps its inode taken
			require.NoError(t, os.WriteFile(p, []byte("the secret"), 0o600))
			require.NoError(t, os.Chtimes(p, info.ModTime(), info.ModTime()))
		}, http.StatusConflict, "changed"},
		"written to": {func(p string) {
			require.NoError(t, os.Chtimes(p, time.Time{}, time.Unix(1, 0)))
		}, http.StatusConflict, "changed"},
		"longer": {func(p string) {
			require.NoError(t, os.WriteFile(p, []byte("own  bytes and the secret"), 0o600))
		}, http.StatusConflict, "changed"},
		"gone": {func(p string) { require.NoError(t, os.Remove(p)) }, http.StatusGone, "gone"},
	} {
		t.Run(name, func(t *testing.T) {
			path := l.file("a.txt", "own  bytes")
			id := l.link(path, "own  bytes")
			require.Equal(t, http.StatusOK, l.get(fileLinkURL(id)).Code)
			tc.change(path)
			status, reason := code(id)
			assert.Equal(t, tc.status, status)
			assert.Equal(t, tc.code, reason)
			_ = os.Remove(path)
			_ = os.Remove(path + ".old")
		})
	}
	t.Run("a directory on the way becomes a symlink", func(t *testing.T) {
		mine, theirs := filepath.Join(l.dir, "mine"), filepath.Join(l.dir, "theirs")
		require.NoError(t, os.Mkdir(mine, 0o700))
		require.NoError(t, os.Mkdir(theirs, 0o700))
		l.file("theirs/a.txt", "the secret")
		id := l.link(l.file("mine/a.txt", "own  bytes"), "own  bytes")
		require.NoError(t, os.Rename(mine, mine+".old"))
		require.NoError(t, os.Symlink(theirs, mine))
		status, _ := code(id)
		assert.Equal(t, http.StatusConflict, status)
	})
}

// Scenario: an agent names its own file by a way through a directory it cannot
// see. The daemon must not reach the file that way: the agent could watch the
// file for it and learn whether the directory is there.
func TestFileLinks_NoProbingThroughOtherDirectories(t *testing.T) {
	l := newFileLinkFlow(t)
	probe := l.file("probe.txt", "content")
	require.NoError(t, os.Mkdir(filepath.Join(l.dir, "hidden"), 0o700))
	require.NoError(t, os.Symlink("hidden/../probe.txt", filepath.Join(l.dir, "through")))
	require.NoError(t, os.Symlink(l.dir, filepath.Join(l.dir, "hidden", "back")))
	for _, path := range []string{
		l.dir + "/hidden/../probe.txt", l.dir + "/none/../probe.txt", l.dir + "/through", l.dir + "/hidden/back/probe.txt",
	} {
		sent := l.send("See " + path)
		require.NotNil(t, sent.FileLinks)
		proof := l.proofOf(sent.FileLinks.Nonce, probe, "content")
		raw, err := base64.StdEncoding.DecodeString(sent.FileLinks.Nonce)
		require.NoError(t, err)
		mac, err := filelink.Prove(raw, path, strings.NewReader("content"), 7)
		require.NoError(t, err)
		proof.Path, proof.MAC = path, mac // a right answer for the way there, not the file's place
		l.post(fileLinkConv, sent.ID, sent.FileLinks.Nonce, map[string]filelink.Proof{path: proof})
		assert.Empty(t, l.shown(sent.ID), path)
	}
}

// Scenario: one path repeated all through a message costs a bounded amount.
func TestFileLinks_RepeatedPathIsBounded(t *testing.T) {
	l := newFileLinkFlow(t)
	path := l.file("a.txt", "content")
	sent := l.send(strings.Repeat(path+" ", 50))
	l.post(fileLinkConv, sent.ID, sent.FileLinks.Nonce, map[string]filelink.Proof{path: l.proofOf(sent.FileLinks.Nonce, path, "content")})
	assert.Len(t, l.shown(sent.ID), filelink.MaxLinks)
}

// Scenario: a link sent through a symlink pins and shows the file behind it, so
// pointing the symlink elsewhere later changes nothing.
func TestFileLinks_SymlinkIsResolvedWhenChecked(t *testing.T) {
	l := newFileLinkFlow(t)
	target, latest := l.file("v3.txt", "v3"), filepath.Join(l.dir, "latest.txt")
	require.NoError(t, os.Symlink(target, latest))
	id := l.link(latest, "v3")
	require.Len(t, l.shown(id), 1)
	assert.Equal(t, target, l.shown(id)[0].Path)
	require.NoError(t, os.Remove(latest))
	require.NoError(t, os.Symlink(l.file("secret.txt", "the secret"), latest))
	assert.Equal(t, "v3", l.get(fileLinkURL(id)).Body.String())
}

// Scenario: only the operator's own login on this node reaches the file.
func TestFileLinks_OnlyTheOperatorDownloads(t *testing.T) {
	l := newFileLinkFlow(t)
	id := l.link(l.file("a.txt", "content"), "content")
	require.Len(t, l.shown(id), 1)

	agent := testharness.Serve(l.f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodGet, fileLinkURL(id), nil), fileLinkConv))
	assert.Equal(t, http.StatusNotFound, agent.Code, "the agent socket has no such route")

	bare := http.NewServeMux()
	agentd.RegisterDashboardRoutesForTest(bare)
	assert.Equal(t, http.StatusForbidden, testharness.Serve(bare, testharness.JSONRequest(t, http.MethodGet, fileLinkURL(id), nil)).Code, "no login")

	peer := httptest.NewRecorder()
	agentd.ServeHumanFileLinkForwardedForTest(peer, testharness.JSONRequest(t, http.MethodGet, fileLinkURL(id), nil))
	assert.Equal(t, http.StatusForbidden, peer.Code)

	phone := httptest.NewRecorder()
	agentd.ServeHumanFileLinkRemoteLoginForTest(phone, testharness.JSONRequest(t, http.MethodGet, fileLinkURL(id), nil))
	assert.Equal(t, http.StatusOK, phone.Code, "the operator's own remote login may")

	snapshot := httptest.NewRecorder()
	agentd.ServePeerDashboardSnapshotForTest(snapshot, testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
	for _, view := range []*httptest.ResponseRecorder{snapshot,
		agentd.ServePeerMailboxForTest(testharness.JSONRequest(t, http.MethodGet, "/api/mailbox?id=human", nil))} {
		require.Equal(t, http.StatusOK, view.Code, view.Body.String())
		assert.Contains(t, view.Body.String(), "a.txt", "a peer still reads the text")
		assert.NotContains(t, view.Body.String(), "file_links")
	}
}

// Scenario: a disk that never answers. The send and the proof are answered all
// the same; what piles up is bounded.
func TestFileLinks_DeadDiskHoldsUpNothing(t *testing.T) {
	l := newFileLinkFlow(t)
	path := l.file("a.txt", "content")
	release, opened := make(chan struct{}), make(chan struct{}, 100)
	restore := agentd.SetOpenFileLinkForTest(func(p string) (*os.File, os.FileInfo, error) {
		opened <- struct{}{}
		<-release
		return filelink.Open(p)
	})
	var ids []int64
	for range 6 {
		sent := l.send(path)
		ids = append(ids, sent.ID)
		rec := testharness.Serve(l.f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/notify-human/file-proofs",
			map[string]any{"id": sent.ID, "nonce": sent.FileLinks.Nonce, "proofs": map[string]filelink.Proof{path: l.proofOf(sent.FileLinks.Nonce, path, "content")}}), fileLinkConv))
		require.Equal(t, http.StatusOK, rec.Code)
	}
	close(release)
	agentd.WaitForBackgroundForTest()
	restore()
	assert.Len(t, opened, 4, "one sender's checks are bounded")
	linked := 0
	for _, id := range ids {
		linked += len(agentd.FileLinkPinsForTest(id))
	}
	assert.Equal(t, 4, linked)
	assert.Len(t, agentd.FileLinkPinsForTest(l.link(path, "content")), 1, "finished checks free their place")
}

func TestFileLinks_AtMostTenFiles(t *testing.T) {
	l := newFileLinkFlow(t)
	var paths []string
	for i := range 12 {
		paths = append(paths, l.file(strconv.Itoa(i)+".txt", "x"))
	}
	sent := l.send(strings.Join(paths, "\n"))
	assert.Equal(t, paths[:10], sent.FileLinks.Paths)
	assert.Equal(t, paths[10:], sent.FileLinks.Over)
	proofs := map[string]filelink.Proof{}
	for _, p := range paths {
		proofs[p] = l.proofOf(sent.FileLinks.Nonce, p, "x")
	}
	l.post(fileLinkConv, sent.ID, sent.FileLinks.Nonce, proofs)
	assert.Len(t, l.shown(sent.ID), 10)

	assert.Nil(t, l.send("no file here, see https://example.com/a/b").FileLinks)
}

// Scenario: a message with an attachment links files too.
func TestFileLinks_WithAttachment(t *testing.T) {
	l := newFileLinkFlow(t)
	path := l.file("big.bin", "content")
	rec := postNotifyMultipartWith(t, l.f.Mux, fileLinkConv, map[string]any{"body": "All of it: " + path},
		[]notifyFile{{"part.png", "image/png", onePixelPNG}})
	var sent sentFileLinks
	testharness.DecodeJSON(t, rec, &sent)
	require.NotNil(t, sent.FileLinks)
	l.post(fileLinkConv, sent.ID, sent.FileLinks.Nonce, map[string]filelink.Proof{path: l.proofOf(sent.FileLinks.Nonce, path, "content")})
	assert.Len(t, l.shown(sent.ID), 1)
}
