package chat_test

import (
	"bytes"
	"log/slog"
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
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// refusedAsCaller says whether an answer refuses the caller, and not what it asked for.
func refusedAsCaller(code int, body string) bool {
	return code == http.StatusUnauthorized || code == http.StatusForbidden && (strings.Contains(body, "cannot be reached from another machine") ||
		strings.Contains(body, "cannot tell who is calling") || strings.Contains(body, "is no agent of any group yet") ||
		strings.Contains(body, "operator token") || strings.Contains(body, "identity could not be resolved"))
}

// Every chat route, with every kind of caller. The operator is let in from the terminal, the
// dashboard, a phone and a remote login; an agent of this machine too. Whoever is of a linked
// machine, or not known, is refused, and nothing changes.
func TestChatCaller_EveryRoute(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	const stranger = "conv-of-no-agent-0000"
	h.MustPost(flowtest.ChatAnn, "ch:main", "hello")
	dash := http.NewServeMux()
	agentd.RegisterDashboardRoutesForTest(dash)
	socket := func(r *http.Request) (http.Handler, *http.Request) { return h.F.Mux, r }
	callers := map[string]struct {
		as  func(r *http.Request) (http.Handler, *http.Request)
		may bool
	}{
		"the operator, terminal": {func(r *http.Request) (http.Handler, *http.Request) { return socket(agentd.AsHumanPeer(r)) }, true},
		"the operator, dashboard": {func(r *http.Request) (http.Handler, *http.Request) {
			return agentd.BuildDashboardHandlerForTest(), r
		}, true},
		"the operator, phone or remote login": {func(r *http.Request) (http.Handler, *http.Request) {
			return dash, agentd.AsRemoteLogin(r, time.Now().Add(time.Hour))
		}, true},
		"an agent": {func(r *http.Request) (http.Handler, *http.Request) {
			return socket(agentd.AsAgentPeer(r, flowtest.ChatAnn))
		}, true},
		"nobody":              {socket, false},
		"no token":            {func(r *http.Request) (http.Handler, *http.Request) { return socket(agentd.AsUnconfirmedPeer(r)) }, false},
		"no agent of a group": {func(r *http.Request) (http.Handler, *http.Request) { return socket(agentd.AsAgentPeer(r, stranger)) }, false},
		"a trusted machine":   {func(r *http.Request) (http.Handler, *http.Request) { return dash, agentd.AsLinkedMachine(r, "trusted") }, false},
		"a machine's operator": {func(r *http.Request) (http.Handler, *http.Request) {
			return dash, agentd.AsLinkedMachine(r, "operator")
		}, false},
		"a machine's agent": {func(r *http.Request) (http.Handler, *http.Request) { return dash, agentd.AsLinkedMachine(r, "agent") }, false},
		"a machine, as a human": {func(r *http.Request) (http.Handler, *http.Request) {
			return socket(agentd.AsHumanPeer(agentd.AsLinkedMachine(r, "trusted")))
		}, false},
		"a machine, as an agent": {func(r *http.Request) (http.Handler, *http.Request) {
			return socket(agentd.AsAgentPeer(agentd.AsLinkedMachine(r, "agent"), flowtest.ChatAnn))
		}, false},
	}
	before, err := db.ChatVersions()
	require.NoError(t, err)
	routes := chat.ChatRoutePatterns()
	require.Greater(t, len(routes), 30)
	for name, c := range callers {
		if c.may {
			continue
		}
		for _, pattern := range routes {
			code, body := chatRouteCall(t, pattern, c.as)
			assert.True(t, refusedAsCaller(code, body), "%s, %s: %d %s", name, pattern, code, body)
		}
	}
	after, err := db.ChatVersions()
	require.NoError(t, err)
	assert.Equal(t, before, after, "nobody of them changed anything")
	for name, c := range callers {
		if !c.may {
			continue
		}
		for _, pattern := range routes {
			code, body := chatRouteCall(t, pattern, c.as)
			assert.False(t, refusedAsCaller(code, body), "%s, %s: %d %s", name, pattern, code, body)
			assert.Less(t, code, 500, "%s, %s: %s", name, pattern, body)
			assert.NotContains(t, body, "404 page not found", "%s, %s", name, pattern)
		}
	}
}

// The live stream is open to the same: not to a linked machine, and to a remote login only for as
// long as that lasts.
func TestChatCaller_TheLiveStream(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.MustPost(flowtest.ChatAnn, "ch:main", "hello")
	dash := http.NewServeMux()
	agentd.RegisterDashboardRoutesForTest(dash)
	for _, who := range []string{"trusted", "operator", "agent"} {
		rec := testharness.Serve(dash, agentd.AsLinkedMachine(httptest.NewRequest(http.MethodGet, "/api/chat/live", nil), who))
		assert.True(t, refusedAsCaller(rec.Code, rec.Body.String()), "%s: %d %s", who, rec.Code, rec.Body.String())
	}

	for name, c := range map[string]struct {
		expires time.Time
		hears   bool
	}{"logged in": {time.Now().Add(time.Hour), true}, "run out": {time.Now().Add(-time.Second), false}} {
		var handlers sync.WaitGroup
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlers.Add(1)
			defer handlers.Done()
			dash.ServeHTTP(w, agentd.AsRemoteLogin(r, c.expires))
		}))
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/chat/live", nil)
		require.NoError(t, err, name)
		require.NoError(t, ws.SetReadDeadline(time.Now().Add(20*time.Second)))
		_, _, err = ws.ReadMessage()
		assert.Equal(t, c.hears, err == nil, "%s: %v", name, err)
		assert.False(t, isTimeout(err), "%s: it neither spoke nor ended", name)
		_ = ws.Close()
		server.Close()
		handlers.Wait()
	}
}

func chatRouteCall(t *testing.T, pattern string, as func(*http.Request) (http.Handler, *http.Request)) (int, string) {
	t.Helper()
	method, path, _ := strings.Cut(pattern, " ")
	path = strings.NewReplacer("{post}", "po_none", "{file}", "0").Replace(path)
	var body any
	if method != http.MethodGet {
		body = map[string]any{}
	}
	handler, r := as(testharness.JSONRequest(t, method, path, body))
	rec := testharness.Serve(handler, r)
	return rec.Code, rec.Body.String()
}

// A refusal of a caller is in the daemon's log, with the route and what is known of the caller.
func TestChatCaller_ARefusalIsInTheLog(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	rec := testharness.Serve(h.F.Mux, agentd.AsUnconfirmedPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:main", "body": "secret words"})))
	require.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, logs.String(), "/v1/chat/posts")
	assert.Contains(t, logs.String(), "caller=nobody")
	assert.Contains(t, logs.String(), "neither an agent nor the operator's token")
	assert.NotContains(t, logs.String(), "secret words")
}
