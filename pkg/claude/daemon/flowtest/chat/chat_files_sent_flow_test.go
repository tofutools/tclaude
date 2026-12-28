package chat_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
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

// chatFilesSent are two machines, and what this one sends the laptop.
type chatFilesSent struct {
	*chatFilesBetween
	// sent are the bytes of the pieces, offers and posts how often each was sent.
	sent, offers, posts int
	// fail changes what comes back, or loses it with nil.
	fail func(r *http.Request, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder
	// lose says of a request that it doesn't arrive.
	lose func(r *http.Request) bool
}

func newChatFilesSent(t *testing.T) *chatFilesSent {
	h := &chatFilesSent{chatFilesBetween: newChatFilesBetween(t)}
	chat.ResetChatPeerLimitsForTest()
	// In the request: the two machines take turns with HOME.
	t.Cleanup(chat.SetChatSendingRunForTest(func(run func()) { run() }))
	t.Cleanup(flowtest.SetChatMachine(func(_ string, as *proto.PeerViewAgent, r *http.Request) (rec *httptest.ResponseRecorder) {
		size := max(0, int(r.ContentLength))
		if h.lose != nil && h.lose(r) {
			return nil
		}
		h.onLaptop(func() {
			handler := agentd.PeerViewHandler(h.desktopID)
			if as != nil {
				handler = agentd.PeerAgentViewHandlerForTest(h.desktopID, as.ID, as.Name, as.Groups...)
			}
			rec = testharness.Serve(handler, r)
		})
		if r.Method == http.MethodPost {
			switch {
			case strings.HasSuffix(r.URL.Path, "/chat/files/piece"):
				h.sent += size
			case strings.HasSuffix(r.URL.Path, "/chat/files"):
				h.offers++
			case strings.HasSuffix(r.URL.Path, "/chat/posts"):
				h.posts++
			}
		}
		if h.fail != nil {
			return h.fail(r, rec)
		}
		return rec
	}))
	return h
}

func (h *chatFilesSent) send(conv, key string, files ...flowtest.ChatTestFile) *httptest.ResponseRecorder {
	h.T.Helper()
	return h.files.PostFiles(conv, map[string]any{"channel": "ch:web/plans@laptop", "body": "look", "key": key}, files...)
}

// there are the files on posts at the laptop.
func (h *chatFilesSent) there() (files []db.ChatFile) {
	h.T.Helper()
	h.onLaptop(func() {
		var err error
		files, err = db.ListAllChatFiles()
		require.NoError(h.T, err)
	})
	return files
}

// Scenario: Ann posts two files in the laptop's channel. They are there with the post, whole, and
// she opens hers without fetching it. The same file again is not sent again, and stored once.
func TestChatFilesSent_WithThePost(t *testing.T) {
	h := newChatFilesSent(t)
	film := string(someBytes(1<<20 + 5))
	id, files := h.files.SentFiles(h.send(flowtest.ChatAnn, "one", flowtest.ChatTestFile{Name: "film.bin", Data: film}, flowtest.ChatTestFile{Name: "empty.txt", Data: ""}))
	require.Len(t, files, 2)
	assert.True(t, strings.HasSuffix(id, "@laptop"), id)
	assert.Equal(t, len(film), h.sent)
	there := h.there()
	require.Len(t, there, 2)
	assert.Equal(t, []string{"film.bin", "empty.txt"}, []string{there[0].Filename, there[1].Filename})
	stored, err := os.ReadFile(there[0].StoragePath)
	require.NoError(t, err)
	assert.True(t, film == string(stored), "whole")

	rec := h.open(flowtest.ChatAnn, fmt.Sprintf("/v1/chat/posts/%s/files/%d", id, files[0].ID))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, film == rec.Body.String())
	assert.Zero(t, h.pieces(), "it is here from sending")

	again, _ := h.files.SentFiles(h.send(flowtest.ChatAnn, "one", flowtest.ChatTestFile{Name: "film.bin", Data: film}, flowtest.ChatTestFile{Name: "empty.txt", Data: ""}))
	assert.Equal(t, id, again, "the same key is the same post")
	next, _ := h.files.SentFiles(h.send("", "two", flowtest.ChatTestFile{Name: "the film.bin", Data: film}))
	assert.NotEqual(t, id, next)
	assert.Equal(t, len(film), h.sent, "not sent again")
	there = h.there()
	require.Len(t, there, 3)
	a, err := os.Stat(there[0].StoragePath)
	require.NoError(t, err)
	b, err := os.Stat(there[2].StoragePath)
	require.NoError(t, err)
	assert.True(t, os.SameFile(a, b), "stored once")
}

