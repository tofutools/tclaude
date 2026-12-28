package chat_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// chatFilesBetween are two machines, and a count of what this one asks the laptop.
type chatFilesBetween struct {
	*chatTwoMachines
	files *flowtest.ChatFileFlow
	// asked are the requests for files, answer changes what comes back.
	asked  []url.Values
	answer func(q url.Values, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder
}

func newChatFilesBetween(t *testing.T) *chatFilesBetween {
	h := &chatFilesBetween{chatTwoMachines: newChatTwoMachines(t)}
	h.files = &flowtest.ChatFileFlow{ChatFlow: h.ChatFlow, Staging: t.TempDir(), Stored: t.TempDir()}
	t.Cleanup(agentd.SetOperatorMessageAttachmentBasesForTest(h.files.Staging, h.files.Stored))
	t.Cleanup(chat.SetChatFilesThereForTest(2 << 30))
	// The pieces grow while they go fast. By this clock they always do, on a busy machine too.
	now := time.Now()
	t.Cleanup(chat.SetChatLineClockForTest(func() time.Time { return now }))
	t.Cleanup(flowtest.SetChatMachine(func(_ string, as *proto.PeerViewAgent, r *http.Request) (rec *httptest.ResponseRecorder) {
		if strings.HasSuffix(r.URL.Path, "/chat/files") {
			h.asked = append(h.asked, r.URL.Query())
		}
		h.onLaptop(func() {
			handler := agentd.PeerViewHandler(h.desktopID)
			if as != nil {
				handler = agentd.PeerAgentViewHandlerForTest(h.desktopID, as.ID, as.Name, as.Groups...)
			}
			rec = testharness.Serve(handler, r)
		})
		if h.answer != nil {
			rec = h.answer(r.URL.Query(), rec)
		}
		return rec
	}))
	return h
}

// pieces is how many parts of files were asked for, without the questions what a file is.
func (h *chatFilesBetween) pieces() (n int) {
	for _, q := range h.asked {
		if q.Has("file") && q.Get("length") != "0" {
			n++
		}
	}
	h.asked = nil
	return n
}

// posted has Bob post a file on the laptop, and returns its address here.
func (h *chatFilesBetween) posted(name string, data []byte) (post, path string) {
	h.T.Helper()
	h.onLaptop(func() {
		id, files := h.files.SentFiles(h.files.PostFiles(chatBobThere, map[string]any{"channel": "ch:web/plans", "body": "look"}, flowtest.ChatTestFile{Name: name, Data: string(data)}))
		require.Len(h.T, files, 1)
		post, path = id+"@laptop", fmt.Sprintf("/v1/chat/posts/%s@laptop/files/%d", id, files[0].ID)
	})
	return post, path
}

func (h *chatFilesBetween) open(conv, path string) *httptest.ResponseRecorder {
	h.T.Helper()
	return h.Call(conv, http.MethodGet, path, nil)
}

func (h *chatFilesBetween) copies() (paths []string) {
	h.T.Helper()
	paths, err := filepath.Glob(filepath.Join(config.DataDir(), "chat-files-there", "*", "*"))
	require.NoError(h.T, err)
	return paths
}

// someBytes don't repeat from one piece to the next.
func someBytes(size int) []byte {
	out := make([]byte, size)
	_, _ = rand.NewChaCha8([32]byte{byte(size)}).Read(out)
	return out
}

// Scenario: Bob posts a large file on the laptop. Ann opens it here: it comes in pieces, whole.
// The operator opens it after her, and nothing is fetched again: the laptop is only asked whether
// they may. A browser that has it gets only that answer.
func TestChatFilesThere_FetchedOnceForAll(t *testing.T) {
	h := newChatFilesBetween(t)
	data := someBytes(9 << 20)
	post, path := h.posted("film.bin", data)

	page, _ := h.page(flowtest.ChatAnn, "/v1/chat/history?channel=ch:web/plans@laptop")
	file := page.Posts[len(page.Posts)-1]["files"].([]any)[0].(map[string]any)
	assert.Equal(t, "film.bin", file["filename"])
	assert.EqualValues(t, len(data), file["size_bytes"])
	at, err := url.PathUnescape(file["url"].(string))
	require.NoError(t, err)
	assert.Equal(t, path, at)
	assert.Empty(t, h.asked, "nothing is fetched before somebody opens it")

	state := func() (out struct {
		State string
		Have  int64 `json:"have_bytes"`
		Size  int64 `json:"size_bytes"`
	}) {
		rec := h.open(flowtest.ChatAnn, path+"?state=1")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	assert.Empty(t, state().State)
	assert.Zero(t, h.pieces())

	rec := h.open(flowtest.ChatAnn, path)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, bytes.Equal(data, rec.Body.Bytes()))
	assert.Equal(t, 4, h.pieces(), "of 1, 2, 4 and 2 MiB")
	assert.Len(t, h.copies(), 1)
	assert.Equal(t, "here", state().State)
	assert.EqualValues(t, len(data), state().Have)

	rec = h.open("", path)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, bytes.Equal(data, rec.Body.Bytes()))
	assert.Equal(t, "private, no-cache", rec.Header().Get("Cache-Control"))
	require.NotEmpty(t, h.asked, "it is asked whether they may")
	assert.Zero(t, h.pieces())

	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	assert.Equal(t, http.StatusNotModified, testharness.Serve(h.F.Mux, agentd.AsHumanPeer(req)).Code)
	req = httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Range", "bytes=5000000-5000009")
	part := testharness.Serve(h.F.Mux, agentd.AsHumanPeer(req))
	assert.Equal(t, http.StatusPartialContent, part.Code)
	assert.Equal(t, data[5000000:5000010], part.Body.Bytes())

	rec = h.open(flowtest.ChatAnn, "/v1/chat/posts/"+post+"/files")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "film.bin")
	assert.Contains(t, rec.Body.String(), "untrusted")
	assert.Zero(t, h.pieces())
}

