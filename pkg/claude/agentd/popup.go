package agentd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/notify"
	"github.com/tofutools/tclaude/pkg/claude/common/wsl"
)

// startPopupServer binds the dashboard HTTP listeners (also the home of the
// human-approval "Access requests" surface) and serves the dashboard routes.
// bindHost is the optional additional host/interface to bind
// (defaultDashboardBind = loopback when empty; a non-loopback host exposes it
// on the network); port pins the bound TCP port, 0 means an OS-chosen random
// free port (the historical default). A concrete non-loopback bind always gets
// a second listener on defaultDashboardBind at the same port, so exposing the
// dashboard never makes its localhost endpoint disappear. Wildcard and
// loopback binds already cover loopback and therefore need only one listener.
//
// A bind failure is returned as an error, NOT swallowed: the dashboard is
// essential, and a requested fixed port that is already in use must surface at
// startup rather than silently degrade to a random port — that would break the
// bookmark / reverse-proxy / firewall rule the fixed port was set up for. The
// caller aborts startup on error. On success returns the server (so the caller
// can Shutdown it) and the locally-reachable base URL.
func startPopupServer(bindHost string, port int) (*http.Server, string, error) {
	if strings.TrimSpace(bindHost) == "" {
		bindHost = defaultDashboardBind
	}
	portStr := "0"
	if port > 0 {
		portStr = strconv.Itoa(port)
	}
	bindAddr := net.JoinHostPort(bindHost, portStr)
	listeners, addr, err := bindDashboardListeners(bindAddr, port == 0)
	if err != nil {
		return nil, "", err
	}
	mux := http.NewServeMux()
	// The dashboard is the one human-facing surface on this listener — a
	// single stable URL we can hand to the tray icon's "Open dashboard"
	// action. Human-approval requests are surfaced INSIDE the dashboard now
	// (the Messages tab's "Access requests" folder, dashboard_access_requests.go),
	// so they ride the dashboard's cookie/Origin auth and work over the remote
	// listener too — no separate loopback-only /approve page. Token + cookie
	// auth pinned to popupBaseURL (or host-relative when bound non-loopback)
	// gates /api/*.
	initDashboardToken()
	registerDashboardRoutes(mux)
	srv := &http.Server{
		// auditRequests records dashboard commands (spawn, message,
		// lifecycle, access-request decisions, …) to the audit log;
		// non-command routes (/, /static, the snapshot poll) fall through
		// unmatched. See audit.go (JOH-268). Live-page origins
		// (*.ui.localhost) split off to the stage handler before any of
		// that; see stage.go.
		Handler:           buildPopupHandler(auditRequests(mux)),
		ReadHeaderTimeout: 5 * time.Second,
	}
	for _, listener := range listeners {
		go func() {
			if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
				slog.Warn("popup: server exited", "listener", listener.Addr(), "err", err)
			}
		}()
	}
	// popupBaseURL must be a locally-reachable URL: it drives the local
	// browser auto-launch, the tray "open dashboard" action, the deep links
	// agentd builds, and (on a loopback-only bind) the same-origin pin. When a
	// concrete non-loopback bind requested the additional listener above,
	// prefer that guaranteed loopback endpoint for all local actions. A
	// wildcard bind (0.0.0.0 / ::) already includes loopback but isn't itself
	// dialable, so dashboardURLHost makes the same choice.
	urlHost := dashboardURLHost(bindHost)
	if len(listeners) > 1 {
		urlHost = defaultDashboardBind
	}
	return srv, "http://" + net.JoinHostPort(urlHost, strconv.Itoa(addr.Port)), nil
}

// dashboardRandomPortAttempts bounds how often a random-port dashboard on a
// concrete non-loopback bind looks for a port also free on loopback.
const dashboardRandomPortAttempts = 8

// dashboardListen opens a dashboard listener (a seam for the port-race test).
var dashboardListen = net.Listen

// bindDashboardListeners binds bindAddr and, for a concrete non-loopback
// host, the mandatory loopback listener on the same port. The OS picks a
// random port free on the non-loopback address only, so loopback can already
// hold it: with a random port the pair is tried again on a fresh port, a
// bounded number of times. A fixed port is the operator's, so a clash there
// is an error at once.
func bindDashboardListeners(bindAddr string, randomPort bool) ([]net.Listener, *net.TCPAddr, error) {
	for attempt := 1; ; attempt++ {
		ln, err := dashboardListen("tcp", bindAddr)
		if err != nil {
			return nil, nil, fmt.Errorf("bind dashboard listener %s: %w", bindAddr, err)
		}
		addr := ln.Addr().(*net.TCPAddr)
		ln = registerStageDaemonListener(ln)
		if addr.IP.IsUnspecified() || addr.IP.IsLoopback() {
			return []net.Listener{ln}, addr, nil
		}
		loopbackAddr := net.JoinHostPort(defaultDashboardBind, strconv.Itoa(addr.Port))
		loopback, loopbackErr := dashboardListen("tcp", loopbackAddr)
		if loopbackErr == nil {
			return []net.Listener{ln, registerStageDaemonListener(loopback)}, addr, nil
		}
		_ = ln.Close()
		if !randomPort || attempt >= dashboardRandomPortAttempts || !errors.Is(loopbackErr, syscall.EADDRINUSE) {
			return nil, nil, fmt.Errorf("bind mandatory loopback dashboard listener %s: %w", loopbackAddr, loopbackErr)
		}
	}
}

// dashboardURLHost maps a bind host to the host to put in the
// locally-reachable base URL. A wildcard listen address binds every
// interface but is not itself a dialable destination, so it becomes
// loopback; any specific host (loopback or not) is returned as-is.
func dashboardURLHost(bindHost string) string {
	switch strings.TrimSpace(bindHost) {
	case "", "0.0.0.0", "::", "[::]":
		return defaultDashboardBind
	}
	return bindHost
}