// Scenario: the line breaks in the middle. Nothing is posted; the second try sends only the rest.
func TestChatFilesSent_GoesOnAfterABreak(t *testing.T) {
	h := newChatFilesSent(t)
	film := string(someBytes(2 << 20))
	h.fail = func(r *http.Request, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		if r.URL.Query().Get("offset") == fmt.Sprint(1<<20) {
			return nil
		}
		return rec
	}
	rec := h.send(flowtest.ChatAnn, "one", flowtest.ChatTestFile{Name: "film.bin", Data: film})
	require.NotEqual(t, http.StatusOK, rec.Code)
	assert.Empty(t, h.there())
	assert.Zero(t, h.posts)
	h.fail, h.sent = nil, 0
	_, files := h.files.SentFiles(h.send(flowtest.ChatAnn, "one", flowtest.ChatTestFile{Name: "film.bin", Data: film}))
	require.Len(t, files, 1)
	assert.LessOrEqual(t, h.sent, 1<<20, "only what is missing")
	assert.Len(t, h.there(), 1)
}

// slowLine lets so many bytes a second through, by a clock of its own. What takes longer than a
// request may is lost. It returns the sizes of the pieces that were tried.
func (h *chatFilesSent) slowLine(perSecond *int64) *[]int64 {
	h.T.Helper()
	now, tried := time.Now(), &[]int64{}
	h.T.Cleanup(chat.SetChatLineClockForTest(func() time.Time { return now }))
	h.lose = func(r *http.Request) bool {
		took := time.Duration(r.ContentLength*4/3) * time.Second / time.Duration(*perSecond)
		if strings.HasSuffix(r.URL.Path, "/chat/files/piece") {
			*tried = append(*tried, r.ContentLength)
		}
		now = now.Add(min(took, 15*time.Second))
		return took > 15*time.Second
	}
	return tried
}

// Scenario: the line takes 20 KB a second, too few for a piece of 512 KiB. The pieces get smaller
// until they come through. Then the line is fast, and they grow again.
func TestChatFilesSent_ASlowLine(t *testing.T) {
	h := newChatFilesSent(t)
	film := string(someBytes(3 << 20))
	speed := int64(20_000)
	tried := h.slowLine(&speed)
	h.fail = func(_ *http.Request, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		if h.sent >= 1<<20 {
			speed = 100_000_000
		}
		return rec
	}
	_, files := h.files.SentFiles(h.send(flowtest.ChatAnn, "one", flowtest.ChatTestFile{Name: "film.bin", Data: film}))
	require.Len(t, files, 1)
	assert.Equal(t, []int64{512 << 10, 128 << 10, 128 << 10}, (*tried)[:3], "one was too large for the line")
	assert.Contains(t, (*tried)[3:], int64(512<<10), "it is fast again")
	assert.Equal(t, len(film), h.sent, "nothing twice")
	there := h.there()
	require.Len(t, there, 1)
	stored, err := os.ReadFile(there[0].StoragePath)
	require.NoError(t, err)
	assert.True(t, film == string(stored), "whole")
}

// Scenario: a piece arrives, but its answer takes too long. The next try is smaller. The laptop
// has the first one already, and nothing of it twice.
func TestChatFilesSent_AnAnswerIsLost(t *testing.T) {
	h := newChatFilesSent(t)
	film := string(someBytes(2 << 20))
	now, lost := time.Now(), 0
	t.Cleanup(chat.SetChatLineClockForTest(func() time.Time { return now }))
	h.fail = func(r *http.Request, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		if lost == 0 && r.URL.Query().Get("offset") == fmt.Sprint(512<<10) {
			lost++
			now = now.Add(15 * time.Second)
			return nil
		}
		return rec
	}
	_, files := h.files.SentFiles(h.send(flowtest.ChatAnn, "one", flowtest.ChatTestFile{Name: "film.bin", Data: film}))
	require.Len(t, files, 1)
	assert.Equal(t, 1, lost)
	assert.Equal(t, len(film)+128<<10, h.sent, "only the smaller try came for nothing")
	there := h.there()
	require.Len(t, there, 1)
	stored, err := os.ReadFile(there[0].StoragePath)
	require.NoError(t, err)
	assert.True(t, film == string(stored), "whole")
}

