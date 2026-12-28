package agentd

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Access requests — the in-dashboard home of the human-approval flow.
//
// Historically an agent that hit a permission-gated action it couldn't
// self-satisfy raised a BROWSER POPUP: the daemon xdg-open'd a loopback-only
// /approve/{id} page on the HOST and blocked the agent until the human
// clicked. That popup can't reach a remote operator (a phone never receives
// the host's browser launch), so once the dashboard can be exposed off
// loopback the approval has to live INSIDE the dashboard the operator already
// has open.
//
// This file surfaces in-flight approvals plus persisted handled history on the
// 2s snapshot (the Messages tab's "Access requests" folder + the attention
// overlay render off it) and adds one dashboard-authed decision endpoint. The
// in-memory registry (popup.go) remains the only actionable waiter store, while
// handled cards come back from SQLite so they survive agentd restarts. Because
// the routes ride checkDashboardAuth they work on both the loopback listener
// and the remote (mTLS) listener.

// setDeadline records the wall-clock instant the auto-deny timer will fire,
// under the request mutex. Called by the approval waiter at start and on each
// extend so the dashboard countdown reflects "+extend" clicks.
func (req *approvalRequest) setDeadline(t time.Time) {
	req.mu.Lock()
	req.deadline = t
	if req.originalDeadline.IsZero() {
		req.originalDeadline = t
	}
	req.mu.Unlock()
}

// dashboardAccessRequest is the wire shape of one pending approval on the
// snapshot. All string fields but Deadline are immutable after the request is
// constructed (set once at creation), matching how the tray snapshot reads
// them lock-free; only deadline is mutated, and dashboardSnapshot reads it
// under the request mutex.
type dashboardAccessRequest struct {
	Purpose         string         `json:"purpose,omitempty"`
	Proposal        map[string]any `json:"proposal,omitempty"`
	Link            map[string]any `json:"link,omitempty"`
	OriginPeer      string         `json:"origin_peer,omitempty"`
	GroupID         int64          `json:"group_id,omitempty"`
	GrantTTLSeconds *int           `json:"grant_ttl_seconds,omitempty"`
	GrantExpiresAt  *time.Time     `json:"grant_expires_at,omitempty"`
	// A usage request (models.proxy): the gateway asked for ("" any) and
	// the amount (0 no cap), then what was granted; Gateways are this node's
	// enabled gateways, the approver's choices.
	UsageProxy      string   `json:"http_proxy,omitempty"`
	UsageMaxUSD     float64  `json:"max_usd,omitempty"`
	UsageGrantProxy string   `json:"grant_http_proxy,omitempty"`
	UsageGrantUSD   float64  `json:"grant_max_usd,omitempty"`
	UsageGateways   []string `json:"usage_gateways,omitempty"`
	ID              string   `json:"id"`
	Perm            string   `json:"perm"`
	ConvID          string   `json:"conv_id,omitempty"`
	ConvTitle       string   `json:"conv_title,omitempty"`
	AgentID         string   `json:"agent_id,omitempty"`
	// CurrentConvID / caller and title states are display metadata refreshed
	// from AgentID on every snapshot. ConvID above remains the immutable
	// request-generation correlation key.
	CurrentConvID string `json:"current_conv_id,omitempty"`
	CallerState   string `json:"caller_state"`
	TitleStatus   string `json:"title_status"`
	// Path / Body / BodyLabel describe the action being gated (the HTTP path
	// the agent called and a prettified body preview) so the operator can see
	// WHAT they are approving, not just which slug.
	Path      string `json:"path,omitempty"`
	Body      string `json:"body,omitempty"`
	BodyLabel string `json:"body_label,omitempty"`
	// Target* are populated for cross-agent / group-scoped actions — the
	// group or the other conversation the action touches.
	TargetGroup     string `json:"target_group,omitempty"`
	TargetConvID    string `json:"target_conv_id,omitempty"`
	TargetConvTitle string `json:"target_conv_title,omitempty"`
	// AutoGrantable gates the "Always allow for this agent" button; the
	// decision endpoint re-checks it server-side so a hand-crafted POST can't
	// persist an ineligible slug.
	AutoGrantable bool `json:"auto_grantable,omitempty"`
	// ScopeDisplay is the human-readable scope of THIS action
	// ("group=dev spawn_profile=p1"), present only when the gate site
	// described the action in dimensions the slug can be scoped by. It both
	// labels and gates the narrow "Always allow for this <scope>" button; the
	// decision endpoint re-derives nothing from it, and re-checks the pending
	// request's own scope server-side.
	ScopeDisplay string `json:"scope_display,omitempty"`
	// CreatedAt / Deadline drive the "waiting Xs / auto-declines in Ys"
	// countdown. RFC3339.
	CreatedAt string `json:"created_at"`
	Deadline  string `json:"deadline,omitempty"`
	// WaitCeiling (RFC3339), when set, is when the requesting caller stops
	// waiting: "+extend" cannot push Deadline past it.
	WaitCeiling string `json:"wait_ceiling,omitempty"`
	// Status is "pending" for an actionable request, or the decided outcome
	// ("approved" | "declined" | "always" | "timed out") for a recently-handled
	// one the folder shows as history. DecidedAt (RFC3339) is set only for a
	// handled entry.
	Status    string `json:"status"`
	DecidedAt string `json:"decided_at,omitempty"`
}

