package chat_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// chatLiveServer serves the dashboard over a real listener, which a socket
// needs.
func chatLiveServer(t *testing.T) (dash http.Handler, url string) {
	t.Helper()
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	dash = agentd.BuildDashboardHandlerForTest()
	var handlers sync.WaitGroup
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		dash.ServeHTTP(w, r)
	}))
	// Close does not wait for a socket's handler, which reads the database.
	t.Cleanup(func() { server.Close(); handlers.Wait() })
	return dash, server.URL
}

type chatLiveMessage struct {
	Type     string           `json:"type"`
	Channels map[string]int64 `json:"channels"`
	Gone     []string         `json:"gone"`
}

func TestDashboardChatLive_SaysWhichChannelsChanged(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MustPost(flowtest.ChatAnn, "ch:alpha/main", "before the socket")
	_, url := chatLiveServer(t)
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(url, "http")+"/api/chat/live", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })

	// next reads messages until one has what is waited for: changes that come
	// close together may share a message or not.
	next := func(what string, has func(chatLiveMessage) bool) {
		t.Helper()
		require.NoError(t, ws.SetReadDeadline(time.Now().Add(20*time.Second)))
		for {
			kind, raw, err := ws.ReadMessage()
			require.NoError(t, err, "waiting for: %s", what)
			require.Equal(t, websocket.TextMessage, kind)
			assert.NotContains(t, string(raw), "secret", "a signal never carries a post")
			var m chatLiveMessage
			flowtest.DecodeJSONInto(t, raw, &m)
			require.Equal(t, "changed", m.Type)
			if has(m) {
				return
			}
		}
	}

	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	main, err := db.ChatMainChannel(g.ID)
	require.NoError(t, err)
	next("what was there before", func(m chatLiveMessage) bool { return m.Channels[main.ID] == main.Version })

	h.MustPost(flowtest.ChatBob, "ch:alpha/main", "secret plan")
	next("an agent's post", func(m chatLiveMessage) bool { return m.Channels[main.ID] == main.Version+1 })

	// A group's own changes reach its channels too.
	_, err = db.RenameAgentGroup("alpha", "gamma", "")
	require.NoError(t, err)
	next("the group's new name", func(m chatLiveMessage) bool { return m.Channels[main.ID] == main.Version+2 })

	eve := h.Call(flowtest.ChatEve, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "beta", "name": "empty"})
	require.Equal(t, http.StatusOK, eve.Code, eve.Body.String())
	var made struct {
		ID string `json:"id"`
	}
	flowtest.DecodeJSONInto(t, eve.Body.Bytes(), &made)
	next("a new channel", func(m chatLiveMessage) bool { _, ok := m.Channels[made.ID]; return ok })
	require.NoError(t, db.SetChatRead(db.ChatOperator, db.ChatReading{ChannelID: main.ID, Seq: 1}))
	next("a read mark, which changes no version", func(m chatLiveMessage) bool { return len(m.Channels)+len(m.Gone) == 0 })
	require.NoError(t, db.DeleteAgentGroup("beta"))
	next("a channel that went with its group", func(m chatLiveMessage) bool {
		for _, id := range m.Gone {
			if id == made.ID {
				return true
			}
		}
		return false
	})

	// Turning the chat off ends the socket at the next change.
	require.NoError(t, config.Save(&config.Config{}))
	require.NoError(t, db.ArchiveAgentGroup("gamma"))
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(20*time.Second)))
	_, _, err = ws.ReadMessage()
	require.Error(t, err)
	assert.False(t, isTimeout(err), "the daemon closes it: %v", err)
}

func isTimeout(err error) bool {
	t, ok := err.(interface{ Timeout() bool })
	return ok && t.Timeout()
}

func TestDashboardChat_NothingOfItWhileItIsOff(t *testing.T) {
	flowtest.NewChatFlow(t)
	require.NoError(t, config.Save(&config.Config{}))
	dash, _ := chatLiveServer(t)
	rec := testharness.Serve(dash, testharness.JSONRequest(t, http.MethodGet, "/api/chat/live", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.NotContains(t, snapshotKeys(t, dash), "chat")
}

func TestDashboardChatLive_TakesALogin(t *testing.T) {
	flowtest.NewChatFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	bare := http.NewServeMux()
	agentd.RegisterDashboardRoutesForTest(bare)
	rec := testharness.Serve(bare, httptest.NewRequest(http.MethodGet, "/api/chat/live", nil))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

// The snapshot counts what waits for the operator, and only where they can
// answer.
func TestDashboardChat_SnapshotCountsWhatWaitsForTheOperator(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	dash, _ := chatLiveServer(t)
	waiting := func() any {
		t.Helper()
		chat, ok := snapshotKeys(t, dash)["chat"].(map[string]any)
		require.True(t, ok, "the snapshot has the chat while it is on")
		return chat["waiting"]
	}
	assert.EqualValues(t, 0, waiting())
	ask := func(conv, channel, whom string) {
		t.Helper()
		rec := h.Call(conv, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": channel, "body": "which one?", "ask": whom})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	ask(flowtest.ChatAnn, "ch:alpha/main", "operator")
	ask(flowtest.ChatEve, "ch:beta/main", "operator")
	ask(flowtest.ChatAnn, "ch:alpha/main", "bob")
	assert.EqualValues(t, 2, waiting(), "a question to Bob is not the operator's")
	require.NoError(t, db.ArchiveAgentGroup("beta"))
	assert.EqualValues(t, 1, waiting(), "nobody can answer in an archived group")
	require.NoError(t, db.DeleteAgentGroup("alpha"))
	assert.EqualValues(t, 0, waiting())
}

func snapshotKeys(t *testing.T, dash http.Handler) map[string]any {
	t.Helper()
	rec := testharness.Serve(dash, testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out map[string]any
	flowtest.DecodeJSONInto(t, rec.Body.Bytes(), &out)
	return out
}