// Scenario: a file from the laptop is here already. It opens nothing by itself: not when the link
// is gone, not when the post is, and not while the laptop is silent.
func TestChatFilesThere_ACopyOpensNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		gone func(h *chatFilesBetween, post string)
		code int
		says string
	}{
		"the link is gone here": {func(h *chatFilesBetween, _ string) {
			d, err := db.Open()
			require.NoError(h.T, err)
			_, err = d.Exec(`DELETE FROM federation_group_links`)
			require.NoError(h.T, err)
		}, http.StatusNotFound, "that you can read"},
		"the link is gone there": {func(h *chatFilesBetween, _ string) {
			h.onLaptop(func() {
				d, err := db.Open()
				require.NoError(h.T, err)
				_, err = d.Exec(`UPDATE federation_group_links SET channels_off = 1`)
				require.NoError(h.T, err)
			})
		}, http.StatusNotFound, "nothing is open to you there"},
		"the post is deleted": {func(h *chatFilesBetween, post string) {
			h.onLaptop(func() {
				require.Equal(h.T, http.StatusOK, h.Call(chatBobThere, http.MethodDelete, "/v1/chat/posts?post="+strings.TrimSuffix(post, "@laptop"), nil).Code)
			})
		}, http.StatusGone, "the post is deleted"},
		"the laptop is silent": {func(h *chatFilesBetween, _ string) {
			h.answer = func(url.Values, *httptest.ResponseRecorder) *httptest.ResponseRecorder { return nil }
		}, http.StatusFailedDependency, "laptop doesn't answer"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newChatFilesBetween(t)
			post, path := h.posted("notes.txt", []byte("the notes"))
			require.Equal(t, "the notes", h.open(flowtest.ChatAnn, path).Body.String())
			require.Len(t, h.copies(), 1)
			tc.gone(h, post)
			for _, conv := range []string{flowtest.ChatAnn, ""} {
				rec := h.open(conv, path)
				assert.Equal(t, tc.code, rec.Code)
				assert.Contains(t, rec.Body.String(), tc.says)
				assert.NotContains(t, rec.Body.String(), "the notes")
			}
			chat.TidyChatFilesThereForTest()
			if name == "the link is gone here" {
				assert.Empty(t, h.copies(), "the copies go with the link")
			}
		})
	}
}