// toDashboardAccessRequest builds the common wire fields from a request. The
// caller stamps Status (+ DecidedAt for a handled entry). Reads only set-once
// fields plus the mutable deadline (under the request mutex).
func toDashboardAccessRequest(req *approvalRequest) dashboardAccessRequest {
	req.mu.Lock()
	deadline := req.deadline
	req.mu.Unlock()
	if deadline.IsZero() {
		// The waiter hasn't stamped a live deadline yet (a brief window between
		// registry insert and the waiter's first line): fall back to the
		// request's own createdAt + timeout.
		deadline = req.createdAt.Add(req.timeout)
	}
	out := dashboardAccessRequest{
		ID:              req.id,
		Perm:            req.perm,
		ConvID:          req.convID,
		ConvTitle:       req.convTitle,
		AgentID:         req.agentID,
		Path:            req.path,
		Body:            req.bodyPreview,
		BodyLabel:       req.bodyLabel,
		TargetGroup:     req.targetGroup,
		TargetConvID:    req.targetConvID,
		TargetConvTitle: req.targetConvTitle,
		AutoGrantable:   req.autoGrantable,
		ScopeDisplay:    req.scopeDisplay,
		CreatedAt:       req.createdAt.Format(time.RFC3339),
		Deadline:        deadline.Format(time.RFC3339),
	}
	if ceiling := req.waitCeiling(); !ceiling.IsZero() {
		out.WaitCeiling = ceiling.Format(time.RFC3339)
	}
	if req.peerAccess != nil {
		req.mu.Lock()
		enrichPeerAccess(&out, *req.peerAccess)
		req.mu.Unlock()
	}
	return out
}

func accessRequestDB(req *approvalRequest, status string, decidedAt time.Time) *db.AccessRequest {
	req.mu.Lock()
	deadline := req.deadline
	req.mu.Unlock()
	if deadline.IsZero() && !req.createdAt.IsZero() && req.timeout > 0 {
		deadline = req.createdAt.Add(req.timeout)
	}
	return &db.AccessRequest{
		ID:              req.id,
		Perm:            req.perm,
		ConvID:          req.convID,
		AgentID:         req.agentID,
		ConvTitle:       req.convTitle,
		Method:          req.method,
		Path:            req.path,
		RawQuery:        req.rawQuery,
		BodyPreview:     req.bodyPreview,
		BodyLabel:       req.bodyLabel,
		TargetGroup:     req.targetGroup,
		TargetConvID:    req.targetConvID,
		TargetConvTitle: req.targetConvTitle,
		AutoGrantable:   req.autoGrantable,
		Status:          status,
		CreatedAt:       req.createdAt,
		DeadlineAt:      deadline,
		DecidedAt:       decidedAt,
	}
}

