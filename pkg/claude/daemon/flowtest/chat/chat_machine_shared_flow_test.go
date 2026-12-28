package chat_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// chatSharedFlow is Bob's machine with a count of what it is asked, and a clock.
func newChatSharedFlow(t *testing.T, answer func(r *http.Request) (status int, body string)) (h *chatThereFlow, asked *atomic.Int64, pass func(time.Duration)) {
	t.Helper()
	h = newChatThereFlow(t)
	asked = &atomic.Int64{}
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	t.Cleanup(chat.SetChatSharedForTest(5 * time.Second))
	t.Cleanup(agentd.SetNoticeClockForTest(func() time.Time { return time.Unix(0, clock.Load()) }, func(time.Duration, func()) {}))
	t.Cleanup(flowtest.SetChatMachine(func(_ string, _ *proto.PeerViewAgent, r *http.Request) *httptest.ResponseRecorder {
		asked.Add(1)
		status, body := answer(r)
		if status == 0 {
			return nil
		}
		rec := httptest.NewRecorder()
		rec.WriteHeader(status)
		_, _ = rec.WriteString(body)
		return rec
	}))
	return h, asked, func(d time.Duration) { clock.Add(int64(d)) }
}

const sharedPage = `{"channel":{"id":"` + thereChannel + `","kind":"topic","name":"plans"},"posts":[]}`

// Scenario: the operator has a channel of Bob's machine open in several windows. The same page is
// asked for once in five seconds, another page by itself, and after a post of theirs at once.
func TestChatMachineShared_OneReadingForAllWindows(t *testing.T) {
	status := http.StatusOK
	h, asked, pass := newChatSharedFlow(t, func(r *http.Request) (int, string) {
		if r.Method == http.MethodPost {
			return http.StatusOK, `{"id":"po_0000000000ff","thread":"` + thereRoot + `","channel_id":"` + thereChannel + `","channel_name":"plans","kind":"topic","seq":9,"created":true}`
		}
		return status, sharedPage
	})
	const page = "/v1/chat/history?channel=" + thereChannel + "@bob"
	read := func(path string, want int) {
		t.Helper()
		rec := h.operatorAsks(http.MethodGet, path, nil)
		require.Equal(t, want, rec.Code, rec.Body.String())
	}
	count := func(want int64, why string) {
		t.Helper()
		assert.EqualValues(t, want, asked.Swap(0), why)
	}
	var windows sync.WaitGroup
	for range 4 {
		windows.Go(func() { h.operatorAsks(http.MethodGet, page, nil) })
	}
	windows.Wait()
	read(page, http.StatusOK)
	count(1, "all windows at once, and one a little later")
	read(page+"&limit=5", http.StatusOK)
	count(1, "another page")
	pass(6 * time.Second)
	read(page, http.StatusOK)
	count(1, "after a while")

	rec := h.operatorAsks(http.MethodPost, "/v1/chat/posts", map[string]any{"thread": thereRoot + "@bob", "body": "hi"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	count(1, "the post")
	read(page, http.StatusOK)
	count(1, "their own post is to be in it")

	for range 2 {
		agent := testharness.Serve(h.fh.F.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodGet, page, nil), h.carl))
		require.Equal(t, http.StatusOK, agent.Code, agent.Body.String())
	}
	count(2, "an agent asks for itself")

	h.exec(`UPDATE federation_group_links SET local_state = 'revoked' WHERE direction = 'out'`)
	read(page, http.StatusNotFound)
	count(0, "a closed link opens nothing, also not what was read before")
	h.exec(`UPDATE federation_group_links SET local_state = 'active' WHERE direction = 'out'`)

	pass(6 * time.Second)
	status = http.StatusTooManyRequests
	read(page, http.StatusFailedDependency)
	read(page, http.StatusFailedDependency)
	count(2, "a refusal is not kept")
}