// approvalOutcome is the human's decision on a pending approval. It widens
// the old approve/deny boolean with a third choice — "always allow for this
// agent" — which approves the pending request AND persists an allow
// override so future calls skip the popup (JOH-367). Only slugs flagged
// AutoGrantable can produce outcomeApproveAlways; the popup gates both the
// button and its server-side handler on that.
type approvalOutcome int

const (
	outcomeDeny          approvalOutcome = iota // deny this request
	outcomeApprove                              // approve this one request only
	outcomeApproveAlways                        // approve AND persist an allow override for the agent
	// outcomeApproveAlwaysScoped is the narrow twin: approve AND persist an
	// allow override carrying THIS action's scope, so the agent stops asking
	// for this group/template/profile and nothing else. Offered only when the
	// gate site described the action (see permission_scope_approval.go).
	outcomeApproveAlwaysScoped
)

// approved reports whether the outcome lets the pending request proceed
// (approve or approve-always). Only outcomeDeny blocks it.
func (o approvalOutcome) approved() bool { return o != outcomeDeny }

// approvalRequest is one in-flight human-approval request. It is surfaced to
// the operator in the dashboard's "Access requests" folder (see
// dashboard_access_requests.go) and blocks the requesting agent until the
// operator decides or the timeout auto-denies.
type approvalRequest struct {
	id              string
	peerAccess      *db.FederationPeerAccessRequest // immutable origin, decision fields guarded by mu
	perm            string
	convID          string // requester
	agentID         string // requester's stable actor, captured once for display/grant/audit
	convTitle       string // requester's display title
	method          string
	path            string
	rawQuery        string // URL query string (without the '?'), if any
	bodyPreview     string // request body, JSON-prettified when possible
	bodyLabel       string // <dt> label for the body row; "" falls back to "Body"
	targetGroup     string // populated for actions on a specific group
	targetConvID    string // populated for actions on a specific other conv
	targetConvTitle string // resolved display title for targetConvID
	autoGrantable   bool   // slug is eligible for the "always allow" button (JOH-367)
	// scopeJSON / scopeDisplay describe THIS action in the typed scope
	// vocabulary, derived from the ActionContext the gate site supplied.
	// Empty when the site described nothing the slug can be scoped by, which
	// is what suppresses the scoped "always allow" button. scopeJSON is the
	// canonical, already-validated value the persist path writes verbatim.
	scopeJSON    string
	scopeDisplay string
	createdAt    time.Time
	timeout      time.Duration
	// waitLimit, when > 0, is how long the requesting caller declared it will
	// wait, measured from createdAt. The caller's client gives up shortly after
	// it, so no deadline, "+extend" included, may run past createdAt+waitLimit:
	// a countdown that promised more time than the caller has left would let
	// the operator approve a request nobody is waiting for.
	waitLimit time.Duration
	// callerDone, when non-nil, closes when the requesting caller has gone
	// away (its HTTP request context ended: client timeout, Ctrl-C, killed
	// process). The waiter then withdraws the request, so an approval that
	// lands after the caller gave up is refused instead of quietly running
	// the action, or minting a grant, for a caller that already reported
	// failure. A nil channel never fires.
	callerDone <-chan struct{}
	decision   chan approvalOutcome // the human's choice: deny / approve / approve-always
	extend     chan time.Duration   // +N seconds — bounded extension so an unattended popup still eventually times out

	// mu guards the mutable field(s) below; the rest of approvalRequest is
	// set once at construction and read lock-free.
	mu sync.Mutex
	// deadline is the wall-clock instant the auto-deny timer will fire,
	// kept live so the dashboard countdown stays honest across "+extend"
	// clicks. Set by the waiter (realRequestHumanApproval) at start and on
	// each extend; read by the snapshot under mu. Zero until the waiter
	// runs — the snapshot then falls back to createdAt+timeout.
	peerDecisionQueued bool
	deadline           time.Time
	delegated          chan fedAwayDecision
	delegatedEpoch     string
	delegatedDeadline  time.Time
	originalDeadline   time.Time
	delegatedDecider   string
	delegatedEnvelope  string
}

// approvalRegistry holds pending approvals keyed by ID. Browser
// callbacks resolve the matching channel.
type approvalRegistry struct {
	mu        sync.Mutex
	pending   map[string]*approvalRequest
	admission approvalAdmission
}

// maxResolvedApprovals bounds the dashboard's recent-history query.
const maxResolvedApprovals = 25

var approvals = &approvalRegistry{pending: map[string]*approvalRequest{}}

// pendingCount returns the number of in-flight approval requests.
// Used by the tray icon's poller to decide green vs yellow.
func (a *approvalRegistry) pendingCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pending)
}

// recordResolved persists a decided request to the bounded recent-history store.
// Called by the approval waiter at each terminal outcome (human decision or
// timeout) so the dashboard can show what was chosen.
func (a *approvalRegistry) recordResolved(req *approvalRequest, outcome string) {
	if req.peerAccess != nil && outcome == "timed out" {
		recordFederationAudit("federation.access.timeout", "system", "", req.targetGroup, req.perm, 403)
	}
	if err := db.UpsertAccessRequest(accessRequestDB(req, outcome, time.Now())); err != nil {
		slog.Warn("access request: failed to persist resolved request",
			"id", req.id, "perm", req.perm, "outcome", outcome, "err", err)
	}
	approvalResolved(req, outcome)
}

// outcomeLabel maps a decided outcome to its history label. The timeout path
// records "timed out" directly (it isn't an approvalOutcome).
func outcomeLabel(o approvalOutcome) string {
	switch o {
	case outcomeApprove:
		return "approved"
	case outcomeApproveAlways:
		return "always"
	case outcomeApproveAlwaysScoped:
		// Distinct from "always" on purpose: the history card should not
		// read as a blanket grant when the operator deliberately narrowed it.
		return "always (scoped)"
	case outcomeDeny:
		return "declined"
	}
	return "declined"
}

// pendingApprovalSummary is a tray-friendly slice of one pending row.
// Keeps only the fields the tray menu needs so callers don't hold
// references to *approvalRequest (which is mutex-protected and would
// race if read off the registry).
type pendingApprovalSummary struct {
	ID            string
	Perm          string
	AgentID       string
	ConvID        string
	CurrentConvID string
	ConvTitle     string
	CallerState   string
	TitleStatus   string
	CreatedAt     time.Time
}