func refreshDashboardAccessRequestCallers(requests []dashboardAccessRequest) {
	agentIDs := make([]string, 0, len(requests))
	for i := range requests {
		agentIDs = append(agentIDs, requests[i].AgentID)
	}
	displays := loadApprovalCallerDisplays(agentIDs)
	for i := range requests {
		if requests[i].OriginPeer != "" {
			requests[i].CallerState = "operator"
			requests[i].TitleStatus = "available"
			continue
		}
		display, ok := displays[requests[i].AgentID]
		if !ok {
			requests[i].ConvTitle = approvalTitleMissing
			requests[i].CallerState = approvalCallerMissing
			requests[i].TitleStatus = approvalTitleUnavailable
			continue
		}
		requests[i].CurrentConvID = display.CurrentConvID
		requests[i].ConvTitle = display.Title
		requests[i].CallerState = display.CallerState
		requests[i].TitleStatus = display.TitleStatus
	}
}

func enrichPeerAccess(out *dashboardAccessRequest, p db.FederationPeerAccessRequest) {
	out.OriginPeer = p.Peer
	out.GroupID = p.GrantGroupID
	ttl := p.GrantTTLSeconds
	out.GrantTTLSeconds = &ttl
	out.GrantExpiresAt = p.ExpiresAt
	if p.Slug == PermModelsProxy {
		out.UsageProxy, out.UsageMaxUSD = p.Proxy, p.MaxUSD
		out.UsageGrantProxy, out.UsageGrantUSD = p.GrantProxy, p.GrantMaxUSD
		out.UsageGateways = usageGateways()
	}
}

func dbAccessRequestToDashboard(ar *db.AccessRequest) dashboardAccessRequest {
	out := dashboardAccessRequest{
		ID:              ar.ID,
		Perm:            ar.Perm,
		ConvID:          ar.ConvID,
		ConvTitle:       ar.ConvTitle,
		AgentID:         ar.AgentID,
		Path:            ar.Path,
		Body:            ar.BodyPreview,
		BodyLabel:       ar.BodyLabel,
		TargetGroup:     ar.TargetGroup,
		TargetConvID:    ar.TargetConvID,
		TargetConvTitle: ar.TargetConvTitle,
		AutoGrantable:   ar.AutoGrantable,
		Status:          ar.Status,
	}
	if ar.Path == "/api/peer-access-requests" && ar.AgentID == "" {
		if p, err := db.GetFederationPeerAccessRequest(ar.ID); err == nil && p != nil {
			enrichPeerAccess(&out, *p)
		}
	}
	if !ar.CreatedAt.IsZero() {
		out.CreatedAt = ar.CreatedAt.Format(time.RFC3339)
	}
	if !ar.DeadlineAt.IsZero() {
		out.Deadline = ar.DeadlineAt.Format(time.RFC3339)
	}
	if !ar.DecidedAt.IsZero() {
		out.DecidedAt = ar.DecidedAt.Format(time.RFC3339)
	}
	return out
}