// Scenario: Bob's machine goes silent. The operator still gets its channels as they were, with the
// time, an agent does not, and they are gone when the link closes or nothing is open any more.
func TestChatMachineShared_TheLastListOfASilentMachine(t *testing.T) {
	status, body := http.StatusOK, `{"channels":[{"id":"`+thereChannel+`","kind":"topic","group":"counterslop","name":"plans"}]}`
	h, _, pass := newChatSharedFlow(t, func(*http.Request) (int, string) { return status, body })
	type silent struct {
		Code     string
		Groups   []string
		Channels []struct{ ID string }
		AsOf     string `json:"as_of"`
	}
	list := func(agent bool) (channels int, out []silent) {
		t.Helper()
		pass(6 * time.Second)
		r := testharness.JSONRequest(t, http.MethodGet, "/v1/chat/channels?machines=only", nil)
		if agent {
			r = agentd.AsAgentPeer(r, h.carl)
		} else {
			r = agentd.AsHumanPeer(r)
		}
		rec := testharness.Serve(h.fh.F.Mux, r)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var answer struct {
			Channels []any
			Silent   []silent `json:"machines_silent"`
		}
		testharness.DecodeJSON(t, rec, &answer)
		return len(answer.Channels), answer.Silent
	}
	n, none := list(false)
	require.Equal(t, 1, n)
	require.Empty(t, none)

	status = 0
	for range 2 {
		n, out := list(false)
		assert.Zero(t, n)
		require.Len(t, out, 1)
		assert.Equal(t, "peer_unreachable", out[0].Code)
		require.Len(t, out[0].Channels, 1)
		assert.Equal(t, thereChannel+"@bob", out[0].Channels[0].ID)
		assert.NotEmpty(t, out[0].AsOf)
	}
	_, out := list(true)
	require.Len(t, out, 1)
	assert.Empty(t, out[0].Channels, "not for an agent")
	assert.Empty(t, out[0].AsOf)

	h.exec(`UPDATE federation_group_links SET local_state = 'revoked' WHERE direction = 'out'`)
	_, out = list(false)
	assert.Empty(t, out)
	h.exec(`UPDATE federation_group_links SET local_state = 'active' WHERE direction = 'out'`)
	_, out = list(false)
	require.Len(t, out, 1)
	assert.Empty(t, out[0].Channels, "it went with the link")

	status = http.StatusOK
	list(false)
	status, body = http.StatusNotFound, `{"code":"not_found","error":"object not found"}`
	_, out = list(false)
	require.Len(t, out, 1)
	assert.Equal(t, "not_found", out[0].Code)
	assert.Empty(t, out[0].Channels)
	status = 0
	_, out = list(false)
	require.Len(t, out, 1)
	assert.Empty(t, out[0].Channels, "what was closed does not come back")
}

// Scenario: Bob's machine is slow. The window that asked first is closed, and another one still gets
// that answer. What was being read while the operator posted is not given to who asks after the
// post. Nothing is asked for somebody who is gone already.
func TestChatMachineShared_WhileItIsRead(t *testing.T) {
	started, answer := make(chan struct{}, 10), make(chan struct{})
	h, asked, _ := newChatSharedFlow(t, func(r *http.Request) (int, string) {
		if r.Method == http.MethodPost {
			return http.StatusOK, `{"id":"po_0000000000ff","thread":"` + thereRoot + `","channel_id":"` + thereChannel + `","channel_name":"plans","kind":"topic","seq":9,"created":true}`
		}
		started <- struct{}{}
		<-answer
		return http.StatusOK, sharedPage
	})
	const page = "/v1/chat/history?channel=" + thereChannel + "@bob"
	// read asks in the background. gone is for the window that is closed.
	read := func(path string) (status chan int, gone func()) {
		status = make(chan int, 1)
		r := agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodGet, path, nil))
		ctx, gone := context.WithCancel(r.Context())
		t.Cleanup(gone)
		go func() { status <- testharness.Serve(h.fh.F.Mux, r.WithContext(ctx)).Code }()
		return status, gone
	}
	first, gone := read(page)
	<-started
	gone()
	assert.NotEqual(t, http.StatusOK, <-first)
	second, _ := read(page)
	answer <- struct{}{}
	assert.Equal(t, http.StatusOK, <-second)
	assert.EqualValues(t, 1, asked.Swap(0), "it went on for the second")

	before, _ := read(page + "&limit=5")
	<-started
	rec := h.operatorAsks(http.MethodPost, "/v1/chat/posts", map[string]any{"thread": thereRoot + "@bob", "body": "hi"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	answer <- struct{}{}
	assert.Equal(t, http.StatusOK, <-before)
	asked.Store(0)
	after, _ := read(page + "&limit=5")
	<-started
	answer <- struct{}{}
	assert.Equal(t, http.StatusOK, <-after)
	assert.EqualValues(t, 1, asked.Swap(0))

	r := agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodGet, page+"&limit=6", nil))
	ctx, cancel := context.WithCancel(r.Context())
	cancel()
	assert.NotEqual(t, http.StatusOK, testharness.Serve(h.fh.F.Mux, r.WithContext(ctx)).Code)
	agentd.WaitForBackgroundForTest()
	assert.Zero(t, asked.Load())
}