const (
	approvalCallerActive     = "active"
	approvalCallerRetired    = "retired"
	approvalCallerMissing    = "missing"
	approvalTitleCurrent     = "current"
	approvalTitleUnavailable = "unavailable"
	approvalTitleMissing     = "(title unavailable)"
)

type approvalCallerDisplay struct {
	AgentID       string
	CurrentConvID string
	Title         string
	CallerState   string
	TitleStatus   string
}

// loadApprovalCallerDisplays refreshes display-only caller metadata strictly
// from stable agent IDs. It intentionally performs only batched SQLite reads:
// no selector enumeration, transcript scan, or config/filesystem read belongs
// on the dashboard/tray polling path. Callers invoke it only after releasing
// approvalRegistry.mu.
func loadApprovalCallerDisplays(agentIDs []string) map[string]approvalCallerDisplay {
	unique := make([]string, 0, len(agentIDs))
	seen := make(map[string]struct{}, len(agentIDs))
	for _, id := range agentIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	displays := make(map[string]approvalCallerDisplay, len(unique))
	for _, id := range unique {
		displays[id] = approvalCallerDisplay{
			AgentID: id, Title: approvalTitleMissing,
			CallerState: approvalCallerMissing, TitleStatus: approvalTitleUnavailable,
		}
	}
	actors, err := db.AgentsByID(unique)
	if err != nil {
		slog.Warn("access requests: failed to refresh stable caller actors", "err", err)
		return displays
	}
	currentConvs := make([]string, 0, len(actors))
	for id, actor := range actors {
		state := approvalCallerActive
		if actor.Retired {
			state = approvalCallerRetired
		}
		displays[id] = approvalCallerDisplay{
			AgentID: id, CurrentConvID: actor.CurrentConvID,
			Title: approvalTitleMissing, CallerState: state,
			TitleStatus: approvalTitleUnavailable,
		}
		if actor.CurrentConvID != "" {
			currentConvs = append(currentConvs, actor.CurrentConvID)
		}
	}
	indexRows, err := db.GetConvIndexBatch(currentConvs)
	if err != nil {
		slog.Warn("access requests: failed to refresh current caller titles", "err", err)
		return displays
	}
	for id, actor := range actors {
		display := displays[id]
		title := agent.CachedTitleFromParts(indexRows[actor.CurrentConvID], actor.PendingName)
		if title != agent.UnknownTitle && strings.TrimSpace(title) != "" {
			display.Title = agent.ShownTitle(title, id)
			display.TitleStatus = approvalTitleCurrent
		}
		displays[id] = display
	}
	return displays
}