// dashboardSnapshot returns the access-requests list for the dashboard: the
// in-flight (pending) approvals oldest-first — the longest-blocked agent leads,
// where the operator's eye lands — followed by the recently-handled history
// newest-first, so "what did I just decide" reads top-down under the pending
// ones. Safe from any goroutine; takes the registry mutex briefly to copy, then
// each request's mutex only to read its live deadline.
func (a *approvalRegistry) dashboardSnapshot() []dashboardAccessRequest {
	a.mu.Lock()
	pending := make([]*approvalRequest, 0, len(a.pending))
	for _, req := range a.pending {
		pending = append(pending, req)
	}
	a.mu.Unlock()

	out := make([]dashboardAccessRequest, 0, len(pending))
	for _, req := range pending {
		ar := toDashboardAccessRequest(req)
		ar.Status = "pending"
		out = append(out, ar)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	handled, err := db.ListRecentHandledAccessRequests(maxResolvedApprovals)
	if err != nil {
		slog.Warn("access requests: failed to load handled history", "err", err)
		refreshDashboardAccessRequestCallers(out)
		return out
	}
	for _, ar := range handled {
		out = append(out, dbAccessRequestToDashboard(ar))
	}
	refreshDashboardAccessRequestCallers(out)
	out = append(out, proposalAccessRequests()...)
	return out
}

// accessRequestDeepLinkQuery is the query fragment (no leading '?') that opens
// the dashboard's Messages tab focused on a specific approval. The auto-raise
// browser launch and the tray menu build a full URL around it; the dashboard
// JS reads tab + access_request to select the folder and pop the overlay.
func accessRequestDeepLinkQuery(id string) string {
	return "tab=messages&access_request=" + url.QueryEscape(id)
}

func registerDashboardAccessRequestRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/access-requests/{id}/decision", handleDashboardAccessRequestDecision)
}

// handleDashboardAccessRequestDecision records the operator's decision on a
// pending approval from within the dashboard — the remote-capable replacement
// for the loopback /approve/{id} POST. Cookie + host-relative Origin (or a
// pre-authed remote request) are the human-consent layer, the same gate every
// other dashboard mutation rides; there is no per-approval popup token because
// the operator is already an authenticated dashboard session.
//
// Body: {"decision":"approve|always|always_scoped|deny|extend","secs":<n>}.
// "always" is gated server-side on the request's AutoGrantable flag so a
// hand-crafted POST can't self-grant an ineligible slug even though the
// frontend hides the button. "always_scoped" is the narrow twin — same
// eligibility gate, plus the pending request must carry the scope its gate
// site derived; the scope is read from the pending request, never from the
// body, so this endpoint cannot be used to write a wider grant than the
// action the human is looking at. The send onto req.decision is non-blocking (the channel is buffered
// cap 1 and the waiter consumes exactly one); the waiter runs
// applyApprovalOutcome so audit + always-allow persistence happen exactly once
// for the decision that took effect.
func handleDashboardAccessRequestDecision(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	serveAccessRequestDecision(w, r)
}

