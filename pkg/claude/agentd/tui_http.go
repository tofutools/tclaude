package agentd

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// buildTUIHTTPHandler exposes only the versioned operations the terminal
// dashboard consumes. It deliberately does not mount buildMux wholesale on a
// network listener: the operator token is powerful, but a narrow surface
// keeps an accidental dashboard bind from turning every agent-only endpoint
// into a remotely reachable control plane.
func buildTUIHTTPHandler() http.Handler {
	// Preserve the same mutation idempotency, request logging, and audit path
	// the Unix-socket /v1 mux applies. The prefix has already been stripped,
	// so audit sees the canonical /v1 operation.
	api := idempotencyRequests(logRequest(auditRequests(newTUIMux())))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authenticateTUIHTTPRequest(w, r) {
			return
		}
		api.ServeHTTP(w, asDashboardHumanPeer(r))
	})
}

// newTUIMux holds the console's routes.
func newTUIMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/peers", handlePeers)
	mux.HandleFunc("GET /v1/groups", handleGroups)
	mux.HandleFunc("GET /v1/spawn-profiles", handleSpawnProfiles)
	mux.HandleFunc("GET /v1/usage", handleUsage)
	mux.HandleFunc("POST /v1/groups/{name}/spawn", v1GroupRoute(handleGroupSpawn))
	// Console-only, and deliberately not on the Unix-socket mux — see
	// tui_worktree.go. asDashboardHumanPeer below has already classified this
	// request as the operator, which is who the route is for.
	mux.HandleFunc("POST "+tuiWorktreePath, handleTUIWorktree)
	mux.HandleFunc("POST /v1/agent/{selector}/stop", handleAgentByConv)
	mux.HandleFunc("POST /v1/agent/{selector}/retire", handleAgentByConv)
	mux.HandleFunc("POST /v1/agent/{selector}/resume", handleAgentByConv)
	return mux
}

// handleTUIAttachWS streams the selected agent's real tmux pane to a
// standalone terminal dashboard. It uses the same PTY/WebSocket pump as the
// browser dashboard, but attaches tmux directly without `-d`: observing an
// agent remotely must not evict an operator who is already attached elsewhere.
//
// The direct command execs tmux rather than the `tclaude session attach`
// wrapper. That wrapper intentionally refuses an already-attached session,
// while tmux itself supports several viewers. Passing an empty teardown
// session makes runPTYOverWS close only this exec'd tmux client through its PTY
// and process group rather than broadly detaching the session's other clients.
func handleTUIAttachWS(w http.ResponseWriter, r *http.Request) {
	if !authenticateTUIHTTPRequest(w, r) {
		return
	}
	selector := strings.TrimPrefix(r.URL.Path, "/api/tui/attach-ws/")
	if u, err := url.PathUnescape(selector); err == nil {
		selector = u
	}
	if selector == "" || strings.Contains(selector, "/") {
		http.Error(w, "expected /api/tui/attach-ws/{agent}", http.StatusNotFound)
		return
	}
	resolved, _, err := agentwire.ResolveSelector(selector)
	if err != nil {
		http.Error(w, "resolve agent: "+err.Error(), http.StatusNotFound)
		return
	}
	sess := pickAliveSession(resolved.ConvID)
	if sess == nil || sess.TmuxSession == "" {
		http.Error(w, "no live tmux session for "+short8(resolved.ConvID), http.StatusNotFound)
		return
	}
	// This stream ends up on the operator's real terminal: the remote TUI writes
	// the bytes straight to its own stdout under a raw-mode tty. So it takes the
	// native attach's hyperlink decision, not the browser terminals' opt-in, and
	// the TERM it goes by has to come from the far end. That value is only ever
	// matched against the allowlist; it never reaches the command string.
	clientFlags := ""
	if args := clcommon.NativeTmuxClientFeatureArgs(r.URL.Query().Get(tuiAttachTermParam)); len(args) > 0 {
		clientFlags = strings.Join(args, " ") + " "
	}
	command := fmt.Sprintf(
		"exec tmux -u -L %s %sattach-session -t %s",
		shellSingleQuote(clcommon.TmuxSocketName),
		clientFlags,
		shellSingleQuote(clcommon.ExactTarget(sess.TmuxSession)),
	)
	h, _ := harness.Get(sess.Harness)
	runPTYOverWS(w, r, command, "", sess.TmuxSession, h, "")
}

// authenticateTUIHTTPRequest accepts either an existing dashboard session or
// the ordinary operator-token header used by CLI requests. A valid token also
// mints the dashboard cookie into the HTTP client's jar. That gives the
// standalone TUI the web dashboard's clean-restart handoff: the next daemon
// accepts the grace cookie and rotates it to the new process's session.
//
// A browser cannot forge this bootstrap cross-origin: the custom token header
// triggers CORS preflight, and these routes grant no cross-origin policy.
func authenticateTUIHTTPRequest(w http.ResponseWriter, r *http.Request) bool {
	if dashboardPreAuthed(r) {
		return true
	}
	if operatorTokenMatches(r.Header.Get(agentwire.HumanTokenHeader)) {
		if dashboardSessionToken == "" {
			http.Error(w, "dashboard not initialised", http.StatusServiceUnavailable)
			return false
		}
		setDashboardSessionCookie(w)
		return true
	}
	// The standalone client may address a loopback listener by localhost
	// while popupBaseURL names 127.0.0.1 (or sit behind a host-rewriting
	// reverse proxy). Pinning to popupBaseURL would reject the grace cookie
	// precisely after a restart rotates the operator token. The client always
	// sends Origin derived from its target, so require host-relative
	// same-origin here, as the non-loopback dashboard path does.
	present, valid, refresh := dashboardRequestSessionMatch(r)
	if !present || !valid {
		w.Header().Set("X-Tclaude-Login-Required", "1")
		http.Error(w, "missing or invalid dashboard cookie", http.StatusForbidden)
		return false
	}
	if !dashboardHostRelativeOrigin(r) {
		http.Error(w, "Origin/Referer host mismatch", http.StatusForbidden)
		return false
	}
	if refresh {
		setDashboardSessionCookie(w)
	}
	return true
}