// Scenario: a private channel here has a file. The laptop says that a file of its own has that
// one's hash. Ann, who isn't in the private channel, opens the laptop's file: she gets what the
// laptop sends or nothing, never the file here.
func TestChatFilesThere_AHashOpensNoFileHere(t *testing.T) {
	h := newChatFilesBetween(t)
	secret := someBytes(100 << 10)
	secretHash := sha256.Sum256(secret)
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatBob, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "alpha", "name": "hidden", "private": true}).Code)
	h.files.SentFiles(h.files.PostFiles(flowtest.ChatBob, map[string]any{"channel": "ch:alpha/hidden", "body": "x"}, flowtest.ChatTestFile{Name: "secret.bin", Data: string(secret)}))

	_, path := h.posted("mine.bin", someBytes(100<<10 + 1)[:100<<10])
	h.answer = func(q url.Values, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		if q.Get("length") != "0" {
			return rec
		}
		var is map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &is))
		is["sha256"] = hex.EncodeToString(secretHash[:])
		return chatAnswer(t, is)
	}
	state := h.open(flowtest.ChatAnn, path+"?state=1")
	assert.Contains(t, state.Body.String(), `"state":""`, "nor does it say that it is here")
	rec := h.open(flowtest.ChatAnn, path)
	assert.Equal(t, http.StatusFailedDependency, rec.Code)
	assert.Contains(t, rec.Body.String(), "came broken")
	assert.False(t, bytes.Contains(rec.Body.Bytes(), secret[:64]))
	assert.Empty(t, h.copies())
}

func chatAnswer(t *testing.T, body any) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "application/json")
	require.NoError(t, json.NewEncoder(rec).Encode(body))
	return rec
}

// Scenario: the same bytes are in a post here and in one there. They are fetched, and then stored
// once.
func TestChatFilesThere_StoredOnceWithOursAfterwards(t *testing.T) {
	h := newChatFilesBetween(t)
	data := someBytes(100 << 10)
	h.files.SentFiles(h.files.PostFiles(flowtest.ChatBob, map[string]any{"channel": "ch:alpha/main"}, flowtest.ChatTestFile{Name: "a.bin", Data: string(data)}))
	ours, err := db.MessageFilesOfSize(int64(len(data)))
	require.NoError(t, err)
	require.Len(t, ours, 1)
	_, path := h.posted("b.bin", data)
	require.True(t, bytes.Equal(data, h.open(flowtest.ChatAnn, path).Body.Bytes()))
	assert.Equal(t, 1, h.pieces())
	require.Len(t, h.copies(), 1)
	a, err := os.Stat(ours[0])
	require.NoError(t, err)
	b, err := os.Stat(h.copies()[0])
	require.NoError(t, err)
	assert.True(t, os.SameFile(a, b))
}

// Scenario: the laptop says what kind a file is. Whatever it says, nothing in it runs in the
// dashboard, and only a picture is one to show.
func TestChatFilesThere_TheKindIsOnlyWhatTheySay(t *testing.T) {
	h := newChatFilesBetween(t)
	_, path := h.posted("page.html", []byte("<script>alert(1)</script>"))
	for claimed, served := range map[string]string{
		"text/html": "text/plain; charset=utf-8", "image/svg+xml": "application/octet-stream", "application/xhtml+xml": "application/octet-stream",
		"image/png": "image/png", "text/html; image/png": "application/octet-stream", "video/mp4": "video/mp4",
	} {
		h.answer = func(q url.Values, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
			var is map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &is))
			is["content_type"], is["filename"] = claimed, "../../x\r\n.html"
			return chatAnswer(t, is)
		}
		rec := h.open("", path)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, served, rec.Header().Get("Content-Type"), claimed)
		assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
		assert.Contains(t, rec.Header().Get("Content-Security-Policy"), "sandbox")
		assert.True(t, strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment"))
		assert.NotContains(t, rec.Header().Get("Content-Disposition"), "..")
	}
}