func serveAccessRequestDecision(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "missing approval id")
		return
	}
	if proposal, err := db.GetFederationProposal(id); err == nil && proposal != nil {
		serveProposalAccessDecision(w, r, *proposal)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var body struct {
		Decision        string `json:"decision"`
		Secs            int    `json:"secs"`
		GrantTTLSeconds *int   `json:"grant_ttl_seconds"`
		GroupID         *int64 `json:"group_id"`
		// A usage request's approval: the gateway and amount granted.
		HTTPProxy *string  `json:"http_proxy"`
		MaxUSD    *float64 `json:"max_usd"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "invalid JSON body")
		return
	}

	approvals.mu.Lock()
	req, ok := approvals.pending[id]
	approvals.mu.Unlock()
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "no such access request (already decided, expired, or unknown)")
		return
	}

	decision := strings.ToLower(strings.TrimSpace(body.Decision))
	switch decision {
	case approvalPickApprove, approvalPickAlways, approvalPickAlwaysScoped, approvalPickDeny, "extend":
		setAuditDetail(r, decision+": "+req.perm)
		setAuditTargetConv(r, req.convID)
		setAuditTargetLabel(r, req.convTitle)
		setAuditGroup(r, req.targetGroup)
	}
	if req.peerAccess != nil && decision != "extend" {
		servePeerAccessDecision(w, r, req, decision, body.GrantTTLSeconds, body.GroupID, body.HTTPProxy, body.MaxUSD)
		return
	}
	switch decision {
	case approvalPickApprove, approvalPickAlways, approvalPickAlwaysScoped, approvalPickDeny:
		sent, fail := decideApproval(req, decision)
		if fail != nil {
			fail.Write(w)
			return
		}
		if sent {
			auditRowWritten(r) // recordApprovalDecision writes it, when the decision takes effect
		}
		out := map[string]any{"decision": decision}
		if decision == approvalPickAlwaysScoped {
			out["scope"] = req.scopeDisplay
		}
		writeJSON(w, http.StatusOK, out)
	case "extend":
		// Bounded so an unattended request still eventually auto-denies.
		// Default +5m; secs caps at 300 to match the daemon's AskHuman ceiling.
		extendBy := 5 * time.Minute
		if body.Secs > 0 {
			n := body.Secs
			if n > 300 {
				n = 300
			}
			extendBy = time.Duration(n) * time.Second
		}
		// The waiter clamps the new deadline to the caller's wait ceiling;
		// say so here, so the operator is not told about time the caller
		// will not wait for.
		capped := false
		if ceiling := req.waitCeiling(); !ceiling.IsZero() {
			if left := ceiling.Sub(approvalNow()); extendBy > left {
				extendBy, capped = max(left, 0), true
			}
		}
		select {
		case req.extend <- extendBy:
		default:
		}
		auditNothingDone(r) // more time is no decision
		writeJSON(w, http.StatusOK, map[string]any{"decision": "extend", "extended_by_secs": int(extendBy / time.Second), "capped": capped})
	default:
		writeError(w, http.StatusBadRequest, "invalid_arg", "decision must be approve, always, always_scoped, deny, or extend")
	}
}

// decideApproval sends the operator's decision on an agent's pending
// request (approve, always, always_scoped or deny) to its waiter, which
// applies it once. The Access-requests route and the board's mirrored
// question (approval_on_board.go) decide through it. "always" is gated on the
// request's AutoGrantable flag so a hand-crafted POST can't self-grant an
// ineligible slug even though the frontend hides the button.
// "always_scoped" is the narrow twin — same eligibility gate, plus the
// pending request must carry the scope its gate site derived; the scope is
// read from the pending request, never from the caller, so no caller can
// write a wider grant than the action the human is looking at. The send onto
// req.decision is non-blocking (the channel is buffered cap 1 and the waiter
// consumes exactly one); the waiter runs applyApprovalOutcome so audit +
// always-allow persistence happen exactly once for the decision that took
// effect. sent says the decision was queued: false when another was
// already.
func decideApproval(req *approvalRequest, decision string) (sent bool, fail *core.HumanReplyFailure) {
	var outcome approvalOutcome
	switch decision {
	case approvalPickApprove:
		outcome = outcomeApprove
	case approvalPickAlways:
		if !req.autoGrantable {
			return false, core.ReplyFail(http.StatusForbidden, "not_grantable", "this permission is not eligible for \"always allow\"")
		}
		outcome = outcomeApproveAlways
	case approvalPickAlwaysScoped:
		if !req.autoGrantable || !isScopedAutoGrantableSlug(req.perm) {
			return false, core.ReplyFail(http.StatusForbidden, "not_grantable", "this permission is not eligible for \"always allow\"")
		}
		if req.scopeJSON == "" {
			return false, core.ReplyFail(http.StatusBadRequest, "invalid_arg", errScopedAlwaysUnavailable.Error())
		}
		outcome = outcomeApproveAlwaysScoped
	case approvalPickDeny:
		outcome = outcomeDeny
	default:
		return false, core.ReplyFail(http.StatusBadRequest, "invalid_arg", "decision must be approve, always, always_scoped or deny")
	}
	select {
	case req.decision <- outcome:
		return true, nil
	default:
		return false, nil
	}
}
