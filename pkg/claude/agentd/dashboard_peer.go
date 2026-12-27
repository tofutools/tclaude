package agentd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func registerDashboardPeerRoutes(mux *http.ServeMux) {
	// Gzipped like the local snapshot: a peer's snapshot is the same payload,
	// and it reaches the browser raw otherwise.
	handler := withGzip(handleDashboardPeer)
	mux.HandleFunc("GET /api/peer/{node}/{tail...}", handler)
	mux.HandleFunc("POST /api/peer/{node}/{tail...}", handler)
	// Peer-granted routes change settings with the dashboard's own methods.
	mux.HandleFunc("PATCH /api/peer/{node}/{tail...}", handler)
	mux.HandleFunc("PUT /api/peer/{node}/{tail...}", handler)
	mux.HandleFunc("DELETE /api/peer/{node}/{tail...}", handler)
}

func handleDashboardPeer(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	servePeerViewProxyWith(w, r, true)
}

// Both local operator surfaces use the same pinned peer transport.
func servePeerViewProxy(w http.ResponseWriter, r *http.Request) {
	servePeerViewProxyWith(w, r, false)
}

// cached lets the dashboard's declared polls read through peerReads
// (peer_read_cache.go); every other request is one exchange, as before.
func servePeerViewProxyWith(w http.ResponseWriter, r *http.Request, cached bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
	// The browser selects a pinned identity; labels and request headers never
	// choose the transport's source identity or substitute a different target.
	peer, err := db.GetFederationPeer(r.PathValue("node"))
	if err != nil {
		writeError(w, 503, "peer_unavailable", "could not read peer trust")
		return
	}
	if peer == nil {
		writeError(w, 403, "not_trusted", "linked trusted peer required")
		return
	}
	rt := currentFederation()
	var lastSeen time.Time
	if rt != nil {
		for _, entry := range rt.cl.Directory() {
			if entry.InstanceID == peer.InstanceID {
				lastSeen = entry.LastSeen
				break
			}
		}
	}
	fail := func(err error) {
		if errors.Is(err, errPeerViewNoAgents) {
			writeError(w, http.StatusConflict, "peer_lacks_agent_views", "the peer does not serve agent peer views; its operator must upgrade it")
			return
		}
		if errors.Is(err, errPeerViewBusy) {
			writeError(w, 503, "peer_busy", "peer view concurrency limit reached")
			return
		}
		status, reason := http.StatusBadGateway, "peer_offline"
		if errors.Is(err, errPeerViewTimeout) {
			status, reason = http.StatusGatewayTimeout, "peer_timeout"
		}
		out := map[string]any{"error": "peer is unreachable", "code": "peer_unreachable", "reason": reason}
		if !lastSeen.IsZero() {
			out["last_seen"] = lastSeen
		}
		auditPeerAccessProxy(r, peer.InstanceID, "failed", status, nil)
		auditPeerActionProxy(r, peer.InstanceID, "failed", status)
		writeJSON(w, status, out)
	}
	if rt == nil {
		fail(errPeerViewOffline)
		return
	}
	limit := peerProxyBodyLimit(r.PathValue("tail"))
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(limit)+1))
	if err != nil {
		writeError(w, 400, "invalid_arg", "could not read request body")
		return
	}
	if len(body) > limit {
		writeError(w, 413, "request_too_large", "peer request body exceeds limit")
		return
	}
	// An agent's view never carries this node's credentials.
	if peerViewPrincipalFrom(r.Context()) == nil {
		body, err = prepareHarnessCredentialPush(r, body)
		if err != nil {
			writeError(w, 400, "invalid_arg", err.Error())
			return
		}
		body, err = prepareClaudeSubscriptionPush(r, body, peer)
		if err != nil {
			writeError(w, 409, "claude_subscription", err.Error())
			return
		}
	}
	auditNodeRunProxyRequest(r, peer.InstanceID, body)
	auditPeerAccessProxy(r, peer.InstanceID, "requested", 202, nil)
	auditPeerActionProxy(r, peer.InstanceID, "requested", 202)
	target := url.URL{Path: peerProxyPath(r.PathValue("tail")), RawQuery: r.URL.RawQuery}
	if len(target.RequestURI()) > 4096 {
		writeError(w, 414, "request_too_large", "peer request URI exceeds limit")
		return
	}
	req := fedPeerViewRequest{Method: r.Method, URI: target.RequestURI(), Header: peerViewRequestHeaders(r.Header), Body: body}
	var reply fedPeerViewReply
	cachedRead := cached && peerReadPollInterval(r, body) > 0
	if cachedRead {
		reply, err = peerReads.read(r.Context(), rt, peer, req)
	} else {
		reply, err = exchangePeerView(r.Context(), rt, peer, req)
		// An action on the peer may change what its polls read next.
		if err == nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
			peerReads.invalidate(peer.InstanceID)
		}
	}
	if err != nil {
		fail(err)
		return
	}
	// A long operation answers its job: wait on it for its own reply, which
	// may be a stream's lines rather than one JSON value.
	job := false
	if !cachedRead && r.Method == http.MethodPost {
		reply, job, err = awaitPeerViewJob(r.Context(), rt, peer, target.Path, reply)
		if err != nil {
			fail(err)
			return
		}
		if job {
			peerReads.invalidate(peer.InstanceID)
		}
	}
	valid := validPeerViewReply(reply)
	if job {
		valid = reply.Status >= 200 && reply.Status <= 599 && len(reply.Body) <= fedPeerViewResponseBodyLimit
	}
	if !valid {
		writeError(w, 502, "peer_invalid_response", "peer returned an invalid response")
		return
	}
	auditNodeRunProxy(r, peer.InstanceID, body, reply.Status, reply.Body)
	auditPeerAccessProxy(r, peer.InstanceID, "result", reply.Status, reply.Body)
	auditPeerActionProxy(r, peer.InstanceID, "result", reply.Status)
	if reply.Status < http.StatusBadRequest && forwardedPreview(r, body) {
		auditNothingDone(r)
	}
	// Recheck local trust before returning data from a stream opened earlier.
	current, err := db.GetFederationPeer(peer.InstanceID)
	if err != nil || current == nil {
		writeError(w, 403, "not_trusted", "peer is no longer trusted")
		return
	}
	for key, values := range peerViewReplyHeaders(reply.Header) {
		// Vary adds to the proxy's own (Accept-Encoding, from withGzip).
		if key == "Vary" {
			for _, v := range values {
				w.Header().Add(key, v)
			}
			continue
		}
		w.Header()[key] = values
	}
	// Only a copy this daemon cached says how old it is; a peer's own Age
	// header never passes.
	if age := reply.Header.Get("Age"); cachedRead && age != "" {
		w.Header().Set("Age", age)
	}
	// A restricted or compromised peer must never serve executable content on
	// the local operator's authenticated origin, even on direct navigation.
	// A job's reply may be a stream's JSON lines, never anything else.
	contentType := "application/json"
	if job && reply.Header.Get("Content-Type") == "application/x-ndjson" {
		contentType = "application/x-ndjson"
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(reply.Status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(reply.Body)
	}
}