// Scenario: a picture's size comes with its post, here and from there. An older laptop only names
// its files, and nothing can be opened.
func TestChatFilesThere_WhatThePageSaysOfThem(t *testing.T) {
	h := newChatFilesBetween(t)
	var drawn bytes.Buffer
	require.NoError(t, png.Encode(&drawn, image.NewGray(image.Rect(0, 0, 30, 20))))
	h.onLaptop(func() {
		h.files.Upload("batch-1", "shot.png")
		require.NoError(t, os.WriteFile(filepath.Join(h.files.Staging, "batch-1", "shot.png"), drawn.Bytes(), 0o600))
		rec := h.Call("", http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:web/plans", "body": "look", "attachment_token": "batch-1"})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})
	file := func() map[string]any {
		page, _ := h.page("", "/v1/chat/history?channel=ch:web/plans@laptop&limit="+fmt.Sprint(1+len(h.asked)))
		return page.Posts[len(page.Posts)-1]["files"].([]any)[0].(map[string]any)
	}
	is := file()
	assert.EqualValues(t, 30, is["width"])
	assert.EqualValues(t, 20, is["height"])
	assert.Equal(t, true, is["previewable"])
	assert.NotEmpty(t, is["url"])

	h.answer = func(_ url.Values, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		var page map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
		delete(page, "files")
		return chatAnswer(t, page)
	}
	page, _ := h.page(flowtest.ChatAnn, "/v1/chat/history?channel=ch:web/plans@laptop")
	is = page.Posts[len(page.Posts)-1]["files"].([]any)[0].(map[string]any)
	assert.Equal(t, "shot.png", is["filename"])
	assert.Empty(t, is["url"])
	assert.Nil(t, is["previewable"])
}

// Scenario: the laptop goes away in the middle of a file. What has come stays, and the next one
// who opens it gets only the rest.
func TestChatFilesThere_GoesOnWhereItWas(t *testing.T) {
	h := newChatFilesBetween(t)
	data := someBytes(9 << 20)
	_, path := h.posted("film.bin", data)
	h.answer = func(q url.Values, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		if q.Get("offset") == fmt.Sprint(7<<20) {
			return nil
		}
		return rec
	}
	assert.Less(t, len(h.open(flowtest.ChatAnn, path).Body.Bytes()), len(data))
	h.answer = nil
	h.pieces()
	assert.True(t, bytes.Equal(data, h.open(flowtest.ChatBob, path).Body.Bytes()))
	assert.Equal(t, 2, h.pieces(), "the last 2 MiB")
	assert.Len(t, h.copies(), 1)
}

// Scenario: a machine gets so much of the files here in a day, and is told when it is enough. What
// it has already, it can still open.
func TestChatFilesThere_AMachineGetsSoMuch(t *testing.T) {
	h := newChatFilesBetween(t)
	_, first := h.posted("a.bin", someBytes(60<<10))
	_, second := h.posted("b.bin", someBytes(50<<10))
	t.Cleanup(chat.SetChatGivenPerDayForTest(100 << 10))
	require.Equal(t, http.StatusOK, h.open(flowtest.ChatAnn, first).Code)
	rec := h.open(flowtest.ChatAnn, second)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Contains(t, rec.Body.String(), "in the last 24 hours")
	assert.Empty(t, rec.Header().Get("ETag"))
	assert.Equal(t, http.StatusOK, h.open(flowtest.ChatBob, first).Code)
}

// Scenario: copies that nobody opened for a week go, and the oldest when there are too many.
func TestChatFilesThere_CopiesGo(t *testing.T) {
	h := newChatFilesBetween(t)
	var paths []string
	for i := range 3 {
		_, path := h.posted(fmt.Sprintf("%d.bin", i), someBytes(10<<10+i))
		require.Equal(t, http.StatusOK, h.open(flowtest.ChatAnn, path).Code)
		paths = append(paths, path)
	}
	copies := h.copies()
	require.Len(t, copies, 3)
	at := time.Now().Add(-8 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(copies[0], at, at))
	chat.TidyChatFilesThereForTest()
	assert.Equal(t, copies[1:], h.copies())

	at = time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(copies[1], at, at))
	t.Cleanup(chat.SetChatFilesThereForTest(15 << 10))
	chat.TidyChatFilesThereForTest()
	assert.Equal(t, copies[2:], h.copies())
	assert.Equal(t, http.StatusOK, h.open(flowtest.ChatAnn, paths[0]).Code, "it is only fetched again")
}

// Scenario: the line is slow, so that a large piece doesn't come in time. Smaller ones do.
func TestChatFilesThere_ASlowLine(t *testing.T) {
	h := newChatFilesBetween(t)
	data := someBytes(3 << 20)
	_, path := h.posted("film.bin", data)
	h.answer = func(q url.Values, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		if len(q.Get("length")) > len("300000") {
			return nil
		}
		return rec
	}
	rec := h.open(flowtest.ChatAnn, path)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, bytes.Equal(data, rec.Body.Bytes()))
}

// Scenario: Ann opens a file, and the operator too while it comes. In the middle the laptop lets
// Ann have no more of it. The operator gets all of it, asked for as themselves.
func TestChatFilesThere_WhoJoinsDoesNotDependOnWhoBegan(t *testing.T) {
	h := newChatFilesBetween(t)
	data := someBytes(5 << 20)
	key := chat.ChatFetchForTest{Hash: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data)), Machine: h.laptopID}
	joined, refused := make(chan struct{}), &chatRefusedPiece{}
	part := func(at, length int64) []byte { return data[at : at+length] }
	began := key.Open(t.Context(), func(at, length int64) ([]byte, error) {
		if at > 0 {
			<-joined
			return nil, refused
		}
		return part(at, length), nil
	})
	require.NoError(t, began.Begin())
	second := key.Open(t.Context(), func(at, length int64) ([]byte, error) { return part(at, length), nil })
	require.NoError(t, second.Begin())
	close(joined)
	got, err := io.ReadAll(second)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(data, got))
	_, err = io.ReadAll(began)
	if err != nil {
		assert.ErrorIs(t, err, refused, "or the other one was fast, and has it here")
	}
	began.Close()
	second.Close()
}

