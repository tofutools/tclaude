package agentd

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/bundletransfer"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

const PermAgentShare = "agent.share"
const PermAgentMove = "agent.move"

type fedShareAgentRequest struct {
	OmitManagedInstructions bool   `json:"omit_managed_instructions"`
	CarryPermissions        bool   `json:"carry_permissions"`
	DirectIfAllowed         bool   `json:"direct_if_allowed"`
	Cwd                     string `json:"cwd"`
	Landing                 string `json:"landing"`
	Agent                   string `json:"agent"`
	Peer                    string `json:"peer"`
	Group                   string `json:"group"`
	History                 bool   `json:"history"`
	AllowFlagged            bool   `json:"allow_flagged"`
}

func handleFederationShareAgent(w http.ResponseWriter, r *http.Request) {
	moving := strings.HasSuffix(r.URL.Path, "/move-agent")
	teleport, _ := r.Context().Value(teleportSourceContextKey{}).(*bundletransfer.TeleportIntent)
	caller, human, ok := authedCaller(w, r)
	if !ok {
		return
	}
	var in fedShareAgentRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		writeError(w, 400, "json", err.Error())
		return
	}
	peer, err := resolveFederationPeerOpt(in.Peer, false)
	if err != nil {
		writeFedErr(w, err)
		return
	}
	if in.Group == "" || len(in.Group) > 256 {
		writeError(w, 400, "group", "--group must name a receiving group on the peer")
		return
	}
	permission := PermAgentShare
	if moving {
		permission = PermAgentMove
		in.History = true
		if !peerSupportsAgentMoves(peer.InstanceID) {
			writeError(w, 409, "unsupported_peer", "peer has not advertised agent move support")
			return
		}
	}
	if teleport != nil {
		permission = PermSelfTeleport
	}
	if !human {
		if _, ok := requirePermission(w, r, permission, ActionContext{RemotePeer: peer.InstanceID, RemoteGroup: in.Group}); !ok {
			return
		}
	}
	source := caller
	if in.Agent != "" && in.Agent != "self" {
		res, _, err := agentwire.ResolveSelector(in.Agent)
		if err != nil {
			writeError(w, 404, "agent", err.Error())
			return
		}
		source = res.ConvID
	}
	if source == "" {
		writeError(w, 400, "agent", "select a source agent")
		return
	}
	if !human && source != caller {
		if _, ok := requireCrossAgentPermission(w, r, PermAgentBundleExport, source); !ok {
			return
		}
	}
	if teleport != nil && source != caller && !human {
		writeError(w, 403, "self_only", "teleport can only transfer the caller")
		return
	}
	if moving && teleport == nil {
		if _, ok := requireCrossAgentPermission(w, r, PermAgentRetire, source); !ok {
			return
		}
		// The source is retired after the peer confirms, with no request left
		// to count against, so the move would stop halfway.
		if spentSudoUse(r) {
			writeError(w, http.StatusForbidden, "sudo_uses_uncounted", "a move cannot use a use-limited sudo grant")
			return
		}
	}
	if in.CarryPermissions && !human {
		if _, ok := requirePermission(w, r, PermSelfTeleportPermissions, ActionContext{RemotePeer: peer.InstanceID, RemoteGroup: in.Group}); !ok {
			return
		}
	}
	b, err := collectAgentBundle(source, in.History)
	if err != nil {
		writeError(w, 400, "bundle_export", err.Error())
		return
	}
	defer func() { _ = b.Close() }()
	b.Manifest.Agent.CarryPermissions = in.CarryPermissions
	if b.Manifest.Agent.CarryPermissions {
		b.Manifest.Agent.Permissions = standingCarryRows(b.Manifest.Agent.Permissions)
	}
	if (moving || teleport != nil) && b.Manifest.History == nil {
		writeError(w, 400, "history_required", "moves and teleports require native conversation history")
		return
	}
	if flaggedCredentials(b.Manifest.Findings) && !in.AllowFlagged {
		writeJSON(w, 422, map[string]any{"error": "suspected credentials: use --allow-flagged or share without --history", "code": "flagged_credentials", "findings": b.Manifest.Findings})
		return
	}
	if b.Manifest.Agent.Origin != nil {
		b.Manifest.Agent.Origin.Trigger = arrivalTrigger(caller, source, human)
	}
	mailFenceToken, mailFenceAgent := "", ""
	mailFenceQueued := false
	defer func() {
		if mailFenceToken != "" && !mailFenceQueued {
			_ = db.ReleaseFederationMailFence(mailFenceAgent, mailFenceToken)
		}
	}()
	if moving && (teleport == nil || !teleport.Clone) && peerSupportsStableIdentity(peer.InstanceID) {
		identity, err := departingFederationIdentity(source)
		if err != nil {
			writeError(w, 409, "identity", err.Error())
			return
		}
		b.Manifest.Agent.Identity = identity
		if peerSupportsHomeMail(peer.InstanceID) && (identity.Home == arrivalNode() || peerSupportsHomeMail(identity.Home)) {
			identity.Mail = true
			mailFenceToken, mailFenceAgent = db.NewAgentID(), identity.Agent
			if err = db.FenceFederationMail(identity.Agent, mailFenceToken, time.Now().Add(bundletransfer.DefaultTTL)); err != nil {
				writeError(w, 409, "mailbox_moving", err.Error())
				return
			}
			b.MailDeliveries, err = db.ListFederationMailDeliveries(identity.Agent)
			if err != nil {
				writeError(w, 500, "mail_ledger", err.Error())
				return
			}
			b.Manifest.MailLedger = true
		}
	}
	if !omitManagedInstructions(w, r, &b.ManagedInstructions, in.OmitManagedInstructions) {
		return
	}
	if len(b.ManagedInstructions) > 0 {
		raw, _, catalogErr := db.GetFederationCatalog(peer.InstanceID)
		var catalog proto.CatalogPayload
		if catalogErr != nil || json.Unmarshal([]byte(raw), &catalog) != nil || catalog.ManagedInstructions != 1 {
			writeError(w, 409, "managed_instructions_unsupported", "peer cannot receive managed instructions; upgrade it or explicitly omit them")
			return
		}
	}
	format := agentArchiveBundle
	if peerSupportsPAFBundles(peer.InstanceID) {
		format = agentArchivePAF
	}
	archive, err := archiveAgentTransfer(b, format, true)
	if err != nil {
		writeError(w, 400, "bundle_export", err.Error())
		return
	}
	defer func() { _ = archive.Close(); _ = os.Remove(archive.Name()) }()
	if err := r.Context().Err(); err != nil {
		writeError(w, 400, "bundle_export", err.Error())
		return
	}
	summary := "Agent bundle: configuration only"
	if b.Manifest.History != nil {
		summary = "Agent bundle: configuration and conversation history"
	}
	d, err := bundletransfer.NewFile(agentTransferType(), archive, summary, time.Now().Add(bundletransfer.DefaultTTL))
	if err != nil {
		writeError(w, 400, "bundle_export", err.Error())
		return
	}
	if mailFenceToken != "" {
		if err = db.BindFederationMailFence(mailFenceAgent, mailFenceToken, d.ID); err != nil {
			writeError(w, 500, "mail_fence", err.Error())
			return
		}
	}
	d.Group = in.Group
	backupQueued := false
	defer func() {
		if teleport != nil && teleport.KeepPausedBackup && !backupQueued {
			teleportLeaseMu.Lock()
			defer teleportLeaseMu.Unlock()
			if l, e := db.GetFederationTeleportLease("out", peer.InstanceID, d.ID); e == nil && l != nil && l.State == "reserved" {
				l.State = "released"
				_, _ = db.TransitionFederationTeleportLease(*l, "")
			}
		}
	}()
	if teleport != nil {
		rt := currentFederation()
		if rt == nil {
			writeError(w, 503, "offline", "federation disconnected")
			return
		}
		mode, lease, err := prepareRequesterLease(r, caller, peer, d.ID, "teleport", teleport.Credentials)
		if err != nil {
			writeError(w, 403, "requester_pays", err.Error())
			return
		}
		teleport.Credentials, teleport.ModelLease = mode, lease
		teleport.Hops = append(teleport.Hops, bundletransfer.TeleportHop{Offer: d.ID, FromInstance: rt.id.ID(), FromAgent: teleport.SourceAgent, ToInstance: peer.InstanceID, ToGroup: in.Group, At: time.Now().UTC()})
		if err := validateTeleportLimits(teleport, peer.InstanceID, teleportLocalLimits()); err != nil {
			writeError(w, 409, "teleport_limit", err.Error())
			return
		}
		d.Teleport = teleport
		if teleport.KeepPausedBackup {
			if err := reserveTeleportBackup(peer.InstanceID, d.ID, teleport.SourceAgent, source, d.ExpiresAt, teleport.BackupRenewSeconds); err != nil {
				writeError(w, 409, "dormant_quota", err.Error())
				return
			}
		}
		if err := db.RecordFederationTeleport(db.FederationTeleport{Direction: "out", Peer: peer.InstanceID, Offer: d.ID, State: "offered", Intent: *teleport}, teleportLocalLimits()); err != nil {
			writeError(w, 429, "teleport_limit", err.Error())
			return
		}
	}

	if moving {
		aid, err := db.AgentIDForConv(source)
		if err != nil || aid == "" {
			writeError(w, 409, "source", "source must be an active local agent")
			return
		}
		a, err := db.GetAgent(aid)
		if err != nil || a == nil || !a.Active() || a.CurrentConvID != source {
			writeError(w, 409, "source", "source generation changed")
			return
		}
		d.Move = &bundletransfer.MoveIntent{SourceAgent: aid, SourceConv: source}
		if teleport == nil {
			d.Move.DirectIfAllowed, d.Move.Cwd, d.Move.Landing = in.DirectIfAllowed && peerSupportsDirectAgentMoves(peer.InstanceID), in.Cwd, in.Landing
		}
	}
	o := db.FederationBundleOffer{Descriptor: d, Peer: peer.InstanceID, Direction: "out", State: "pending"}
	fromConv := ""
	if !human {
		fromConv = caller
		o.SenderAgent, _ = db.AgentIDForConv(caller)
	}
	fedBundleMu.Lock()
	defer fedBundleMu.Unlock()
	if _, err = db.InsertFederationBundleOffer(o, agentTransferType()); err != nil {
		writeError(w, 409, "quota", err.Error())
		return
	}
	cleanup := func() {
		_ = fedBundleSpool().Remove("out", peer.InstanceID, d.ID)
		_ = db.DeleteFederationBundleOffer("out", peer.InstanceID, d.ID)
		_ = db.DeleteFederationAgentMove("out", peer.InstanceID, d.ID)
	}
	if moving {
		m := db.FederationAgentMove{Identity: b.Manifest.Agent.Identity, Disposition: "pending_acceptance", Teleport: teleport != nil, Direction: "out", Peer: peer.InstanceID, ID: d.ID, State: "awaiting_confirmation", SourceAgent: d.Move.SourceAgent, SourceConv: source, SHA256: d.SHA256, Human: human, Group: in.Group, ExpiresAt: d.ExpiresAt}
		if d.Move.DirectIfAllowed {
			m.Disposition = "checking"
		}
		if !human {
			m.Initiator, _ = db.AgentIDForConv(caller)
			if a := peerActionFromRequest(r); a != nil {
				m.Initiator = "peer:" + a.peer
				m.Human = false
			}
		}
		groups, e := db.ListGroupsForConv(source)
		if e != nil {
			cleanup()
			writeError(w, 500, "groups", e.Error())
			return
		}
		for _, g := range groups {
			m.SourceGroups = append(m.SourceGroups, g.ID)
		}
		if e = db.InsertFederationAgentMove(m); e != nil {
			cleanup()
			writeError(w, 409, "move", e.Error())
			return
		}
	}
	if err = fedBundleSpool().Receive("out", peer.InstanceID, d, archive); err != nil {
		cleanup()
		writeError(w, 500, "spool", err.Error())
		return
	}
	row, err := queueFederatedEnvelope(fedOutgoing{EnvelopeID: d.ID, FromConv: fromConv, Peer: peer, Kind: proto.KindBundleOffer, ToLabel: in.Group + "@" + peerDisplay(peer), Subject: "agent offer " + d.ID, Preview: summary, Ttl: time.Until(d.ExpiresAt), Payload: d})
	if err != nil {
		cleanup()
		writeFedErr(w, err)
		return
	}
	mailFenceQueued = true
	backupQueued = true
	o.Descriptor.Inline = nil
	if teleport != nil {
		auditRowWritten(r)
		recordFederationAudit("teleport.send", peer.InstanceID, teleport.SourceAgent, in.Group, fmt.Sprintf("offer=%s chain=%s hop=%d credentials=%s clone=%t", d.ID, teleport.Chain, len(teleport.Hops), teleport.Credentials, teleport.Clone), 200)
	}
	setAuditTargetLabel(r, in.Group+"@"+peerDisplay(peer))
	disposition := "pending_acceptance"
	if d.Move != nil && d.Move.DirectIfAllowed {
		disposition = "checking"
	}
	writeJSON(w, 200, map[string]any{"move_id": d.ID, "disposition": disposition, "offer": o, "envelope_id": row.EnvelopeID, "state": row.State, "findings": b.Manifest.Findings, "warnings": b.Manifest.Warnings, "receiver_decides": true, "source_repo": b.Manifest.Agent.Paths.RepoURL})
}