// Scenario: two files take more than an hour, longer than the laptop keeps what waits for its
// post. They are offered again on the way, and both are there in the end, each sent once.
func TestChatFilesSent_LongerThanTheyAreKept(t *testing.T) {
	h := newChatFilesSent(t)
	first, second := string(someBytes(100<<10)), string(someBytes(8<<20))
	// Few pieces that take long, since each costs this test two databases to open.
	const took = 4 * time.Minute
	now, all := time.Now(), time.Duration(0)
	t.Cleanup(chat.SetChatLineClockForTest(func() time.Time { return now }))
	h.lose = func(r *http.Request) bool {
		now, all = now.Add(took), all+took
		h.onLaptop(func() {
			// What waits there gets as much older, and the laptop clears up.
			waiting, err := filepath.Glob(filepath.Join(config.DataDir(), "chat-files-on-the-way", "in", "*", "*"))
			require.NoError(t, err)
			for _, path := range waiting {
				info, err := os.Stat(path)
				require.NoError(t, err)
				at := info.ModTime().Add(-took)
				require.NoError(t, os.Chtimes(path, at, at))
			}
			chat.TidyChatFilesOnTheWayForTest()
		})
		return false
	}
	_, files := h.files.SentFiles(h.send(flowtest.ChatAnn, "one", flowtest.ChatTestFile{Name: "a.bin", Data: first}, flowtest.ChatTestFile{Name: "b.bin", Data: second}))
	require.Len(t, files, 2)
	assert.Greater(t, all, time.Hour)
	assert.Equal(t, len(first)+len(second), h.sent, "each once")
	assert.Len(t, h.there(), 2)
}

// Scenario: the laptop refuses the files when they are offered again on the way, as it has taken
// many offers just now. What is on its way goes on.
func TestChatFilesSent_OfferedAgainAndRefused(t *testing.T) {
	h := newChatFilesSent(t)
	film := string(someBytes(4 << 20))
	speed := int64(3_000)
	h.slowLine(&speed)
	h.fail = func(r *http.Request, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		if h.offers < 2 || !strings.HasSuffix(r.URL.Path, "/chat/files") {
			return rec
		}
		out := httptest.NewRecorder()
		out.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprint(out, `{"code":"machine_limited","error":"your machine asks too often"}`)
		return out
	}
	_, files := h.files.SentFiles(h.send(flowtest.ChatAnn, "one", flowtest.ChatTestFile{Name: "film.bin", Data: film}))
	require.Len(t, files, 1)
	assert.Greater(t, h.offers, 2)
	assert.Less(t, h.offers, 20, "once a minute, not with each piece")
	assert.Equal(t, len(film), h.sent)
}

// Scenario: another post sends the same file, in smaller pieces, and is always a bit ahead. The
// laptop has more after each piece, only less than was sent. That is no machine that holds it up.
func TestChatFilesSent_AnotherPostSendsTheSameFile(t *testing.T) {
	h := newChatFilesSent(t)
	const size = 2 << 20
	have := 0
	h.fail = func(r *http.Request, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		if !strings.HasSuffix(r.URL.Path, "/chat/files/piece") {
			return rec
		}
		have += 128 << 10
		out := httptest.NewRecorder()
		_, _ = fmt.Fprintf(out, `{"have":%d}`, have)
		return out
	}
	_ = h.send(flowtest.ChatAnn, "one", flowtest.ChatTestFile{Name: "film.bin", Data: string(someBytes(size))})
	assert.GreaterOrEqual(t, have, size, "it went on to the end")
}

// Scenario: the page sends a post with files and asks how far it is, by the key.
func TestChatFilesSent_LaterTellsHowFar(t *testing.T) {
	h := newChatFilesSent(t)
	type sending struct {
		State string
		Sent  int64 `json:"sent_bytes"`
		Size  int64 `json:"size_bytes"`
		Post  struct{ ID string }
	}
	ask := func() (is sending) {
		rec := h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/sending?key=k", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &is))
		return is
	}
	var during []sending
	h.fail = func(r *http.Request, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		if strings.HasSuffix(r.URL.Path, "/chat/posts") {
			during = append(during, ask())
		}
		return rec
	}
	var run func()
	t.Cleanup(chat.SetChatSendingRunForTest(func(f func()) { run = f }))
	rec := h.files.PostFiles(flowtest.ChatAnn, map[string]any{"channel": "ch:web/plans@laptop", "body": "look", "key": "k", "later": true}, flowtest.ChatTestFile{Name: "a.txt", Data: "abc"})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	require.NotNil(t, run)
	run() // the answer is out
	assert.Equal(t, []sending{{State: "sending", Sent: 3, Size: 3}}, during)
	is := ask()
	assert.Equal(t, "sent", is.State)
	assert.Equal(t, []int64{3, 3}, []int64{is.Sent, is.Size})
	assert.True(t, strings.HasSuffix(is.Post.ID, "@laptop"), is.Post.ID)
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/sending?key=k", nil).Code, "only whose it is")
}