// snapshotPendingApprovals returns a snapshot of every in-flight
// approval, sorted oldest-first (so the longest-waiting popup is at
// the top of the tray menu — the human's eye lands on what's been
// blocked longest). Safe to call from any goroutine; takes the
// registry mutex briefly.
func (a *approvalRegistry) snapshot() []pendingApprovalSummary {
	a.mu.Lock()
	out := make([]pendingApprovalSummary, 0, len(a.pending))
	agentIDs := make([]string, 0, len(a.pending))
	for _, req := range a.pending {
		out = append(out, pendingApprovalSummary{
			ID: req.id, Perm: req.perm, AgentID: req.agentID,
			ConvID: req.convID, CreatedAt: req.createdAt,
		})
		agentIDs = append(agentIDs, req.agentID)
	}
	a.mu.Unlock()
	displays := loadApprovalCallerDisplays(agentIDs)
	for i := range out {
		display, ok := displays[out[i].AgentID]
		if !ok {
			out[i].ConvTitle = approvalTitleMissing
			out[i].CallerState = approvalCallerMissing
			out[i].TitleStatus = approvalTitleUnavailable
			continue
		}
		out[i].CurrentConvID = display.CurrentConvID
		out[i].ConvTitle = display.Title
		out[i].CallerState = display.CallerState
		out[i].TitleStatus = display.TitleStatus
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// RequestHumanApprovalImpl is the indirection point for
// requestHumanApproval so flow tests can stub the popup decision
// without spawning a browser. Production assigns realRequestHumanApproval
// (the inline body below); tests replace it via t.Cleanup-restored
// assignment.
// The dispatcher now reaches shared action cores which can themselves ask for
// local approval. Assign after variable initialization to avoid a Go dependency
// cycle through the dispatcher mapping; the runtime seam stays unchanged.
var RequestHumanApprovalImpl func(*approvalRequest, string) bool

func init() { RequestHumanApprovalImpl = realRequestHumanApproval }

var (
	approvalBrowserOpener = openBrowser
	accessRequestNotify   = notify.SendAccessRequest
)

// requestHumanApproval blocks until the human approves, denies, or
// timeout fires. Returns true on approve, false on deny/timeout.
//
// Side effects: stores a pending entry in `approvals`, spawns a browser
// pointed at the popup URL. The popup HTTP server (mounted at
// http://127.0.0.1:<port>/approve/{id}) renders the page and writes
// back to the channel on user click.
func requestHumanApproval(req *approvalRequest, popupBaseURL string) bool {
	// Capture the stable identity once at the popup boundary. Display refresh,
	// persistent grants, and audit attribution all follow this actor even if its
	// conversation generation rotates while the request is pending.
	if req != nil && req.agentID == "" {
		req.agentID = peerAgentID(req.convID)
	}
	return RequestHumanApprovalImpl(req, popupBaseURL)
}

func realRequestHumanApproval(req *approvalRequest, popupBaseURL string) bool {
	req.delegated = make(chan fedAwayDecision, 1)
	approvals.mu.Lock()
	approvals.pending[req.id] = req
	approvals.mu.Unlock()
	return waitHumanApproval(req, popupBaseURL)
}

// waitHumanApproval also serves peer approvals registered atomically with their admission limit.
func waitHumanApproval(req *approvalRequest, popupBaseURL string) bool {
	defer func() {
		approvals.mu.Lock()
		delete(approvals.pending, req.id)
		approvals.mu.Unlock()
	}()

	// Record the request itself the moment it is raised — an
	// agent-attributed "approval.request" row that pairs with the operator's
	// later "approval.approve"/"approval.deny" decision (JOH-392). Without
	// it the trail showed decisions with no matching request, and a request
	// that TIMED OUT (whose auto-deny is intentionally not a recorded
	// decision) left no approval-verb trace at all.
	recordApprovalRequest(req)

	cfg, cfgErr := config.Load()
	if cfgErr != nil {
		slog.Warn("popup: failed to load config for access-request alerting", "err", cfgErr)
	}
	// Each channel gates itself: the desktop banner on
	// access_request_system_notification, a push on the push categories.
	if cfgErr == nil {
		accessRequestNotify(notifyHumanSenderSessionID(req.convID), req.convTitle, req.targetGroup, req.perm, req.path)
	}
	if cfgErr == nil && cfg.AccessRequestAutoOpenBrowser() {
		// Optional compatibility path for operators who still want the old
		// auto-raise behavior. By default the dashboard's Messages badge and
		// access-request banner are the attention surface.
		//
		// The deep-link query rides along so the raised window lands on THIS
		// request in the approvals folder — the old popup opened the one
		// decision it was raised for, and dropping the operator on the default
		// tab to go find it themselves is a regression from that.
		url := popupBaseURL + "/?init_token=" + mintInitToken(initScopeDashboard) +
			"&" + accessRequestDeepLinkQuery(req.id)
		go func() {
			if err := approvalBrowserOpener(url); err != nil {
				slog.Warn("popup: failed to open browser", "err", err, "url", url)
			}
		}()
		slog.Info("popup: auto-opening dashboard for access request",
			"id", req.id, "perm", req.perm, "conv", req.convID, "url", url)
	}
	slog.Info("popup: awaiting human decision",
		"id", req.id, "perm", req.perm, "conv", req.convID,
		"path", req.path, "timeout", req.timeout)

	// timer fires the auto-deny. "+N" extensions reset it so the human
	// can buy more time mid-review without leaving the popup unattended
	// indefinitely.
	start := approvalNow()
	deadline := req.capDeadline(start.Add(req.timeout))
	timer := time.NewTimer(deadline.Sub(start))
	defer timer.Stop()
	req.setDeadline(deadline)
	if err := db.UpsertAccessRequest(accessRequestDB(req, db.AccessRequestStatusPending, time.Time{})); err != nil {
		slog.Warn("access request: failed to persist pending request",
			"id", req.id, "perm", req.perm, "conv", req.convID, "err", err)
	}
	mirrorApproval(req)
	forwardAwayApproval(req)
	for {
		select {
		case remote := <-req.delegated:
			// Authority is checked when consumed, not only when the envelope arrives:
			// return/revoke/expiry cannot leave a queued decision authorized.
			approved, applied := remote.runtime.applyAwayDecision(req, remote)
			if applied {
				if !approved {
					remote.outcome = outcomeDeny
				}
				approvals.recordResolved(req, outcomeLabel(remote.outcome))
				return approved
			}
		case d := <-req.decision:
			approved := applyApprovalOutcome(req, d)
			if !approved {
				d = outcomeDeny
			}
			approvals.recordResolved(req, outcomeLabel(d))
			return approved
		case d := <-req.extend:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			now := approvalNow()
			deadline := req.capDeadline(now.Add(d))
			timer.Reset(deadline.Sub(now))
			req.setDeadline(deadline)
			slog.Info("popup: timeout extended",
				"id", req.id, "perm", req.perm, "by", d, "deadline", deadline)
		case <-req.callerDone:
			// The caller hung up. Withdraw rather than wait on: a decision
			// from here on has nobody to deliver it to, and an approval
			// would act (or grant) behind a caller that already failed.
			slog.Info("popup: caller gone, request withdrawn",
				"id", req.id, "perm", req.perm)
			approvals.recordResolved(req, approvalWithdrawn)
			return false
		case <-timer.C:
			slog.Info("popup: timeout fired (auto-deny)",
				"id", req.id, "perm", req.perm)
			approvals.recordResolved(req, "timed out")
			return false
		}
	}
}

// approvalWithdrawn is the history status of a request whose caller went away
// before anyone decided it. The dashboard already renders it ("↩ Withdrawn").
const approvalWithdrawn = "withdrawn"

// approvalNow is the approval waiter's clock, a seam so a test can pin the
// deadline arithmetic.
var approvalNow = time.Now

// waitCeiling is the latest instant the caller is still waiting for an answer,
// or zero when it declared no limit.
func (req *approvalRequest) waitCeiling() time.Time {
	if req.waitLimit <= 0 || req.createdAt.IsZero() {
		return time.Time{}
	}
	return req.createdAt.Add(req.waitLimit)
}

// capDeadline clamps a proposed auto-deny deadline to the caller's wait
// ceiling.
func (req *approvalRequest) capDeadline(t time.Time) time.Time {
	if ceiling := req.waitCeiling(); !ceiling.IsZero() && t.After(ceiling) {
		return ceiling
	}
	return t
}

// newAgentApprovalRequest is the shared core of an agent-initiated approval
// popup: the requester, the request line (path and query projected the same
// way the HTTP log projects them, so a sensitive route never lands in the
// approval record), the timeout and the decision/extend channels. Each gate
// site fills in what it alone knows: the preview, the targets, the scope and
// whether "always allow" is offered.
func newAgentApprovalRequest(r *http.Request, perm, callerConv, callerTitle string, timeout time.Duration) *approvalRequest {
	path, sensitive := projectSafeHTTPLogPath(r.URL.Path)
	query := r.URL.RawQuery
	if sensitive {
		query = ""
	}
	return &approvalRequest{
		id:        newApprovalID(),
		perm:      perm,
		convID:    callerConv,
		convTitle: shownTitle(callerConv, callerTitle),
		method:    r.Method,
		path:      path,
		rawQuery:  query,
		createdAt: approvalNow(),
		timeout:   timeout,
		// Every caller of this constructor waits for the X-Tclaude-Ask-Human
		// duration it sent, which is timeout; the CLI's client budget is that
		// plus headroom (daemonClientTimeout).
		waitLimit:  timeout,
		callerDone: r.Context().Done(),
		decision:   make(chan approvalOutcome, 1),
		extend:     make(chan time.Duration, 1),
	}
}

// convDisplayTitle is a conversation's display title for a popup, "" when it
// has no fresh row.
func convDisplayTitle(convID string) string {
	if row := agent.FreshConvRowResolved(convID); row != nil {
		return shownTitle(convID, agent.DisplayTitle(row))
	}
	return ""
}

// newApprovalID returns a 32-hex-char random token. Callers should
// treat IDs as opaque; the popup URL is the only place they appear.
func newApprovalID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Random failure is exceptional. Fall back to a time-based ID;
		// it's still unguessable enough for our same-user threat model.
		return fmt.Sprintf("%016x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// applyApprovalOutcome runs the side-effects of a consumed decision and
// reports whether the pending request may proceed. It audits the decision
// and, for outcomeApproveAlways, persists the allow override. Called from
// the approval WAITER at the moment it consumes the decision off
// req.decision — so the side-effects run for exactly the decision that took
// effect, exactly once (a double-submitted POST whose send is dropped never
// reaches here). Both the real waiter and the test stub route through this,
// so the stub exercises the same audit + persist path as production.
func applyApprovalOutcome(req *approvalRequest, outcome approvalOutcome) bool {
	if req.peerAccess != nil {
		return applyPeerAccessOutcome(req, outcome)
	}
	recordApprovalDecision(req, outcome)
	switch outcome {
	case outcomeApproveAlways:
		persistAlwaysAllowGrant(req, "")
	case outcomeApproveAlwaysScoped:
		// req.scopeJSON was derived from the gate's own ActionContext when the
		// request was raised and validated then; it is not recomputed here, so
		// nothing between the human's click and the write can widen it.
		persistAlwaysAllowGrant(req, req.scopeJSON)
	}
	return outcome.approved()
}

// persistAlwaysAllowGrant writes the popup-origin allow override for the
// deciding agent (JOH-367). The override is written directly against the
// stable identity captured when the request was raised, so it follows the
// actor through /clear conv-rotation and reincarnation without resolving or
// re-enrolling a stale request generation.
//
// Defense in depth: re-checks IsAutoGrantableSlug even though the POST
// handler already gated on req.autoGrantable, so a malformed caller can
// never persist an ineligible slug. Best-effort — a DB failure is logged
// but does NOT fail the approval the human just granted (the one-off action
// still proceeds; only the persistence was lost).
//
// scopeJSON "" writes the historical unscoped grant. A non-empty value is
// the canonical scope of the approved action (req.scopeJSON), which is
// unioned with whatever scope the agent's existing grant row for this slug
// already carries so an earlier "always allow for group a" is not silently
// dropped when the human later allows group b.
func persistAlwaysAllowGrant(req *approvalRequest, scopeJSON string) {
	if !IsAutoGrantableSlug(req.perm) {
		slog.Warn("popup: refusing to persist always-allow for ineligible slug",
			"perm", req.perm, "conv", req.convID)
		return
	}
	if scopeJSON != "" && !isScopedAutoGrantableSlug(req.perm) {
		slog.Warn("popup: refusing to persist scoped always-allow for ineligible slug",
			"perm", req.perm, "conv", req.convID)
		return
	}
	if req.agentID == "" {
		slog.Warn("popup: cannot persist always-allow without stable caller identity",
			"perm", req.perm, "conv", req.convID)
		return
	}
	if scopeJSON != "" {
		existing, err := db.AgentPermissionOverrideByAgentID(req.agentID, req.perm)
		if err != nil {
			slog.Warn("popup: failed to read existing grant scope; writing this action's scope alone",
				"perm", req.perm, "agent", req.agentID, "err", err)
		} else if existing != nil && existing.Effect == db.PermEffectGrant {
			merged, ok := mergeApprovalScope(req.perm, existing.ScopeJSON, scopeJSON)
			if !ok {
				// The two approvals cannot be expressed as one scope without
				// inventing authority (see mergeApprovalScope). Leave the
				// stored grant exactly as it is: the human's pending action is
				// already approved, and they can still widen deliberately from
				// the permission editor.
				slog.Warn("popup: scoped always-allow not persisted; it does not union with the stored scope",
					"perm", req.perm, "agent", req.agentID, "stored", existing.ScopeJSON, "approved", scopeJSON)
				return
			}
			scopeJSON = merged
		}
	} else if len(permissionScopeDimsForSlug(req.perm)) > 0 {
		// The BLANKET "always allow" persists an unscoped grant, which for a
		// scopeable slug would overwrite an operator's narrowing with the widest
		// possible form — and the popup is exactly what fires when a scoped grant
		// did NOT cover the action, so this is the moment that widening would
		// happen. Refuse it (guard from main), and note that the scoped variant
		// above is the answer for this case: it persists only the dimension values
		// the gate actually evaluated.
		//
		// No auto-grantable slug declares scope dimensions today
		// (TestPermissionRegistry_AutoGrantableSlugsAreNotScopeable pins that), so
		// this is unreachable. It is here so that adding ScopeDims to an
		// auto-grantable slug fails safe instead of quietly stripping scopes. The
		// one-off approval the human just gave still proceeds — only the
		// persistence is skipped.
		slog.Warn("popup: refusing to persist unscoped always-allow for a scopeable slug; "+
			"it would replace any narrowing with an unscoped grant",
			"perm", req.perm, "conv", req.convID)
		return
	}
	grant := db.PermissionOverride{Effect: db.PermEffectGrant, Scope: scopeJSON, Rule: db.GrantAdds}
	// The click allows this one thing. Where a grant holds the agent back, it must not
	// let through what that one keeps out.
	if held, err := db.AgentPermissionOverrideByAgentID(req.agentID, req.perm); err != nil {
		grant.Rule = db.GrantRuleUnset
	} else if held != nil && (held.Effect == db.PermEffectDeny || held.Rule.HoldsBack(held.ScopeJSON)) {
		grant.Rule = held.Rule
	}
	if err := db.SetAgentPermissionByAgentID(req.agentID, req.perm, grant, popupAlwaysGranter(scopeJSON)); err != nil {
		slog.Warn("popup: failed to persist always-allow grant",
			"perm", req.perm, "agent", req.agentID, "conv", req.convID, "scope", scopeJSON, "err", err)
	}
}

// popupAlwaysGranter distinguishes the two popup persists on the grant row's
// provenance, so an operator reading agent_permissions.granted_by can tell a
// blanket click from a narrowed one without decoding the scope column.
func popupAlwaysGranter(scopeJSON string) string {
	if scopeJSON != "" {
		return "human:popup-always-scoped"
	}
	return "human:popup-always"
}

// recordApprovalRequest writes an audit row for the moment an agent RAISES
// a human-approval request (the `--ask-human` / X-Tclaude-Ask-Human escape
// hatch). It is the agent-attributed counterpart to recordApprovalDecision:
// this row names the requester as the actor, the eventual decision row names
// the operator. Recording the request closes two gaps (JOH-392): decisions
// no longer appear with no matching request, and a request that later TIMES
// OUT — whose auto-deny is deliberately not a recorded decision — still
// leaves an approval-verb trace of what was asked.
//
// The actor is always an agent: humans bypass the permission gates before
// ever reaching a popup. Source is derived from the original request path
// (the surface the agent's call arrived on), so the request row is tagged
// cli/dashboard like the underlying command rather than popup (which is the
// human's decision surface). Status is 200 — the request was successfully
// placed; its outcome is carried by the separate decision/command rows.
// Best-effort: a logging failure is warned and swallowed so it can never
// affect the request the agent just made.
func recordApprovalRequest(req *approvalRequest) {
	if req.peerAccess != nil {
		recordFederationAudit("federation.access.request", "operator@"+req.peerAccess.Peer, "", req.targetGroup, req.perm, 200)
		return
	}
	label := strings.TrimSpace(req.convTitle)
	if label == "" {
		label = short8(req.convID)
	}
	// Same fallback for the target (the cross-agent path sets targetConvID):
	// never leave a resolvable conv with a blank label, matching
	// resolveAuditTarget's convention.
	targetLabel := strings.TrimSpace(req.targetConvTitle)
	if targetLabel == "" && req.targetConvID != "" {
		targetLabel = short8(req.targetConvID)
	}
	detail := strings.TrimSpace(req.perm)
	if action := strings.TrimSpace(req.method + " " + req.path); action != "" {
		if detail != "" {
			detail += " — " + action
		} else {
			detail = action
		}
	}
	if _, err := db.InsertAuditLog(db.AuditLogEntry{
		ActorKind:   db.AuditActorAgent,
		ActorConv:   req.convID,
		ActorAgent:  req.agentID,
		ActorLabel:  label,
		Verb:        "approval.request",
		TargetConv:  req.targetConvID,
		TargetLabel: targetLabel,
		GroupName:   req.targetGroup,
		Detail:      auditClip(detail, 120),
		Method:      req.method,
		Path:        req.path,
		Status:      http.StatusOK,
		Source:      auditSourceForPath(req.path),
	}); err != nil {
		slog.Warn("audit: failed to record approval request", "perm", req.perm, "err", err)
	}
}

// auditSourceForPath maps a request path to the audit source of the surface
// it arrived on: /v1/* is the CLI, /api/* is the dashboard. Anything else
// falls back to popup (the approval subsystem's own surface).
func auditSourceForPath(path string) string {
	switch {
	case strings.HasPrefix(path, "/v1/"):
		return db.AuditSourceCLI
	case strings.HasPrefix(path, "/api/"):
		return db.AuditSourceDashboard
	default:
		return db.AuditSourcePopup
	}
}

// recordApprovalDecision writes an audit row for a human decision on a
// pending permission request. The popup server isn't under /v1 or /api, so
// the auditRequests middleware never matches it — and the approval context
// (which agent, which permission) lives in the in-memory request, not the
// HTTP body — so we record here directly. It is called from the approval
// WAITER (via applyApprovalOutcome) at the moment it consumes the decision
// off req.decision, so it records exactly the decision that took effect,
// exactly once. Best-effort: a logging failure is warned and swallowed so
// it can never affect the decision the human just made.
//
// The popup is human-only (loopback + single-use init token + per-approval
// session cookie), so the actor is always the operator; the target is the
// agent whose request was decided. A timeout auto-deny and `extend` are not
// human decisions and are intentionally not recorded.
func recordApprovalDecision(req *approvalRequest, outcome approvalOutcome) {
	verb, word := "approval.deny", "deny"
	switch outcome {
	case outcomeApprove:
		verb, word = "approval.approve", "approve"
	case outcomeApproveAlways:
		verb, word = "approval.approve-always", "always"
	case outcomeDeny:
		// keep the deny defaults
	}
	detail := strings.TrimSpace(req.perm)
	if action := strings.TrimSpace(req.method + " " + req.path); action != "" {
		if detail != "" {
			detail += " — " + action
		} else {
			detail = action
		}
	}
	label := "operator"
	req.mu.Lock()
	if req.delegatedDecider != "" {
		label = "operator@" + req.delegatedDecider
	}
	req.mu.Unlock()
	if _, err := db.InsertAuditLog(db.AuditLogEntry{
		ActorKind:   db.AuditActorHuman,
		ActorLabel:  label,
		Verb:        verb,
		TargetConv:  req.convID,
		TargetAgent: req.agentID,
		TargetLabel: req.convTitle,
		GroupName:   req.targetGroup,
		Detail:      auditClip(detail, 120),
		Method:      http.MethodPost,
		Path:        "/approve/" + req.id + "/" + word,
		Status:      http.StatusOK,
		Source:      db.AuditSourcePopup,
	}); err != nil {
		slog.Warn("audit: failed to record approval decision", "verb", verb, "err", err)
	}
}

// snapshotApprovalRequestBody builds the human-facing preview for a permission
// request. The preview is bounded and the request body is restored for the
// downstream handler.
// approvalFactsKey carries a request's approvalFactsFunc on its context.
type approvalFactsKey struct{}

// approvalFactsFunc states, from the request body, what approving does that the
// body does not say: a confirmation flag shows as true, not as what it accepts.
// "" adds nothing.
type approvalFactsFunc func(body []byte) string

// decodeLikeHandler reads a request body's first JSON value, as the handlers do,
// so nothing after it can hide a confirmation from the facts.
func decodeLikeHandler(body []byte, v any) bool {
	return json.NewDecoder(bytes.NewReader(body)).Decode(v) == nil
}

// withApprovalFacts makes a handler's facts part of any popup a gate raises for
// r, so the human sees what a client asking for the same thing is shown.
func withApprovalFacts(r *http.Request, facts approvalFactsFunc) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), approvalFactsKey{}, facts))
}