type fedBundleImportRequest struct {
	DropPermissions           bool `json:"drop_permissions"`
	AllowSensitivePermissions bool `json:"allow_sensitive_permissions"`
	configBundleRequest
	Cwd                     string   `json:"cwd"`
	Worktree                string   `json:"worktree"`
	Group                   string   `json:"group"`
	Name                    string   `json:"name"`
	SkipHistory             bool     `json:"skip_history"`
	ApproveManagedScripts   string   `json:"approve_managed_scripts"`
	OmitManagedInstructions bool     `json:"omit_managed_instructions"`
	Landing                 string   `json:"landing"`
	Set                     []string `json:"set"`
	// Keep, KeepNone and KeepDigest are a human's confirm list selection for a
	// teleport or move accepted by hand.
	Keep       []string `json:"keep,omitempty"`
	KeepNone   bool     `json:"keep_none,omitempty"`
	KeepDigest string   `json:"keep_digest,omitempty"`
}

func federationOfferProvenance(o *db.FederationBundleOffer) map[string]any {
	return map[string]any{"id": o.Descriptor.ID, "peer": o.Peer, "sender_agent": o.SenderAgent, "type": o.Descriptor.Type, "sha256": o.Descriptor.SHA256, "expires_at": o.Descriptor.ExpiresAt, "requested_group": o.Descriptor.Group, "group_id": o.GroupID, "move": o.Descriptor.Move, "teleport": o.Descriptor.Teleport}
}