var errPeerViewTimeout = errors.New("peer view timed out")

// exchangePeerView runs one request/reply with peer over a fresh relayed
// stream. Timeouts come back as errPeerViewTimeout, busy as errPeerViewBusy.
func exchangePeerView(parent context.Context, rt *fedRuntime, peer *db.FederationPeer, req fedPeerViewRequest) (fedPeerViewReply, error) {
	ctx, cancel := context.WithTimeout(parent, fedPeerViewTimeout)
	defer cancel()
	stopRuntime := context.AfterFunc(rt.ctx, cancel)
	defer stopRuntime()
	classify := func(err error) error {
		if errors.Is(err, errPeerViewBusy) {
			return err
		}
		deadline, hasDeadline := ctx.Deadline()
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || (hasDeadline && !time.Now().Before(deadline)) {
			return fmt.Errorf("%w: %v", errPeerViewTimeout, err)
		}
		return err
	}
	// Ask for a gzipped body: the peer compresses before sealing, and the reply
	// is unpacked below, so every caller still sees plain JSON.
	req.Header = req.Header.Clone()
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	req.Header.Set("Accept-Encoding", "gzip")
	conn, err := rt.openPeerView(ctx, peer)
	if err != nil {
		return fedPeerViewReply{}, classify(err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	if err := writePeerViewFrame(conn, fedPeerViewRequestLimit, req); err != nil {
		return fedPeerViewReply{}, classify(err)
	}
	var reply fedPeerViewReply
	if err := readPeerViewFrame(conn, fedPeerViewResponseLimit, &reply); err != nil {
		return fedPeerViewReply{}, classify(err)
	}
	return gunzipPeerViewReply(reply)
}

func validPeerViewReply(reply fedPeerViewReply) bool {
	return reply.Status >= 200 && reply.Status <= 599 && len(reply.Body) <= fedPeerViewResponseBodyLimit &&
		(len(reply.Body) == 0 || (json.Valid(reply.Body) && reply.Status != http.StatusNoContent && reply.Status != http.StatusNotModified))
}

// peerProxyBodyLimit is the request body a peer view proxy to tail takes.
// An upload chunk goes through peer_uploads, not the proxy: only an export's
// pick may outgrow fedPeerViewBodyLimit (peerViewBodyLimit).
func peerProxyBodyLimit(tail string) int {
	if peerDrawingBoardExportPath(peerProxyPath(tail)) {
		return drawingBoardExportBodyLimit
	}
	return fedPeerViewBodyLimit
}

// forwardedPreview reports whether a request to a linked machine only asks what
// a change would do. The handlers say that themselves (auditNothingDone), but
// there, where this machine's trail doesn't hear it.
func forwardedPreview(r *http.Request, body []byte) bool {
	yes := func(name string) bool {
		v := r.URL.Query().Get(name)
		return v == "1" || v == "true"
	}
	var in struct {
		Apply     bool `json:"apply"`
		CheckOnly bool `json:"check_only"`
		DryRun    bool `json:"dry_run"`
		Preview   bool `json:"preview"`
	}
	_ = json.Unmarshal(body, &in)
	path := peerProxyPath(r.PathValue("tail"))
	for _, imports := range []string{"/process/import", "/agent-bundle/import", "/config-bundle/import"} {
		if strings.HasSuffix(path, imports) {
			return !in.Apply && !yes("apply")
		}
	}
	return yes("dry_run") || in.DryRun || in.CheckOnly || in.Preview || strings.HasSuffix(path, "/sandbox-profile-directories/inspect")
}

// peerProxyPath is the peer path a /api/peer/{node}/{tail...} or
// /v1/federation/peer/{node}/{tail...} request reaches: /api/<tail>, or for a
// v1/ tail that /v1 route itself (the process API of a fused view's Processes
// section, a group's task board, cron and triggers --remote). The peer's own
// view rules decide either; a /v1 path no rule names is refused there.
func peerProxyPath(tail string) string {
	if strings.HasPrefix(tail, "v1/") {
		return "/" + tail
	}
	return "/api/" + tail
}