// Scenario: what is over a limit there, or not hers to post, is refused before anything is sent.
func TestChatFilesSent_RefusedBeforeAnythingIsSent(t *testing.T) {
	h := newChatFilesSent(t)
	restore := chat.SetChatFilesTakenForTest(100, 1<<30)
	rec := h.send(flowtest.ChatAnn, "kept", flowtest.ChatTestFile{Name: "a.bin", Data: string(someBytes(101))})
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	restore()
	restore = chat.SetChatFilesTakenForTest(1<<30, 100)
	rec = h.send(flowtest.ChatAnn, "day", flowtest.ChatTestFile{Name: "a.bin", Data: string(someBytes(101))})
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	restore()
	assert.NotEqual(t, http.StatusOK, h.send(flowtest.ChatEve, "eve", flowtest.ChatTestFile{Name: "a.bin", Data: "x"}).Code)
	many := make([]flowtest.ChatTestFile, 21)
	for i := range many {
		many[i] = flowtest.ChatTestFile{Name: fmt.Sprintf("%d.txt", i), Data: "x"}
	}
	assert.NotEqual(t, http.StatusOK, h.send(flowtest.ChatAnn, "many", many...).Code)
	assert.Zero(t, h.sent)
	assert.Zero(t, h.posts)
	assert.Empty(t, h.there())
}

// What another machine says of its files: a file here is not found by its hash, a piece of one that
// is not awaited is not taken, nor one whose bytes are not what it said.
func TestChatFilesSent_WhatHomeTakes(t *testing.T) {
	h := newChatFilesSent(t)
	secret := string(someBytes(100 << 10))
	hash := sha256Hex([]byte(secret))
	h.onLaptop(func() {
		h.files.SentFiles(h.files.PostFiles(chatBobThere, map[string]any{"channel": "ch:web/plans", "body": "mine"}, flowtest.ChatTestFile{Name: "mine.bin", Data: secret}))
		as := agentd.PeerViewHandler(h.desktopID)
		var group string
		{
			g, err := db.GetAgentGroupByName("web")
			require.NoError(t, err)
			group, err = db.FederationGroupIdentity(g.ID)
			require.NoError(t, err)
		}
		post := func(route string, body any) *httptest.ResponseRecorder {
			return testharness.Serve(as, testharness.JSONRequest(t, http.MethodPost, "/v1/groups/"+group+"/chat/"+route, body))
		}
		file := map[string]any{"name": "x.bin", "size": len(secret), "sha256": hash}
		piece := func(data string, offset int) *httptest.ResponseRecorder {
			q := url.Values{"sha256": {hash}, "size": {fmt.Sprint(len(secret))}, "offset": {fmt.Sprint(offset)}}
			return testharness.Serve(as, httptest.NewRequest(http.MethodPost, "http://peer/v1/groups/"+group+"/chat/files/piece?"+q.Encode(), strings.NewReader(data)))
		}
		assert.Equal(t, http.StatusConflict, piece(secret, 0).Code, "not awaited")
		rec := post("files", map[string]any{"channel": "plans", "files": []any{file}})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.JSONEq(t, `{"have":[0]}`, rec.Body.String(), "it learns nothing of Bob's equal file")
		rec = post("posts", map[string]any{"channel": "plans", "body": "x", "files": []any{file}})
		assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
		rec = piece(strings.Repeat("x", len(secret)), 0)
		assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
		assert.Equal(t, http.StatusConflict, piece(secret, 0).Code, "it is to be offered again")
		for _, bad := range []map[string]any{
			{"name": "x", "size": 1, "sha256": "../../x"}, {"name": "x", "size": -1, "sha256": hash}, {"name": "x", "size": int64(1) << 40, "sha256": hash}, {"name": "", "size": 1, "sha256": hash},
		} {
			assert.Equal(t, http.StatusBadRequest, post("files", map[string]any{"channel": "plans", "files": []any{bad}}).Code, "%v", bad)
		}
	})
	assert.Len(t, h.there(), 1, "only Bob's")
}