// approvalPreviewFacts puts the request's facts ahead of its body in a popup.
// Call it after the body is snapshotted. Facts read the body the handler will,
// not the preview, which is capped. The body stays in memory until the human
// answers, charged to slot; an error says why it cannot be held, or that it could
// not be read whole, since a handler must never get a short body as if complete.
func approvalPreviewFacts(r *http.Request, slot *approvalTicket, bodyPreview, bodyLabel string) (string, string, error) {
	facts, _ := r.Context().Value(approvalFactsKey{}).(approvalFactsFunc)
	rights := rightsRouteOf(r)
	if facts == nil && rights == nil {
		return bodyPreview, bodyLabel, nil
	}
	var body []byte
	if r.Body != nil {
		var err error
		body, err = approvals.readBody(slot, r.Body)
		if err == nil && facts == nil && len(body) > max(maxApprovalRestoreBody, rights.most) {
			err = errApprovalBodyTooLarge // more than a request that gives rights needs
		}
		if err != nil {
			return "", "", err
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	stated := ""
	if facts != nil {
		stated = facts(body)
	} else {
		var err error
		if stated, err = rights.facts(r, body); err != nil {
			return "", "", err
		}
	}
	if stated == "" {
		return bodyPreview, bodyLabel, nil
	}
	// The first "Request:" is where the facts end, for whoever shows them alone.
	stated = strings.ReplaceAll(stated, "\n\nRequest:\n", "\n\n Request:\n")
	return stated + "\n\nRequest:\n" + bodyPreview, factsLabel, nil
}

func snapshotApprovalRequestBody(r *http.Request, _ string) string {
	return snapshotRequestBody(r)
}

const (
	maxApprovalBodyPreview = 64 * 1024
	maxApprovalRestoreBody = 2 * 1024 * 1024
)

// snapshotRequestBody reads the request body, builds a bounded preview
// string for the popup (JSON-prettified when it parses), and replaces
// r.Body with a reader that yields the SAME bytes, so the downstream handler
// still receives its full request. Returns the preview ("" if no body).
//
// The preview is capped at maxApprovalBodyPreview and marked "…[truncated]" when
// it overflows — that only affects what the human is shown. About
// maxApprovalRestoreBody stays in memory here while the popup waits. Past that
// the buffered prefix is handed back in front of the unread remainder, which
// waits on the connection, unless a route's approval facts read it (see
// approvalPreviewFacts, which charges it), so the handler's own MaxBytesReader
// decides as it would with no popup. (Restoring only what was read shortened a large body AFTER the
// human had approved it: an approve-then-fail.)
func snapshotRequestBody(r *http.Request) string {
	// An archive import's popup shows its review instead; see popup_review.go.
	switch r.URL.Path {
	case "/v1/process/import":
		return "[workflow file omitted]"
	case "/v1/agent-bundle/import", "/v1/groups/import", "/v1/groups/import/inspect":
		return "[archive omitted]"
	}
	// A notify-human attachment can be hundreds of MiB. Its small human-readable
	// metadata lives in a bounded header specifically so an ad-hoc approval can
	// describe the action without consuming, buffering, or truncating the binary
	// request stream before the handler receives it.
	if r.URL.Path == "/v1/notify-human/attachment" {
		if raw, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Tclaude-Notify-Metadata")); err == nil {
			var pretty bytes.Buffer
			if json.Indent(&pretty, raw, "", "  ") == nil {
				return pretty.String() + "\n[binary attachment omitted]"
			}
		}
		return "[binary attachment omitted]"
	}
	if r.Body == nil {
		return ""
	}
	orig := r.Body
	// One byte past the bound, so "exactly at it" and "over it" are distinguishable.
	buf, err := io.ReadAll(io.LimitReader(orig, maxApprovalRestoreBody+1))
	if err != nil {
		_ = orig.Close()
		r.Body = io.NopCloser(bytes.NewReader(nil))
		return ""
	}
	if len(buf) > maxApprovalRestoreBody {
		r.Body = readCloser{Reader: io.MultiReader(bytes.NewReader(buf), orig), Closer: orig}
	} else {
		_ = orig.Close()
		r.Body = io.NopCloser(bytes.NewReader(buf))
	}
	if len(buf) == 0 {
		return ""
	}
	// Build the preview from the leading bytes only. Raw bytes tell a person
	// nothing, and they would be approving them.
	if binaryApprovalBody(buf[:min(len(buf), maxApprovalBodyPreview)]) {
		return "[binary request body omitted; this popup cannot show what it holds]"
	}
	preview := buf
	truncated := false
	if len(preview) > maxApprovalBodyPreview {
		preview = preview[:maxApprovalBodyPreview]
		truncated = true
	}
	// Prettify JSON if it parses; otherwise show raw.
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, preview, "", "  "); err == nil {
		return markCutPreview(pretty.String(), truncated)
	}
	return markCutPreview(string(preview), truncated)
}