// Caller holds fedBundleMu across validation, reservation and the normal
// bundle importer. A durable reserved identity prevents an interrupted apply
// from silently spawning another agent when the operator retries.
// offerKeepsItsPosture says whether an accepted offer lands as a move rather than
// a file. Its teleport or move label comes from the sender, so the label counts
// only from a peer this receiver trusts with moves into that group.
func offerKeepsItsPosture(o *db.FederationBundleOffer, groupID int64) bool {
	return (o.Descriptor.Teleport != nil || o.Descriptor.Move != nil) &&
		fedPeerAllows(o.Peer, groupID, PermAgentsTeleportReceive)
}

func importFederationAgentOffer(w http.ResponseWriter, r *http.Request, o *db.FederationBundleOffer, in *fedBundleImportRequest) {
	subscriptionOffer := false
	if o.Descriptor.Teleport != nil {
		if teleportFrozen() {
			writeError(w, 409, "teleport_frozen", "teleports are frozen by the operator")
			return
		}
		mode, err := pendingTeleportCredentials(o.Peer, o.Descriptor.Teleport.Credentials)
		if err != nil {
			writeError(w, 409, "teleport_credentials", err.Error())
			return
		}
		// On the sender's Claude subscription: its token, when it arrived,
		// goes to the launch; without it the agent lands offline, marked,
		// for its owner to send it again. A preview only looks; the token is
		// taken once an apply has launched (or may have).
		if mode == claudeSubscriptionMode {
			subscriptionOffer = true
			h, ok := peekOfferClaudeSubscription(o.Peer, o.Descriptor.ID)
			if !ok {
				h = claudeSubscriptionHandoff{peer: o.Peer}
			}
			r = r.WithContext(withClaudeSubscription(r.Context(), h))
		}
	}
	if o.Descriptor.Teleport != nil && in.SkipHistory {
		writeError(w, 400, "history_required", "teleports cannot skip history")
		return
	}
	if o.Descriptor.Move != nil && in.SkipHistory {
		writeError(w, 400, "history_required", "moves cannot skip history")
		return
	}
	if len(in.Only) > 0 || len(in.Skip) > 0 || in.Replace {
		writeError(w, 400, "selector", "agent offers use --skip-history; config selectors and --replace do not apply")
		return
	}
	g, err := db.GetAgentGroupByID(o.GroupID)
	if in.Group != "" {
		g, err = db.GetAgentGroupByName(in.Group)
	}
	if err != nil || g == nil || g.IsArchived() || !fedPeerAllows(o.Peer, g.ID, PermAgentsReceive) && (o.Descriptor.Teleport == nil || !fedPeerAllows(o.Peer, g.ID, PermAgentsTeleportReceive)) {
		writeError(w, 403, "admission", "receiving group must grant this peer agents.receive")
		return
	}
	if in.Apply && o.ImportAgent != "" {
		writeJSON(w, 409, map[string]any{"code": "launch_reserved", "error": "an earlier apply may have launched an agent; inspect the reserved identity before declining this offer", "agent_id": o.ImportAgent, "offer": federationOfferProvenance(o)})
		return
	}
	archive, err := fedBundleSpool().Open("in", o.Peer, o.Descriptor)
	if err != nil {
		writeError(w, 500, "spool", err.Error())
		return
	}
	defer archive.Close()
	if err = o.Descriptor.VerifyReader(archive); err != nil {
		writeError(w, 400, "bundle", err.Error())
		return
	}
	var teleportRow *db.FederationTeleport
	if o.Descriptor.Teleport != nil {
		teleportRow, err = db.GetFederationTeleport("in", o.Peer, o.Descriptor.ID)
		if err != nil || teleportRow == nil {
			writeError(w, 503, "teleport_provenance", "teleport provenance unavailable")
			return
		}
		if err := checkTeleportRepo(teleportRow, g.ID); err != nil {
			writeError(w, 409, "teleport_repo", err.Error())
			return
		}

	}
	if teleportRow != nil {
		if err := checkRequesterPays(o.Peer, g.ID, teleportRow.Credentials, teleportRow.Intent.ModelLease, true); err != nil {
			writeError(w, 409, "requester_pays", err.Error())
			return
		}
	}
	bundle, losses, err := decodeAgentOffer(archive)
	if err != nil {
		writeError(w, 400, "bundle", err.Error())
		return
	}
	defer func() { _ = bundle.Close() }()
	identity := stableOfferIdentity(o, bundle)
	if identity != nil {
		if identity.Agent != o.Descriptor.Move.SourceAgent || !proto.ValidAgentRef(identity.Agent) || !proto.ValidInstanceID(identity.Home) {
			writeError(w, 409, "identity", "stable identity does not match offered source")
			return
		}
	}
	arrival := arrivalFromOffer(o, bundle.Manifest.Agent)
	landing, err := resolveFederationLanding(r.Context(), o, g, bundle.Manifest.Agent.Paths, in, teleportRow)
	if err != nil || landing.Preview.Cwd == "" || !landing.Preview.Exists && !landing.Preview.CheckoutRequired {
		code, status, message := "landing_unresolved", 409, "no receiving working directory resolved"
		if err != nil {
			code, message = "landing_candidate_changed", err.Error()
			if in.Cwd != "" {
				code, status = "landing_unowned", 403
			}
		} else if landing.Preview.Cwd != "" {
			code, message = "landing_missing", "selected receiving directory does not exist"
		}
		writeJSON(w, status, map[string]any{"code": code, "error": federationLandingError(message), "landing": landing.Preview, "offer": federationOfferProvenance(o)})
		return
	}
	// Preview is side-effect free. The inner importer validates the existing
	// receiver clone while the outer response names the planned isolated tree.
	innerCwd := landing.Preview.Cwd
	if landing.repo != nil {
		innerCwd = landing.repo.Definition.Clone
	}
	q := url.Values{"group": {g.Name}, "cwd": {innerCwd}, "worktree": {in.Worktree}, "name": {in.Name}}
	if in.KeepPaths {
		q.Set("keep_paths", "true")
	}
	if in.SkipHistory {
		q.Set("skip_history", "true")
	}
	if in.OmitManagedInstructions {
		q.Set("omit_managed_instructions", "true")
	}
	q.Set("approve_managed_scripts", in.ApproveManagedScripts)
	q["set"] = append([]string{}, in.Set...)
	for name, value := range in.Values {
		q.Add("set", name+"="+value)
	}
	invoke := func(apply bool, reserved string) *httptest.ResponseRecorder {
		query := maps.Clone(q)
		if apply {
			query.Set("apply", "true")
		}
		inner := r.Clone(context.WithValue(r.Context(), permissionCarryContextKey{}, permissionCarryPolicy{Peer: o.Peer, GroupID: g.ID, Group: g.Name, Enabled: bundle.Manifest.Agent.CarryPermissions && !in.DropPermissions, AllowSensitive: in.AllowSensitivePermissions && teleportLandingFromRequest(r) == nil}))
		inner = inner.WithContext(context.WithValue(inner.Context(), arrivalContextKey{}, arrival))
		arrival.Reason = landing.Preview.Reason

		if o.Descriptor.Teleport != nil {
			inner = inner.WithContext(context.WithValue(inner.Context(), teleportOfferContextKey{}, o))
		}
		if offerKeepsItsPosture(o, g.ID) {
			inner = inner.WithContext(context.WithValue(inner.Context(), acceptedMoveContextKey{}, true))
		}
		if confirmation := newOfferConfirmation(r, o, in); confirmation != nil {
			inner = inner.WithContext(context.WithValue(inner.Context(), offerConfirmKey{}, confirmation))
		}
		inner.URL = &url.URL{Path: "/v1/agent-bundle/import", RawQuery: query.Encode()}
		inner = inner.WithContext(context.WithValue(inner.Context(), agentBundleDataContextKey{}, bundle))
		inner = inner.WithContext(context.WithValue(inner.Context(), agentBundleLossesContextKey{}, losses))
		inner.Body = http.NoBody
		inner.ContentLength = 0
		if !apply {
			// The look before the import says nothing of the import's own row.
			inner = inner.WithContext(context.WithValue(inner.Context(), core.AuditResultContextKey{}, &core.AuditResult{}))
		}
		if identity != nil && apply {
			inner = inner.WithContext(context.WithValue(inner.Context(), federationIdentityLaunchKey{}, federationIdentityLaunch{reserved, o.Descriptor.ID}))
		}
		if reserved != "" {
			inner = inner.WithContext(context.WithValue(inner.Context(), reservedAgentIDContextKey{}, reserved))
		}
		rec := httptest.NewRecorder()
		handleAgentBundleImport(rec, inner)
		return rec
	}
	rec := invoke(false, "")
	if rec.Code == 200 && in.Apply {
		// The existing importer checks paths before entering spawn. Preserve its
		// diagnostics without reserving a launch for an unresolved preview.
		var preview agentBundlePreview
		if err = json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
			writeError(w, 500, "preview", err.Error())
			return
		}
		if preview.Cwd == "" || len(preview.Unresolved) > 0 {
			writeJSON(w, 409, map[string]any{"code": "unresolved_paths", "error": "resolve paths before applying", "preview": preview, "offer": federationOfferProvenance(o)})
			return
		}
		reserved := db.NewAgentID()
		if identity != nil {
			reserved = identity.Agent
		}
		if authority := teleportLandingFromRequest(r); authority != nil {
			if identity == nil {
				reserved = authority.record.TargetAgent
			} else {
				authority.record.TargetAgent = reserved
			}
			if err := authority.check(); err != nil {
				writeError(w, 403, "teleport_revoked", err.Error())
				return
			}
			if identity == nil {
				if err := db.RecordFederationWorkerDefaults(reserved, authority.record.WorkerDefaults); err != nil {
					writeError(w, 503, "worker_defaults", err.Error())
					return
				}
			}
		}
		if teleportRow != nil && teleportRow.Intent.ModelLease != "" {
			proxy := strings.Split(strings.TrimPrefix(teleportRow.Credentials, "proxy:"), "@")[0]
			if err := db.RecordModelProxyWorkerLease(db.ModelProxyWorkerLease{Worker: reserved, Gateway: o.Peer, Lease: teleportRow.Intent.ModelLease, Request: o.Descriptor.ID, Kind: "teleport", Proxy: proxy}); err != nil {
				writeError(w, 503, "requester_pays", err.Error())
				return
			}
		}
		if identity != nil {
			if _, err := db.ReserveFederationIdentity(*identity, arrivalNode(), o.Peer, o.Descriptor.ID); err != nil {
				writeError(w, 409, "identity_conflict", err.Error())
				return
			}
		}
		if identity != nil && bundle.Manifest.MailLedger {
			if err := db.ImportFederationMailDeliveries(reserved, bundle.MailDeliveries); err != nil {
				_ = db.ReleaseFederationIdentity(reserved, o.Descriptor.ID)
				writeError(w, 503, "mail_ledger", err.Error())
				return
			}
		}
		if identity != nil {
			var defaults *db.FederationWorkerDefaults
			if authority := teleportLandingFromRequest(r); authority != nil {
				defaults = authority.record.WorkerDefaults
			}
			if err := db.ReplaceFederationArrivalWorkerDefaults(reserved, o.Descriptor.ID, defaults); err != nil {
				_ = db.ReleaseFederationIdentity(reserved, o.Descriptor.ID)
				writeError(w, 503, "worker_defaults", err.Error())
				return
			}
		}
		if err = db.ReserveFederationBundleImport(o.Peer, o.Descriptor.ID, reserved); err != nil {
			if identity != nil {
				_ = db.ReleaseFederationIdentity(reserved, o.Descriptor.ID)
			}
			writeError(w, 409, "launch_reserved", err.Error())
			return
		}
		o.ImportAgent = reserved
		releaseUnlaunched := func() {
			if released, err := db.ReleaseUnlaunchedFederationBundleImport(o.Peer, o.Descriptor.ID, reserved); err == nil && released {
				o.ImportAgent = ""
				if identity != nil {
					_ = db.ReleaseFederationIdentity(reserved, o.Descriptor.ID)
				}
				_ = db.DeleteFederationAgentMove("in", o.Peer, o.Descriptor.ID)
				cleanupReleasedFederationLanding(o)
			}
		}

		// Persist ownership before creating the isolated tree. A crash at any
		// later point retains the existing reserved-launch inspection contract.
		if err := landing.prepare(r.Context(), g.ID); err != nil {
			releaseUnlaunched()
			writeJSON(w, 409, map[string]any{"code": "landing_candidate_changed", "error": err.Error(), "landing": landing.Preview})
			return
		}
		q.Set("cwd", landing.Preview.Cwd)
		defer func() {
			if landing.repo != nil && o.ImportAgent == "" {
				_ = os.RemoveAll(landing.root)
			}
		}()

		if o.Descriptor.Teleport != nil && teleportLandingFromRequest(r) == nil {
			row, err := db.GetFederationTeleport("in", o.Peer, o.Descriptor.ID)
			if err != nil || row == nil {
				releaseUnlaunched()
				writeError(w, 503, "teleport_reservation", "teleport provenance unavailable; reserved launch was not started")
				return
			}
			old := row.State
			row.TargetAgent, row.State = reserved, "admitting"
			if won, err := db.TransitionFederationTeleport(*row, old); err != nil || !won {
				releaseUnlaunched()
				writeError(w, 409, "teleport_reservation", "teleport changed; reserved launch was not started")
				return
			}
		}
		if o.Descriptor.Move != nil {
			if err = reserveIncomingAgentMove(o, bundle, reserved); err != nil {
				releaseUnlaunched()
				writeError(w, 400, "move", err.Error())
				return
			}
		}

		if teleportRow != nil && landing.checkout != nil {
			row, err := db.GetFederationTeleport("in", o.Peer, o.Descriptor.ID)
			if err != nil || row == nil {
				releaseUnlaunched()
				writeError(w, 503, "teleport_provenance", "cannot persist landing checkout; reserved launch was not started")
				return
			}
			row.Checkout = landing.checkout
			if won, err := db.TransitionFederationTeleport(*row, row.State); err != nil || !won {
				releaseUnlaunched()
				writeError(w, 409, "teleport_provenance", "teleport changed before dispatch")
				return
			}
			teleportRow = row
			if authority := teleportLandingFromRequest(r); authority != nil {
				authority.record.Checkout = landing.checkout
			}
		}
		liveGroup, groupErr := db.GetAgentGroupByID(g.ID)
		if groupErr != nil || liveGroup == nil || liveGroup.IsArchived() || !fedPeerAllows(o.Peer, g.ID, PermAgentsReceive) && (o.Descriptor.Teleport == nil || !fedPeerAllows(o.Peer, g.ID, PermAgentsTeleportReceive)) {
			releaseUnlaunched()
			writeError(w, 403, "admission", "receiving group admission changed before dispatch")
			return
		}
		q.Set("group", liveGroup.Name)
		if _, exists, err := federationLandingDirectory(landing.Preview.Cwd); err != nil || !exists {
			releaseUnlaunched()
			writeJSON(w, 409, map[string]any{"code": "landing_candidate_changed", "error": "landing directory changed before dispatch", "landing": landing.Preview})
			return
		}
		rec = invoke(true, reserved)
		// The launch holds its own copy of the token now. One that arrived
		// while it landed offline without it goes to the landed agent.
		defer func() {
			if !subscriptionOffer || o.ImportAgent == "" {
				return
			}
			if h, ok := takeOfferClaudeSubscription(o.Peer, o.Descriptor.ID); ok {
				if marker, err := db.GetAgentClaudeSubscription(reserved); err == nil && marker != nil && marker.Peer == h.peer {
					if _, held := heldClaudeSubscription(reserved); !held {
						_ = holdClaudeSubscription(reserved, h)
					}
				}
			}
		}()
		if rec.Code == 200 {
			if err = db.SetFederationBundleOfferState("in", o.Peer, o.Descriptor.ID, "applied", ""); err != nil {
				writeError(w, 500, "receipt", fmt.Sprintf("launch accepted as %s but storing receipt failed: %v", reserved, err))
				return
			}
			_ = fedBundleSpool().Remove("in", o.Peer, o.Descriptor.ID)
			queueBundleResult(o, "applied")
		} else if released, err := db.ReleaseUnlaunchedFederationBundleImport(o.Peer, o.Descriptor.ID, reserved); err == nil && released {
			o.ImportAgent = ""
			if identity != nil {
				_ = db.ReleaseFederationIdentity(reserved, o.Descriptor.ID)
			}
			_ = db.DeleteFederationAgentMove("in", o.Peer, o.Descriptor.ID)
		} else {
			// Keep the reserved ID on uncertain failures. Discarding an offer never
			// stops a possibly late agent; the operator can inspect it first.
			_ = db.SetFederationBundleOfferState("in", o.Peer, o.Descriptor.ID, "ready", "launch attempt reserved as "+reserved+"; inspect it before declining or requesting another offer")
		}
		if o.Descriptor.Teleport != nil && teleportLandingFromRequest(r) == nil {
			if row, err := db.GetFederationTeleport("in", o.Peer, o.Descriptor.ID); err == nil && row != nil {
				row.State = "uncertain"
				if rec.Code == 200 {
					row.State = "landed"
				} else if o.ImportAgent == "" {
					row.State, row.TargetAgent = "pending", ""
					cleanupUnlaunchedTeleportCheckout(row)
				}
				_, _ = db.TransitionFederationTeleport(*row, "admitting")
				recordFederationAudit("teleport.land", o.Peer, row.TargetAgent, g.Name, fmt.Sprintf("offer=%s predecessor=%s credentials=%s state=%s", o.Descriptor.ID, row.Intent.SourceAgent, row.Credentials, row.State), rec.Code)
			}
		}
	}
	var response map[string]any
	if err = json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		writeError(w, 500, "import", err.Error())
		return
	}
	response["offer"] = federationOfferProvenance(o)
	response["landing"] = landing.Preview
	response["cwd"] = landing.Preview.Cwd
	if in.Apply {
		auditRowWritten(r)
		recordFederationAudit("agent.landing", o.Peer, o.ImportAgent, g.Name, fmt.Sprintf("offer=%s cwd=%q reason=%s", o.Descriptor.ID, landing.Preview.Cwd, landing.Preview.Reason), rec.Code)
	} else {
		auditNothingDone(r)
	}
	if o.Descriptor.Teleport != nil {
		response["credentials"], _ = pendingTeleportCredentials(o.Peer, o.Descriptor.Teleport.Credentials)
		response["git_ref"] = o.Descriptor.Teleport.GitRef
		if teleportRow != nil && teleportRow.Repo != nil {
			response["repo"] = teleportRow.Repo.Name
		}
		if teleportRow != nil && teleportRow.Checkout != nil {
			response["checkout_commit"] = teleportRow.Checkout.Commit
			response["checkout_resolution"] = teleportRow.Checkout.Resolution
		}
	}
	if o.ImportAgent != "" {
		response["reserved_agent_id"] = o.ImportAgent
	}
	writeJSON(w, rec.Code, response)
}