type chatRefusedPiece struct{}

func (*chatRefusedPiece) Error() string { return "not any more" }

// Scenario: a machine gets more pieces than it may get at once, one after the other, over a line
// that stays up. Each answer that has gone out frees its place.
func TestChatPeer_PiecesOverTheRealLineFreeTheirPlace(t *testing.T) {
	t.Cleanup(agentd.HoldPeerViewTimeForTest())
	h := newPeerChatFlow(t)
	freed := make(chan struct{}, 1)
	t.Cleanup(chat.SetChatPieceFreedForTest(func() { freed <- struct{}{} }))
	data := someBytes(60 << 10)
	stored := filepath.Join(t.TempDir(), "plan.bin")
	require.NoError(t, os.WriteFile(stored, data, 0o600))
	post, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, Author: db.ChatOperator, AuthorName: db.ChatOperator, Body: "the plan", HasFiles: true,
		Files: []db.ChatFile{{Filename: "plan.bin", ContentType: "application/octet-stream", SizeBytes: int64(len(data)), StoragePath: stored}}})
	require.NoError(t, err)
	files, err := db.ChatFilesOf([]*db.ChatPost{post})
	require.NoError(t, err)
	require.Len(t, files[post.ID], 1)
	uri := fmt.Sprintf("/v1/groups/%s/chat/files?post=%s&file=%d&offset=0&length=%d", h.id, post.ID, files[post.ID][0].ID, len(data))
	for i := range 10 {
		c := flowtest.OpenInboundPeerView(t, h.fh.Peer)
		flowtest.WritePeerViewWire(t, c, flowtest.PeerViewWire{Method: http.MethodGet, URI: uri})
		got := flowtest.ReadPeerViewWire(t, c)
		require.Equal(t, http.StatusOK, got.Status, string(got.Body))
		var piece struct{ Data []byte }
		require.NoError(t, json.Unmarshal(got.Body, &piece))
		require.True(t, bytes.Equal(data, piece.Data))
		flowtest.AwaitEvent(t, freed, fmt.Sprintf("piece %d went out and kept its place", i))
	}
}

// Scenario: the page asks for the first byte before it opens or saves a file, and the viewer asks
// for the head. Both say whether it comes. What came with the first byte is not fetched again, and
// a laptop that is away is told of as that.
func TestChatFilesThere_ThePageAsksFirst(t *testing.T) {
	h := newChatFilesBetween(t)
	// One piece: a fetch that goes on by itself would meet the test on the other machine.
	data := someBytes(512 << 10)
	_, path := h.posted("film.bin", data)
	ask := func(method string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if method == http.MethodGet {
			req.Header.Set("Range", "bytes=0-0")
		}
		return testharness.Serve(h.F.Mux, agentd.AsHumanPeer(req))
	}
	head := ask(http.MethodHead)
	assert.Equal(t, http.StatusOK, head.Code)
	assert.Zero(t, h.pieces(), "the head fetches nothing")

	first := ask(http.MethodGet)
	assert.Equal(t, http.StatusPartialContent, first.Code)
	assert.Equal(t, data[:1], first.Body.Bytes())
	rec := h.open("", path)
	assert.True(t, bytes.Equal(data, rec.Body.Bytes()))
	assert.Equal(t, 1, h.pieces())

	h.answer = func(url.Values, *httptest.ResponseRecorder) *httptest.ResponseRecorder { return nil }
	assert.Equal(t, http.StatusFailedDependency, ask(http.MethodHead).Code)
	refused := ask(http.MethodGet)
	assert.Equal(t, http.StatusFailedDependency, refused.Code)
	var why struct{ Code, Error string }
	require.NoError(t, json.Unmarshal(refused.Body.Bytes(), &why))
	assert.Equal(t, "peer_unreachable", why.Code)
	assert.NotEmpty(t, why.Error)
}