// markCutPreview says at both ends of a preview that is cut that it is.
func markCutPreview(preview string, truncated bool) string {
	if !truncated {
		return preview
	}
	return "[This request is too long to show: its end is missing here.]\n" + preview + "\n…[truncated]"
}

// openBrowser launches the platform's default browser pointed at url.
// Best-effort: returns the underlying error so callers can log it, but
// the request flow does not depend on browser launch (the human can
// always paste the URL manually).
//
// On WSL we try harder than plain xdg-open: routing through Windows
// avoids the libsecret/gnome-keyring prompts that fire when xdg-open
// happens to resolve to a Linux browser inside the WSL distro. Order
// is cmd.exe /c start → wslview → xdg-open.
//
//   - cmd.exe is the most direct interop: if /mnt/c/.../cmd.exe is
//     reachable, the URL hands off to the Windows host browser with
//     zero extra dependencies.
//   - wslview (from the `wslu` package) does the same thing but its
//     own self-check is broken on recent WSL2 kernels that load the
//     binfmt entry as `WSLInterop-late` instead of `WSLInterop`, so
//     it bails before opening anything. We still try it as a fallback
//     in case cmd.exe isn't on /mnt/c/ (custom mount layouts).
//   - xdg-open is the final fallback (and may still hit a Linux
//     browser → keyring prompt; we accept that on hosts where neither
//     of the above works).
//
// Start() alone only catches a missing launcher binary. The interesting
// failures are exit codes: xdg-open reports "no method available" (3) or
// "action failed" (4) on a headless/misconfigured host, and open(1) and
// `start` fail similarly — all with a zero-valued Start(). So we also wait
// briefly for the launcher to exit and surface a non-zero status.
//
// The wait is bounded because success is not always a prompt exit: with a
// desktop environment xdg-open delegates and returns immediately, but its
// generic fallback execs the browser in the FOREGROUND and does not return
// until the browser is closed. Blocking on that would hang the tray's event
// loop for the length of a browsing session. A launcher still running after
// browserLaunchProbe is therefore treated as a successful launch, and reaped
// by the background goroutine.
//
// cmd.Stderr is deliberately left nil (/dev/null, as before). Pointing it at
// any non-*os.File writer to capture the launcher's message would make
// os/exec allocate a pipe plus a copier goroutine that cmd.Wait() joins, and
// that copier only reaches EOF once EVERY holder of the write end closes it
// — including the browser the launcher forked and left running. Wait() would
// then be waiting on the BROWSER, not the launcher, so an xdg-open that
// exited 3 in a millisecond would still be indistinguishable from a healthy
// launch and get swallowed by the probe. launcherExitHint recovers the
// diagnostic from the exit status instead, which needs no inherited fd.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", escapeForCmdExe(url))
	default:
		if wsl.IsWSL() {
			if cmdExe := findWindowsCmd(); cmdExe != "" {
				cmd = exec.Command(cmdExe, "/c", "start", "", escapeForCmdExe(url))
				break
			}
			if path, err := exec.LookPath("wslview"); err == nil {
				cmd = exec.Command(path, url)
				break
			}
		}
		cmd = exec.Command("xdg-open", url)
	}
	name := filepath.Base(cmd.Path)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", name, err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case err := <-waited:
		if err == nil {
			return nil
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if hint := launcherExitHint(name, exit.ExitCode()); hint != "" {
				return fmt.Errorf("%s: %w: %s", name, err, hint)
			}
		}
		return fmt.Errorf("%s: %w", name, err)
	case <-time.After(browserLaunchProbe):
		return nil
	}
}