// What came for a post that did not come goes after an hour.
func TestChatFilesSent_WhatIsLeftGoes(t *testing.T) {
	h := newChatFilesSent(t)
	staged := func() []string {
		files, err := filepath.Glob(filepath.Join(config.DataDir(), "chat-files-on-the-way", "in", "*", "*"))
		require.NoError(t, err)
		return files
	}
	h.onLaptop(func() {
		dir := filepath.Join(config.DataDir(), "chat-files-on-the-way", "in", h.desktopID)
		require.NoError(t, os.MkdirAll(dir, 0o700))
		for name, age := range map[string]time.Duration{"old": 2 * time.Hour, "new": time.Minute} {
			path := filepath.Join(dir, name)
			require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
			at := time.Now().Add(-age)
			require.NoError(t, os.Chtimes(path, at, at))
		}
		chat.TidyChatFilesOnTheWayForTest()
		require.Len(t, staged(), 1)
		assert.Equal(t, "new", filepath.Base(staged()[0]))
	})
}

// Scenario: the laptop's tclaude is older and knows nothing of files. That is what Ann reads.
func TestChatFilesSent_AnOlderMachine(t *testing.T) {
	h := newChatFilesSent(t)
	h.fail = func(r *http.Request, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		if strings.HasSuffix(r.URL.Path, "/chat/files") {
			out := httptest.NewRecorder()
			out.WriteHeader(http.StatusNotFound)
			_, _ = out.WriteString(`{"code":"not_found","error":"object not found"}`)
			return out
		}
		if r.Method == http.MethodGet {
			out := httptest.NewRecorder()
			var page map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
			delete(page, "files")
			require.NoError(t, json.NewEncoder(out).Encode(page))
			return out
		}
		return rec
	}
	rec := h.send(flowtest.ChatAnn, "one", flowtest.ChatTestFile{Name: "a.txt", Data: "abc"})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "takes no files yet")
	assert.Zero(t, h.posts)
}

// Scenario: while Ann's first file goes there, her second one goes away there: Bob had posted the
// same one, or it waited too long. It is offered again, and the post arrives.
func TestChatFilesSent_AFileThatWentIsOfferedAgain(t *testing.T) {
	h := newChatFilesSent(t)
	gone := false
	h.fail = func(r *http.Request, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		if strings.HasSuffix(r.URL.Path, "/chat/files/piece") && !gone {
			gone = true
			h.onLaptop(func() {
				left, err := filepath.Glob(filepath.Join(config.DataDir(), "chat-files-on-the-way", "in", "*", "*.partial"))
				require.NoError(t, err)
				require.Len(t, left, 1)
				require.NoError(t, os.Remove(left[0]))
			})
		}
		return rec
	}
	_, files := h.files.SentFiles(h.send(flowtest.ChatAnn, "one", flowtest.ChatTestFile{Name: "a.bin", Data: "abc"}, flowtest.ChatTestFile{Name: "b.bin", Data: "defg"}))
	assert.Len(t, files, 2)
	assert.Equal(t, 2, h.offers)
	assert.Equal(t, len("abc")+2*len("defg"), h.sent, "the first is not sent again")
	assert.Len(t, h.there(), 2)
}

// Scenario: the laptop claims a byte of progress for each piece. The sending gives up.
func TestChatFilesSent_AMachineThatHoldsItUp(t *testing.T) {
	h := newChatFilesSent(t)
	pieces := 0
	h.fail = func(r *http.Request, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		if !strings.HasSuffix(r.URL.Path, "/chat/files/piece") {
			return rec
		}
		pieces++
		out := httptest.NewRecorder()
		_, _ = fmt.Fprintf(out, `{"have":%d}`, pieces)
		return out
	}
	assert.NotEqual(t, http.StatusOK, h.send(flowtest.ChatAnn, "one", flowtest.ChatTestFile{Name: "a.bin", Data: string(someBytes(100 << 10))}).Code)
	assert.LessOrEqual(t, pieces, 4)
	assert.Zero(t, h.posts)
}

func sha256Hex(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