// browserLaunchProbe bounds how long openBrowser waits for a launcher to
// exit before calling the launch good. Real launcher failures are immediate
// (bad URL, no handler, no display); anything still alive this long has
// handed off or is fronting the browser itself.
const browserLaunchProbe = 2 * time.Second

// launcherExitHint turns a launcher's exit status into the human-readable
// cause, so the log line says why the launch failed without us having to
// capture the child's stderr (see openBrowser for why we can't). Only
// xdg-open documents a status table — open(1) and cmd.exe's `start` do not,
// so they get "" and the bare status.
func launcherExitHint(name string, code int) string {
	if name != "xdg-open" {
		return ""
	}
	switch code {
	case 1:
		return "error in command line syntax"
	case 2:
		return "the file or URL does not exist"
	case 3:
		return "no method available for opening it (no browser or desktop opener found)"
	case 4:
		return "the opening action failed"
	}
	return ""
}

// escapeForCmdExe escapes cmd.exe metacharacters (`^&<>|`) by prefixing
// each with `^`. Without this `cmd /c start "" URL` splits the command
// line at `&`, dropping the rest of the URL — exactly what happens to
// `http://…?init_token=X&slop=1` on WSL and native Windows, where the
// browser ends up at `…?init_token=X` and the slop theme never
// activates. wslview and xdg-open don't parse the URL through a shell,
// so they get the raw string unchanged.
//
// Order matters: `^` must be in the replacer table so an existing `^`
// in the URL doesn't get reinterpreted as an escape lead-in. The
// stdlib NewReplacer processes the input left-to-right without
// re-scanning its own output, so `^&` → `^^^&` (literal `^` then
// literal `&`) — correct.
func escapeForCmdExe(s string) string {
	return cmdExeEscaper.Replace(s)
}

var cmdExeEscaper = strings.NewReplacer(
	"^", "^^",
	"&", "^&",
	"<", "^<",
	">", "^>",
	"|", "^|",
)

// findWindowsCmd locates cmd.exe on a mounted Windows drive when running
// under WSL. Returns "" if not found.
func findWindowsCmd() string {
	for _, p := range []string{
		"/mnt/c/Windows/System32/cmd.exe",
		"/mnt/c/Windows/SysWOW64/cmd.exe",
	} {
		if _, err := exec.LookPath(p); err == nil {
			return p
		}
	}
	return ""
}
