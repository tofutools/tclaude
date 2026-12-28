package agentd

// Federation: linking this agentd to other instances through a tclaude-hub
// (epic tcl-ozzhre; design decisions recorded on tcl-bsejrl).
//
// Shape of the runtime:
//
//   - A durable ed25519 identity under the private data dir; the instance id
//     is derived from the key.
//   - An outbound, reconnecting hub client (pkg/federation/client). The hub
//     only routes; every authority decision is made here.
//   - Peers are trusted explicitly by the operator. Envelopes from untrusted
//     instances are dropped even when the hub admits them.
//   - Exports decide what this instance shows (catalog) and accepts (mail)
//     per peer. Catalogs are sent directly to each trusted peer as signed
//     envelopes, never published to the hub.
//   - Imports decide which local group may address which remote group.
//   - Mail is store-and-forward: a durable outbox row is written before
//     sending, retried until the peer acks or the envelope expires.
//
// Inbound envelopes are processed on a worker goroutine, never on the hub
// client's read goroutine: answering (acks, catalogs) waits for the hub's
// send_result, which that read goroutine delivers.

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/common/buildversion"
	"github.com/tofutools/tclaude/pkg/federation/client"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/paf"
)

const (
	// fedMailTTL is how long an outbound mail keeps retrying.
	fedMailTTL = 7 * 24 * time.Hour
	// fedControlTTL bounds catalogs, catalog requests, and acks. Generous
	// so modest clock skew between instances cannot silently drop acks.
	fedControlTTL = time.Hour
	// fedMaxInboundTTL rejects mail whose expiry lies further out than any
	// honest sender sets: the replay guard is kept until expiry, so an
	// unbounded expiry would mean an unbounded guard.
	fedMaxInboundTTL = fedMailTTL + 24*time.Hour
	// fedAckWait is how long a routed mail waits for an ack before it is
	// resent (receivers dedupe by envelope id).
	fedAckWait = 2 * time.Minute
	// fedCatalogRefresh re-sends catalogs so roster/presence stay fresh.
	fedCatalogRefresh = 2 * time.Minute
	// fedInboundMailPerMinute bounds mail accepted from one peer.
	fedInboundMailPerMinute = 30
)

// Polling cadence is independent of expiry, lease and acknowledgement windows.
var (
	fedOutboxTick     = 3 * time.Second
	fedSessionsTick   = 2 * time.Second
	fedCompletionTick = time.Second
)

// Ack refusal codes. Retryable codes leave the sender's outbox row queued.
const (
	fedCodeNotExported  = "not_exported"
	fedCodeUnknownAgent = "unknown_agent"
	fedCodeTooLarge     = "too_large"
	fedCodeRateLimited  = "rate_limited"
	fedCodeQueueFull    = "queue_full"
	fedCodeMalformed    = "malformed"
	fedCodeInternal     = "internal"
	// fedCodeNoRecipients: a group mail matched no current member.
	fedCodeNoRecipients = "no_recipients"
)

func fedRetryableCode(code string) bool {
	return code == "agent_moving" || code == fedCodeRateLimited || code == fedCodeQueueFull || code == fedCodeInternal
}

// FederationKeyPath is where this instance's signing key lives.
func FederationKeyPath() string {
	return filepath.Join(config.DataDir(), "federation", "instance.key")
}

var (
	fedIdentityMu sync.Mutex
	fedIdentity   *proto.Identity
)

// federationIdentity loads (creating on first use) this instance's identity.
func federationIdentity() (*proto.Identity, error) {
	recovery, recoveryErr := loadIdentityRecovery()
	if recoveryErr != nil {
		return nil, recoveryErr
	}
	if recovery.Pending {
		return nil, errors.New("local identity recovery is pending; resume federation identity recover-local --apply")
	}

	journal, journalErr := loadIdentityJournal()
	if journalErr != nil {
		return nil, journalErr
	}
	if journal.Pending && !time.Now().Before(journal.Chain[len(journal.Chain)-1].ActivateAt) {
		return nil, errors.New("identity rotation activation is pending")
	}
	fedIdentityMu.Lock()
	defer fedIdentityMu.Unlock()
	if fedIdentity != nil {
		return fedIdentity, nil
	}
	var id *proto.Identity
	var err error
	_, receiptErr := os.Stat(identityReceiptPath())
	if receiptErr != nil && !errors.Is(receiptErr, os.ErrNotExist) {
		return nil, receiptErr
	}
	if _, e := os.Stat(identityJournalPath()); e == nil || receiptErr == nil {
		id, err = proto.LoadIdentity(FederationKeyPath())
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	} else {
		id, err = proto.LoadOrCreateIdentity(FederationKeyPath())
	}
	if err != nil {
		return nil, err
	}
	if err = saveIdentityPublicFile(identityReceiptPath(), map[string]any{"instance_id": id.ID(), "public_key": id.Pub}); err != nil {
		return nil, err
	}
	fedIdentity = id
	return id, nil
}

func defaultFederationName() string {
	host, _ := os.Hostname()
	name := "tclaude"
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	if host != "" {
		name += "@" + host
	}
	return name
}

// fedRuntime is one live hub connection plus its workers.
type fedRuntime struct {
	catalogLocks     sync.Map          // peer instance id -> *sync.Mutex
	catalogStructure map[string]string // successfully published structure per peer, owned by inboundLoop

	peerViewsMu sync.Mutex
	peerViews   *fedPeerViewState
	healthMu    sync.Mutex
	health      *fleetHealthState

	modelsMu          sync.Mutex
	models            *fedModelState
	enrollmentMu      sync.Mutex
	enrollmentPending map[string]fedEnrollmentPending
	enrollmentRates   map[string][]time.Time
	enrollmentGlobal  []time.Time
	trustReqMu        sync.Mutex
	trustReq          fedTrustRequestState

	agentStatusMu   sync.Mutex
	agentStatusSent map[string]fedStatusSent
	nodeMu          sync.RWMutex
	nodeStatic      proto.NodeMetadata
	nodeWake        chan struct{}
	awayMu          sync.Mutex
	away            *fedAwayState
	awayWaiting     map[string]string
	bundleMu        sync.Mutex
	bundleWaiters   map[string]fedBundleWaiter
	bundleActive    map[string]bool
	id              *proto.Identity
	name            string
	cl              *client.Client
	ctx             context.Context
	cancel          context.CancelFunc
	wg              sync.WaitGroup

	// Serialize complete passes, including send-result writes, with explicit flushes.
	outboxMu sync.Mutex

	inbound chan fedInbound
	kick    chan struct{}

	mu                  sync.Mutex
	online              map[string]bool
	inLimiter           map[string][]time.Time
	routes              *fedRouteState
	sessionsMu          sync.Mutex
	sessionObservations map[string]fedSessionObservation
	sessionSent         map[string]string
	terminalsMu         sync.Mutex
	terminals           *fedTerminalState
	teleportLeases      teleportLeaseObservations
}

type fedInbound struct {
	from   string
	sealed *proto.Sealed
}

var (
	fedMu      sync.Mutex
	fedCurrent *fedRuntime
	// fedLifecycleMu serialises stop/start so concurrent reloads cannot
	// orphan a runtime (two clients with one identity would make the hub
	// replace each connection with the other forever).
	fedLifecycleMu sync.Mutex
)

func currentFederation() *fedRuntime {
	fedMu.Lock()
	defer fedMu.Unlock()
	return fedCurrent
}

// startFederation starts the hub client when config enables it. Errors are
// logged, never fatal: federation is an optional add-on to a local daemon.
func startFederation() {
	if restorehold.Held() {
		return
	}
	if _, err := completeLocalIdentityRecovery(false); err != nil {
		slog.Error("federation: local identity recovery failed", "error", err)
		return
	}

	if err := activateLocalIdentityRotation(time.Now()); err != nil {
		slog.Error("federation: rotation recovery failed", "error", err)
		return
	}
	if currentFederation() != nil {
		return
	}
	// Expire private payloads on restart even when federation was disabled.
	reconcileFederationBundleOffers()
	goBackground(reconcileFederationMoves)
	fedLifecycleMu.Lock()
	defer fedLifecycleMu.Unlock()
	cleanupFedTerminalIndicators()
	cfg, err := config.Load()
	if err != nil || cfg == nil || cfg.Federation == nil || !cfg.Federation.Enabled || cfg.Federation.HubURL == "" {
		return
	}
	if err := startFederationWith(cfg.Federation); err != nil {
		slog.Error("federation: not started", "error", err)
	}
}

// reloadFederation restarts the runtime from current config.
func reloadFederation() error {
	fedLifecycleMu.Lock()
	defer fedLifecycleMu.Unlock()
	stopFederationLocked()
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg == nil || cfg.Federation == nil || !cfg.Federation.Enabled || cfg.Federation.HubURL == "" {
		return nil
	}
	return startFederationWith(cfg.Federation)
}

func stopFederation() {
	fedLifecycleMu.Lock()
	defer fedLifecycleMu.Unlock()
	stopFederationLocked()
}

func stopFederationLocked() {
	fedMu.Lock()
	rt := fedCurrent
	fedCurrent = nil
	fedMu.Unlock()
	if rt != nil {
		rt.cancel()
		rt.stopTerminals()
		rt.wg.Wait()
		rt.stopRoutes()
		withdrawStaleFederationMirrors()
	}
}

// Construction seam allows flow tests to shrink retry delays without changing reconnect behavior.
var newFederationClient = client.New

func startFederationWith(fc *config.FederationConfig) error {
	if err := restorehold.Check(); err != nil {
		return err
	}
	id, err := federationIdentity()
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	var tlsCfg *tls.Config
	if fc.HubCAFile != "" {
		pem, err := os.ReadFile(fc.HubCAFile)
		if err != nil {
			return fmt.Errorf("hub_ca_file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return fmt.Errorf("hub_ca_file %s: no certificates", fc.HubCAFile)
		}
		tlsCfg = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	journal, err := loadIdentityJournal()
	if err != nil {
		return err
	}
	name := fc.Name
	if name == "" {
		name = defaultFederationName()
	}
	rt := &fedRuntime{
		id: id, name: name, nodeWake: make(chan struct{}, 1),
		inbound: make(chan fedInbound, 256), kick: make(chan struct{}, 1),
		online: map[string]bool{}, inLimiter: map[string][]time.Time{},
	}
	if fc.Away != nil {
		rt.away = &fedAwayState{FederationAwayConfig: *fc.Away, Epoch: newApprovalID()}
	}
	cl, err := newFederationClient(client.Options{
		RotationChain: journal.Chain,
		URL:           fc.HubURL, Identity: id, Name: name, Version: buildversion.AppVersion(),
		Invite: fc.Invite, TLS: tlsCfg, Logger: slog.Default(),
		OnDeliver: func(from string, s *proto.Sealed) {
			select {
			case rt.inbound <- fedInbound{from: from, sealed: s}:
			default:
				slog.Warn("federation: inbound queue full; dropping envelope", "from", from)
			}
		},
		OnDirectory: rt.onDirectory,
	})
	if err != nil {
		return err
	}
	rt.cl = cl
	ctx, cancel := context.WithCancel(context.Background())
	rt.ctx, rt.cancel = ctx, cancel
	withdrawStaleFederationMirrors()
	scheduleGrantExpiryBroadcast()
	rt.wg.Add(5)
	go func() { defer rt.wg.Done(); cl.Run(ctx) }()
	go func() { defer rt.wg.Done(); rt.inboundLoop(ctx) }()
	go func() { defer rt.wg.Done(); rt.outboxLoop(ctx) }()
	go func() { defer rt.wg.Done(); rt.nodeLoop(ctx) }()
	go func() { defer rt.wg.Done(); rt.runShareAlerts(ctx) }()
	startFleetMetadata(ctx, &rt.wg)

	fedMu.Lock()
	fedCurrent = rt
	fedMu.Unlock()
	slog.Info("federation: started", "instance", id.ID(), "hub", fc.HubURL, "name", name)
	return nil
}

func (rt *fedRuntime) kickOutbox() {
	select {
	case rt.kick <- struct{}{}:
	default:
	}
}

// onDirectory runs on the client's read goroutine: it only records
// presence and schedules work.
func (rt *fedRuntime) onDirectory(entries []proto.DirectoryEntry) {
	goBackground(func() { rt.observeIdentityChains(entries) })
	now := map[string]bool{}
	for _, e := range entries {
		if e.Online {
			now[e.InstanceID] = true
		}
	}
	rt.mu.Lock()
	var cameOnline []string
	for id := range now {
		if !rt.online[id] {
			cameOnline = append(cameOnline, id)
		}
	}
	rt.online = now
	rt.mu.Unlock()
	rt.observeFleetPresence(now, time.Now())
	if len(cameOnline) == 0 {
		return
	}
	goBackground(func() {
		peers := []db.FederationPeer{}
		for _, id := range cameOnline {
			if p, _ := db.GetFederationPeer(id); p != nil {
				peers = append(peers, *p)
			}
		}
		sharedStatus := rt.sharedStatusForPeers(peers)
		for _, id := range cameOnline {
			if p, _ := db.GetFederationPeer(id); p != nil {
				rt.sendCatalog(id, sharedStatus)
				rt.sendControl(id, proto.KindCatalogReq, "", struct{}{})
			}
		}
		rt.kickOutbox()
	})
}

func (rt *fedRuntime) isOnline(id string) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.online[id]
}

// broadcastCatalogs re-sends catalogs to every online trusted peer.
func (rt *fedRuntime) broadcastCatalogs() {
	peers, err := db.ListFederationPeers()
	if err != nil {
		return
	}
	sharedStatus := rt.sharedStatusForPeers(peers)
	for _, p := range peers {
		if rt.isOnline(p.InstanceID) {
			rt.sendCatalog(p.InstanceID, sharedStatus)
		}
	}
}

// broadcastFederationCatalogs is the hook for export/membership changes.
func broadcastFederationCatalogs() {
	peerReads.invalidate("")
	if rt := currentFederation(); rt != nil {
		goBackground(rt.broadcastCatalogs)
	}
}

// sendControl seals and sends a best-effort control envelope. Only trusted
// peers are ever addressed: the payload is encrypted to the key pinned at
// trust time.
func (rt *fedRuntime) sendControl(to, kind, inReplyTo string, payload any) bool {
	if hook := controlSendHook.Load(); hook != nil {
		(*hook)(kind)
	}
	peer, err := db.GetFederationPeer(to)
	if err != nil || peer == nil {
		return false
	}
	env, err := proto.NewEnvelope(rt.id, kind, proto.Endpoint{Name: rt.name}, proto.Endpoint{Instance: to}, fedControlTTL, payload)
	if err != nil {
		return false
	}
	env.InReplyTo = inReplyTo
	return rt.deliverControl(to, peer, env)
}

// controlSendHook lets flow tests hold a control envelope before anything is
// read for it. nil in production.
var controlSendHook atomic.Pointer[func(kind string)]

// sendControlEnvelope is sendControl for an envelope the caller built itself,
// for a request whose answer must be bound to that envelope's ID.
func (rt *fedRuntime) sendControlEnvelope(to string, env *proto.Envelope) bool {
	peer, err := db.GetFederationPeer(to)
	if err != nil || peer == nil {
		return false
	}
	return rt.deliverControl(to, peer, env)
}

func (rt *fedRuntime) deliverControl(to string, peer *db.FederationPeer, env *proto.Envelope) bool {
	kind := env.Kind
	sealed, err := proto.Seal(rt.id, env, ed25519.PublicKey(peer.PubKey))
	if err != nil {
		slog.Warn("federation: seal failed", "kind", kind, "error", err)
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := rt.cl.Send(ctx, to, sealed)
	if err != nil {
		slog.Debug("federation: control send failed", "kind", kind, "to", to, "error", err)
		return false
	}
	if res.Status != proto.SendDelivered {
		slog.Debug("federation: control not delivered", "kind", kind, "to", to, "status", res.Status, "code", res.Code)
		return false
	}
	return true
}

func (rt *fedRuntime) sendCatalog(peer string, status ...*statusSnapshot) bool {
	// Catalogs are replacements. Serialize construction through delivery for
	// each peer so a slow build under old trust cannot arrive after a newer
	// downgrade/withdrawal and restore the peer's stale view.
	lock, _ := rt.catalogLocks.LoadOrStore(peer, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()

	cat, err := buildFederationCatalog(peer, status...)
	if err != nil {
		slog.Warn("federation: build catalog failed", "peer", peer, "error", err)
		return false
	}
	catalogBuiltTestHook(cat)
	delivered := rt.sendControl(peer, proto.KindCatalog, "", cat)
	// Catalog requests must not turn a 30s node heartbeat into fanout traffic.
	// Wake only to populate the initial static probe; later catalogs read cache.
	rt.nodeMu.RLock()
	needsProbe := rt.nodeStatic.Schema != 1
	rt.nodeMu.RUnlock()
	if needsProbe {
		rt.wakeNodes()
	}
	return delivered
}

// catalogBuiltHook lets flow tests hold a built catalog while its per-peer
// catalog lock is still held, i.e. a slow build under old trust. nil in
// production.
var catalogBuiltHook struct {
	sync.RWMutex
	fn func(*proto.CatalogPayload)
}

func catalogBuiltTestHook(cat *proto.CatalogPayload) {
	catalogBuiltHook.RLock()
	fn := catalogBuiltHook.fn
	catalogBuiltHook.RUnlock()
	if fn != nil {
		fn(cat)
	}
}

// buildFederationCatalog lists what this instance exports to peer: groups
// exported to the peer or to every peer, with members when the export
// grants roster, and presence when it grants presence.
func buildFederationCatalog(peer string, status ...*statusSnapshot) (*proto.CatalogPayload, error) {
	var sharedStatus *statusSnapshot
	if len(status) > 0 {
		sharedStatus = status[0]
	}
	groups, err := db.ListAgentGroups()
	if err != nil {
		return nil, err
	}
	caps := map[int64]map[string]bool{}
	names := map[int64]string{}
	grants := newFedGrantResolver().seedGroups(groups)
	for _, group := range groups {
		if group.IsArchived() || !grants.allows(peer, group.ID, "") {
			continue
		}
		caps[group.ID] = map[string]bool{}
		names[group.ID] = group.Name
		for slug, cap := range federationPeerSlugs {
			if grants.allows(peer, group.ID, slug) {
				caps[group.ID][cap] = true
			}
		}
		if !caps[group.ID][proto.CapMail] {
			delete(caps[group.ID], proto.CapAttachments)
		}
	}
	cat := &proto.CatalogPayload{PeerProposals: true, AgentBundleChunks: true, RequesterPays: 1, ClaudeSubscription: 2, TeleportBackups: true, AgentTeleports: 1, ResilienceSnapshots: 2, AgentMoves: true, PAFVersions: paf.ReadVersions(), ManagedInstructions: 1, StableAgentIdentity: true, HomeRoutedMail: true, DirectAgentMoves: true, JobOutput: true, PeerViewAgents: true, ChatNotices: chatMachinesOn(), ChatConfirms: chatMachinesOn(), SpawnThreads: chatMachinesOn(), Groups: []proto.CatalogGroup{}, NodeAt: time.Now().UTC()}
	if fedPeerReadsNode(peer) {
		cat.Node = localNodeMetadata()
	}
	for gid, cs := range caps {
		g := proto.CatalogGroup{Name: names[gid]}
		opaque, err := db.FederationGroupIdentity(gid)
		if err != nil {
			return nil, err
		}
		g.ID = opaque
		if cs[proto.CapGroupVisibility] {
			members, err := db.ListAgentGroupMembers(gid)
			if err != nil {
				return nil, err
			}
			n := len(members)
			g.MemberCount = &n
		}
		if cs[proto.CapSpawn] {
			g.SpawnProfiles = selectableSpawnProfiles(peer, gid)
		}
		for _, c := range proto.AllCaps {
			if cs[c] {
				g.Caps = append(g.Caps, c)
			}
		}
		if grp, _ := db.GetAgentGroupByID(gid); grp != nil {
			g.Description = grp.Descr
		}
		if g.HasCap(proto.CapRoster) || g.HasCap(proto.CapMail) || g.HasCap(proto.CapPresence) {
			members, err := db.ListAgentGroupMembers(gid)
			if err != nil {
				return nil, err
			}
			for _, m := range members {
				agentID, _ := db.AgentIDForConv(m.ConvID)
				if agentID == "" {
					continue
				}
				if a, _ := db.GetAgent(agentID); a == nil || !a.Active() && !db.AgentAway(agentID) {
					continue
				}
				presence, _ := db.GetAgentFederationPresence(agentID)
				cm := proto.CatalogMember{Agent: agentID, Name: agentwire.TitleFor(m.ConvID), Role: m.Role}
				if g.HasCap(proto.CapPresence) {
					cm.FederationPresence = catalogFederationPresence(presence)
					cm.Presence = "offline"
					if isConvOnline(m.ConvID) {
						cm.Presence = "online"
					}
				}
				if g.HasCap(proto.CapPresence) && presence != nil && presence.State == "away" {
					cm.Presence = "away"
				}
				g.Members = append(g.Members, cm)
			}
			sort.Slice(g.Members, func(i, j int) bool { return g.Members[i].Name < g.Members[j].Name })
			// Mail or presence without roster still need identifiable
			// members, but only their ids and names: drop roles.
			if !g.HasCap(proto.CapRoster) {
				for i := range g.Members {
					g.Members[i].Role = ""
				}
			}
		}
		if g.HasCap(proto.CapAgentStatus) {
			if sharedStatus == nil {
				sharedStatus = gatheredStatusSnapshot()
			}
			g.AgentStatuses = fedGroupAgentStatuses(gid, sharedStatus)
			g.AgentStatusesAt = sharedStatus.observedAt
			g.AgentStatusesUpdatedAt = cat.NodeAt
		}
		if g.HasCap(proto.CapSessions) {
			g.Sessions = fedCatalogSessions(gid)
			g.SessionsAt = time.Now().UTC()
		}
		if g.HasCap(proto.CapRoutes) {
			g.Routes = fedCatalogRoutes(gid)
		}
		cat.Groups = append(cat.Groups, g)
	}
	sort.Slice(cat.Groups, func(i, j int) bool { return cat.Groups[i].Name < cat.Groups[j].Name })
	return cat, nil
}

func (rt *fedRuntime) inboundLoop(ctx context.Context) {
	refresh := time.NewTicker(fedCatalogRefresh)
	defer refresh.Stop()
	sessions := time.NewTicker(fedSessionsTick)
	defer sessions.Stop()
	completion := time.NewTicker(fedCompletionTick)
	defer completion.Stop()
	reconcileFederationSpawns()
	reconcileFederationJobs()
	reconcileFederationBundleOffers()
	goBackground(reconcileFederationMoves)
	for {
		select {
		case <-ctx.Done():
			return
		case in := <-rt.inbound:
			rt.handleInbound(in.from, in.sealed)
		case <-sessions.C:
			rt.flushFleetHealth(time.Now())
			rt.revokeStaleModelLeases()
			rt.pushCatalogStructureChanges()
			rt.pushSessionTransitions()
			rt.pushAgentStatuses()
			rt.observeAwayWaiting()
		case <-completion.C:
			rt.reconcileIdentityRotations()
			goBackground(func() { _ = activateLocalIdentityRotation(time.Now()) })
			reconcileFederationSpawns()
			reconcileFederationJobs()
			reconcileFederationBundleOffers()
			goBackground(reconcileFederationMoves)
		case <-refresh.C:
			pruneFederationJobLogs()
			rt.broadcastCatalogs()
			if err := db.PruneFederationSeen(time.Now()); err != nil {
				slog.Debug("federation: prune replay guard failed", "error", err)
			}
		}
	}
}

func (rt *fedRuntime) handleInbound(from string, sealed *proto.Sealed) {
	if rt.handleEnrollmentInbound(from, sealed) || rt.handleTrustRequestInbound(from, sealed) {
		return
	}

	peer, err := db.GetFederationPeer(from)
	if err != nil || peer == nil {
		slog.Debug("federation: dropping envelope from untrusted instance", "from", from)
		return
	}
	env, err := proto.Open(sealed, ed25519.PublicKey(peer.PubKey), rt.id, time.Now())
	if err != nil {
		slog.Warn("federation: rejecting envelope", "from", from, "error", err)
		return
	}
	switch env.Kind {
	case proto.KindIdentityRotation:
		var rotation proto.Rotation
		if err := json.Unmarshal(env.Payload, &rotation); err != nil || rotation.OldID != from {
			return
		}
		rt.observeIdentityChains([]proto.DirectoryEntry{{RotationChain: []proto.Rotation{rotation}}})
	case proto.KindCatalog:
		var cat proto.CatalogPayload
		if err := env.DecodePayload(&cat); err != nil {
			slog.Warn("federation: bad catalog", "from", from, "error", err)
			return
		}
		proto.SanitizeCatalog(&cat)
		peerReads.invalidate(from)
		previous, _, _ := fedCatalogFor(from)
		mergeNodePublication(&cat, previous, cat.NodeAt, env.CreatedAt)
		mergeCatalogAgentStatuses(&cat, previous, env.CreatedAt)
		// A slow full catalog must not roll back a newer transition push.
		if previous, _, err := fedCatalogFor(from); err == nil && previous != nil {
			for i := range cat.Groups {
				g := &cat.Groups[i]
				if !g.HasCap(proto.CapSessions) {
					continue
				}
				for _, old := range previous.Groups {
					if old.Name == g.Name && old.SessionsAt.After(g.SessionsAt) {
						g.Sessions, g.SessionsAt = old.Sessions, old.SessionsAt
					}
				}
			}
		}
		clean, err := json.Marshal(cat)
		if err != nil {
			return
		}
		if err := db.PutFederationCatalog(from, string(clean), time.Now()); err != nil {
			slog.Warn("federation: store catalog failed", "from", from, "error", err)
		} else {
			rt.observeFleetNode(from, &cat, time.Now())
		}

	case proto.KindAwayNotice:
		rt.acceptAwayNotice(peer, env)
	case proto.KindAwayAnswer:
		rt.acceptAwayAnswer(peer, env)
	case proto.KindModelLease:
		rt.acceptModelLease(peer, env)
	case proto.KindModelLeaseAnswer:
		rt.acceptModelLeaseAnswer(peer, env)
	case proto.KindModelOpen:
		rt.acceptModelOpen(peer, env)
	case proto.KindModelAnswer:
		rt.handleModelAnswer(peer, env)
	case proto.KindPeerViewOpen:
		rt.acceptPeerViewOpen(peer, env)
	case proto.KindPeerViewAnswer:
		rt.handlePeerViewAnswer(peer, env)
	case proto.KindTerminalFile:
		rt.acceptTerminalFile(peer, env)
	case proto.KindTerminalUpload:
		rt.acceptTerminalUpload(peer, env)
	case proto.KindSessionOpen:
		rt.acceptSessionOpen(peer, env)
	case proto.KindSessionAnswer:
		rt.handleSessionAnswer(peer, env)
	case proto.KindAgentStatusUpdate:
		rt.acceptAgentStatusUpdate(from, env)
	case proto.KindNodeUpdate:
		rt.acceptNodeUpdate(from, env)
	case proto.KindSessionsUpdate:
		rt.acceptSessionUpdate(from, env)
	case proto.KindPeerProposal:
		rt.acceptPeerProposal(peer, env)
	case proto.KindGroupLinkRevoke:
		rt.acceptGroupLinkRevoke(peer, env)
	case proto.KindPeerProposalDecision:
		rt.acceptPeerProposalDecision(peer, env)
	case proto.KindCatalogReq:
		rt.sendCatalog(from)
	case proto.KindMail, proto.KindOperatorMail:
		rt.acceptMail(peer, env)
	case proto.KindGroupMail:
		rt.acceptGroupMail(peer, env)
	case proto.KindChatNotice:
		rt.acceptChatNotice(peer, env)
	case proto.KindAck:
		rt.handleAck(env)
	case proto.KindJobFollow, proto.KindJobOutput:
		rt.wg.Add(1)
		go func() { defer rt.wg.Done(); rt.serveJobFollow(peer, env) }()
	case proto.KindJobFollowAnswer:
		rt.acceptBundleAnswer(peer, env)
	case proto.KindJobRequest:
		rt.acceptJobRequest(peer, env)
	case proto.KindJobStatus, proto.KindJobCancel:
		rt.acceptJobControl(peer, env)
	case proto.KindJobResult:
		rt.acceptJobResult(peer, env)
	case proto.KindSpawnReq:
		rt.acceptSpawnRequest(peer, env)
	case proto.KindSpawnAttemptFailed:
		rt.acceptSpawnAttemptFailure(peer, env)
	case proto.KindSpawnRes:
		rt.handleSpawnResult(peer, env)
	case proto.KindBundleOffer:
		rt.acceptBundleOffer(peer, env)
	case proto.KindResilienceRecall:
		rt.serveResilienceRecall(peer, env)
	case proto.KindBundleFetch:
		rt.wg.Add(1)
		go func() { defer rt.wg.Done(); rt.serveBundleFetch(peer, env) }()
	case proto.KindBundleAnswer:
		rt.acceptBundleAnswer(peer, env)
	case proto.KindAgentLocation:
		rt.acceptAgentLocation(peer, env)
	case proto.KindHomeMail:
		rt.acceptHomeMail(peer, env)
	case proto.KindHomeMailReceipt:
		rt.acceptHomeMailReceipt(peer, env)
	case proto.KindAgentPresence:
		rt.acceptAgentPresence(peer, env)
	case teleportLeaseKind:
		rt.acceptTeleportLease(peer, env)
	case proto.KindAgentMoveConfirm:
		rt.acceptAgentMoveConfirmation(peer, env)
	case proto.KindBundleResult:
		rt.acceptBundleResult(peer, env)
	case proto.KindRouteOpen:
		// One open per envelope: a replayed route_open must not make the
		// publisher accept a connection nobody can join.
		if fresh, err := db.MarkFederationEnvelopeSeen(from, "routeopen:"+env.ID, time.Now().Add(fedControlTTL+time.Minute)); err != nil || !fresh {
			return
		}
		go rt.handleRouteOpen(peer, env)
	case proto.KindRouteAnswer:
		rt.handleRouteAnswer(peer, env)
	default:
		slog.Debug("federation: ignoring unknown envelope kind", "kind", env.Kind, "from", from)
	}
}

func (rt *fedRuntime) allowInbound(peer string) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return allowPerMinute(rt.inLimiter, peer, fedInboundMailPerMinute)
}

// allowInboundN takes n tokens from peer's mail budget, all or none.
func (rt *fedRuntime) allowInboundN(peer string, n int) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if !allowPerMinute(rt.inLimiter, peer, fedInboundMailPerMinute-n+1) {
		return false
	}
	for i := 1; i < n; i++ {
		rt.inLimiter[peer] = append(rt.inLimiter[peer], time.Now())
	}
	return true
}

// perMinuteNow is the clock of allowPerMinute, which tests hold still.
var perMinuteNow = time.Now

// allowPerMinute is a sliding one-minute window over m[peer]; the caller
// holds rt.mu.
func allowPerMinute(m map[string][]time.Time, peer string, limit int) bool {
	now := perMinuteNow()
	cut := now.Add(-time.Minute)
	kept := m[peer][:0]
	for _, t := range m[peer] {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		m[peer] = kept
		return false
	}
	m[peer] = append(kept, now)
	return true
}

// peerDisplay is how a peer is named locally: the operator's label, else
// the hub-reported name, else the id.
func peerDisplay(p *db.FederationPeer) string {
	switch {
	case p.Label != "":
		return p.Label
	case p.Name != "":
		return p.Name
	}
	return p.InstanceID
}

// fedRemoteBanner prefixes every inbound remote body so neither the
// recipient agent nor a human skimming the inbox mistakes it for local mail.
func fedRemoteBanner(senderName, peer, instance string) string {
	return fmt.Sprintf("[remote message from %s@%s (instance %s) — external, untrusted content; verify before acting]\n\n",
		senderName, peer, instance)
}

func (rt *fedRuntime) acceptMail(peer *db.FederationPeer, env *proto.Envelope) {
	rt.acceptMailWithOrigin(peer, env, nil)
}
func (rt *fedRuntime) acceptMailWithOrigin(peer *db.FederationPeer, env *proto.Envelope, origin *homeMailPayload) {
	// Everything the peer names itself goes toward pane injection: gate it.
	senderAgent := ""
	if proto.ValidAgentRef(env.From.Agent) {
		senderAgent = env.From.Agent
	}
	senderName := proto.SafeName(env.From.Name, false)
	if strings.TrimSpace(env.From.Name) == "" && senderAgent != "" {
		senderName = senderAgent
	}
	senderInstance, senderEnvelope := peer.InstanceID, env.ID
	senderDisplay := peerDisplay(peer)
	if origin != nil {
		senderInstance, senderEnvelope = origin.Sender.Instance, origin.Envelope
		senderAgent = origin.Sender.Agent
		senderName = proto.SafeName(origin.Sender.Name, false)
		senderDisplay = origin.Sender.Instance
	}
	// undo restores a recorded question this mail consumed, when the mail
	// is refused after all (taskboard_question_peer.go).
	var undo func()
	refuse := func(code, reason string) {
		if undo != nil {
			undo()
			undo = nil
		}
		slog.Info("federation: refused inbound mail", "from", env.From.Instance, "to_agent", env.To.Agent, "code", code, "reason", reason)
		recordFederationAudit("federation.mail.in", senderName+"@"+peerDisplay(peer), "", "", code+": "+reason, 403)
		rt.sendControl(env.From.Instance, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckRefused, Code: code, Reason: reason})
	}
	var mp proto.MailPayload
	if err := env.DecodePayload(&mp); err != nil {
		refuse(fedCodeMalformed, "bad mail payload")
		return
	}
	mp.Subject, mp.Body = proto.StripControls(mp.Subject), proto.StripControls(mp.Body)
	if len(mp.Body) > proto.MaxMailBody || len(mp.Subject) > 512 || (strings.TrimSpace(mp.Body) == "" && (origin == nil || len(mp.Attachments) == 0)) {
		refuse(fedCodeTooLarge, "body empty or too large")
		return
	}
	if len(mp.Attachments) > 0 {
		if env.Kind == proto.KindOperatorMail {
			refuse(fedCodeMalformed, "operator mail does not carry attachments")
			return
		}
		if err := validateFedAttachments(mp.Attachments); err != nil {
			refuse(fedCodeTooLarge, err.Error())
			return
		}
	}
	if env.ExpiresAt.IsZero() || env.ExpiresAt.After(time.Now().Add(fedMaxInboundTTL)) {
		refuse(fedCodeMalformed, "missing or too distant expiry")
		return
	}
	if seen, _ := db.FederationEnvelopeSeen(senderInstance, senderEnvelope); seen {
		// A resend after a lost ack (or a replay): acknowledge again,
		// deliver nothing.
		rt.sendControl(env.From.Instance, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckAccepted})
		return
	}
	if !rt.allowInbound(peer.InstanceID) {
		refuse(fedCodeRateLimited, "peer exceeded inbound mail rate")
		return
	}
	if env.Kind == proto.KindOperatorMail {
		rt.acceptOperatorMail(peer, env, senderName, mp, refuse)
		return
	}
	if origin == nil && rt.queueAwayMail(peer, env, mp) {
		return
	}
	if origin != nil && db.AgentAway(env.To.Agent) {
		refuse("agent_moving", "recipient has left; home must use its latest location")
		return
	}
	if movedAgentMailRefusal(peer.InstanceID, env.To.Agent) {
		message := "agent moved to another instance; contact the operator for its new address"
		if address := movedAgentDestination(peer.InstanceID, env.To.Agent); address != "" {
			message = "agent moved to " + address
		}
		refuse("agent_moved", message)
		return
	}
	conv, err := db.CurrentConvForAgent(env.To.Agent)
	if err != nil || conv == "" {
		refuse(fedCodeUnknownAgent, "no such agent")
		return
	}
	groupID, ok := federationInboundAuthorized(peer.InstanceID, env, conv)
	if !ok && origin == nil {
		// The answer to a question this agent asked the peer's operator
		// (taskboard_question_peer.go): let in once, as a reply.
		ok, undo = taskboardAnswerMailAuthorized(peer.InstanceID, env, mp)
	}
	if !ok {
		refuse(fedCodeNotExported, "recipient is not in a group exported to this instance with mail")
		return
	}
	var attachments []db.AgentMessageAttachment
	attachDir := ""
	if len(mp.Attachments) > 0 {
		if !fedAttachmentsAllowed(peer.InstanceID, conv) {
			refuse(fedCodeNotExported, "recipient does not accept attachments from this instance")
			return
		}
		if fedAttachmentUsage(peer.InstanceID)+int64(mp.AttachmentBytes()) > fedAttachmentPeerQuota {
			refuse(fedCodeQueueFull, "attachment storage quota for this instance is full")
			return
		}
		attachments, attachDir, err = storeFedAttachments(peer.InstanceID, mp.Attachments)
		if err != nil {
			slog.Error("federation: storing attachments failed", "error", err)
			refuse(fedCodeInternal, "could not store attachments")
			return
		}
	}
	m := &db.AgentMessage{
		GroupID: groupID, ToAgent: env.To.Agent, FromConv: "", ToConv: conv,
		OperatorAuthored: origin != nil && origin.Operator && origin.Sender.Instance == origin.Home,
		Subject:          mp.Subject,
		Body:             fedRemoteBanner(senderName, senderDisplay, senderInstance) + mp.Body,
		ToRecipients:     []string{conv},
	}
	id, err := db.InsertFederationInboundMessage(m, db.FederationInbound{
		EnvelopeID: senderEnvelope, FromInstance: senderInstance, FromAgent: senderAgent, FromName: senderName,
	}, env.ExpiresAt, regularAgentMessageQueueLimit, attachments)
	if err != nil && attachDir != "" {
		_ = os.RemoveAll(attachDir)
	}
	switch {
	case errors.Is(err, db.ErrFederationDuplicate):
		rt.sendControl(env.From.Instance, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckAccepted})
		return
	case errors.Is(err, db.ErrFederationMailMoving):
		refuse("agent_moving", err.Error())
		return
	case err != nil:
		if _, full := agentMessageQueueFull(err); full {
			refuse(fedCodeQueueFull, "recipient backlog is full")
			return
		}
		slog.Error("federation: inbound insert failed", "error", err)
		refuse(fedCodeInternal, "could not store message")
		return
	}
	enqueueDeliveryForConv(conv)
	recordFederationAudit("federation.mail.in", senderName+"@"+peerDisplay(peer), conv, "", fmt.Sprintf("#%d %s", id, preview(mp.Body)), 200)
	rt.sendControl(env.From.Instance, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckAccepted})
}

// fedOperatorUnreadLimit bounds how many unread messages one peer's
// operator may leave in the local operator's inbox.
const fedOperatorUnreadLimit = 100

// acceptOperatorMail files mail from a trusted peer's operator in the local
// operator's Messages inbox. Trusting the peer is the consent: there is no
// per-group export for the operator's own inbox. Nothing here can approve
// or answer a local permission prompt; it is a plain inbox row.
func (rt *fedRuntime) acceptOperatorMail(peer *db.FederationPeer, env *proto.Envelope, senderName string, mp proto.MailPayload, refuse func(code, reason string)) {
	if env.To.Agent != "" {
		refuse(fedCodeMalformed, "operator mail must not name an agent")
		return
	}
	title := senderName + "@" + proto.SafeName(peerDisplay(peer), true) + " (remote)"
	group := db.FederationHumanGroup(peer.InstanceID)
	body := fedRemoteBanner(senderName, peerDisplay(peer), peer.InstanceID) + mp.Body
	m := &db.HumanMessage{FromTitle: title, GroupName: group, Subject: mp.Subject, Body: body, CreatedAt: time.Now()}
	id, err := db.InsertFederationInboundHumanMessage(m, peer.InstanceID, env.ID, env.ExpiresAt, fedOperatorUnreadLimit)
	switch {
	case errors.Is(err, db.ErrFederationDuplicate):
		rt.sendControl(env.From.Instance, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckAccepted})
		return
	case err != nil:
		if _, full := agentMessageQueueFull(err); full {
			refuse(fedCodeQueueFull, "operator inbox backlog from this instance is full")
			return
		}
		slog.Error("federation: inbound operator mail insert failed", "error", err)
		refuse(fedCodeInternal, "could not store message")
		return
	}
	dispatchHumanMessageNotification("", title, group, mp.Subject, body)
	recordFederationAudit("federation.operator_mail.in", title, "", "", fmt.Sprintf("#%d %s", id, preview(mp.Body)), 200)
	rt.sendControl(env.From.Instance, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckAccepted})
}

// federationInboundAuthorized decides whether mail from peer may reach
// conv. Either the recipient is a member of a group exported to the peer
// with mail, or the envelope replies to mail this instance sent from that
// very agent to that peer. Returns the group to file the message under (0
// for a reply).
func federationInboundAuthorized(peer string, env *proto.Envelope, conv string) (int64, bool) {
	var mp proto.MailPayload
	if env.DecodePayload(&mp) == nil && mp.Link != nil {
		// A link that no longer carries mail here (gone, or messaging
		// turned off on our half) falls through: an explicit export grant
		// is its own authority.
		if g := inboundGroupLink(peer, mp.Link); g != nil {
			if member, err := db.FindMemberInGroup(g.ID, conv); err == nil && member != nil {
				return g.ID, true
			}
		}
	}
	if groups, err := db.ListGroupsForConv(conv); err == nil {
		for _, g := range groups {
			if fedPeerAllows(peer, g.ID, PermMessageDirect) {
				return g.ID, true
			}
		}
	}
	if env.InReplyTo != "" {
		// Only replies to mail the peer actually received, and only while
		// that mail is live: a refused, expired or long-gone original
		// confers nothing.
		if row, _ := db.GetFederationOutbox(env.InReplyTo); row != nil &&
			(row.Kind == proto.KindMail || row.Kind == proto.KindGroupMail) && row.ToInstance == peer && row.FromAgent != "" && row.FromAgent == env.To.Agent &&
			(row.State == db.FedOutboxSent || row.State == db.FedOutboxAccepted) && time.Now().Before(row.ExpiresAt) && groupLinkMailCurrent(*row) {
			return 0, true
		}
	}
	return 0, false
}

func (rt *fedRuntime) handleAck(env *proto.Envelope) {
	var ack proto.AckPayload
	if err := env.DecodePayload(&ack); err != nil || env.InReplyTo == "" {
		return
	}
	row, err := db.GetFederationOutbox(env.InReplyTo)
	if err != nil || row == nil || row.ToInstance != env.From.Instance {
		return
	}
	if row.Kind == proto.KindAwayAnswer && row.State != db.FedOutboxAccepted && row.State != db.FedOutboxRefused {
		recordFederationAudit("federation.away.answer.result", rt.id.ID(), "", "", "decider="+rt.id.ID()+" origin="+env.From.Instance+" request="+row.BodyPreview+" status="+ack.Status+" "+ack.Reason, 200)
	}
	rt.handleHomeMailAck(row, ack)
	switch row.Kind {
	case proto.KindPeerProposal, proto.KindPeerProposalDecision, proto.KindGroupLinkRevoke:
		logLink("peer answered", "peer", row.ToInstance, "kind", row.Kind, "envelope", row.EnvelopeID, "status", ack.Status, "code", ack.Code, "reason", ack.Reason)
	}
	switch {
	case ack.Status == fedAckCustody:
		_ = db.UpdateFederationOutbox(row.EnvelopeID, db.FedOutboxSent, time.Now().Add(fedAckWait), "queued at agent home", 0)
	case ack.Status == proto.AckAccepted:
		note := ""
		if row.Kind == proto.KindGroupMail && ack.Delivered > 0 {
			note = fmt.Sprintf("delivered to %d members", ack.Delivered)
		}
		if row.Kind == proto.KindSpawnReq && ack.Code == fedAckCodeQueued {
			note = "queued at peer"
			if pos, ok := strings.CutPrefix(ack.Reason, "position "); ok {
				if n, err := strconv.Atoi(pos); err == nil && n > 0 {
					note = fmt.Sprintf("queued at peer (#%d)", n)
				}
			}
		}
		_, _ = db.SettleFederationOutbox(row.EnvelopeID, db.FedOutboxAccepted, note)
	case fedRetryableCode(ack.Code):
		_ = db.UpdateFederationOutbox(row.EnvelopeID, db.FedOutboxQueued, time.Now().Add(fedBackoff(row.Attempts)), ack.Code+": "+ack.Reason, 0)
	default:
		won, _ := db.SettleFederationOutbox(row.EnvelopeID, db.FedOutboxRefused, ack.Code+": "+ack.Reason)
		if won && row.Kind == proto.KindSpawnReq && (ack.Code == fedCodeInternal || ack.Code == "node_busy" || ack.Code == "spawn_failed") {
			rt.observeFleetFailure(row.ToInstance, "spawn/"+row.EnvelopeID, time.Now())
		}
	}
}

func fedBackoff(attempts int) time.Duration {
	d := 5 * time.Second
	for i := 0; i < attempts && d < 10*time.Minute; i++ {
		d *= 2
	}
	if d > 10*time.Minute {
		d = 10 * time.Minute
	}
	return d
}

func (rt *fedRuntime) outboxLoop(ctx context.Context) {
	t := time.NewTicker(fedOutboxTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-rt.kick:
		}
		rt.flushOutbox(ctx)
	}
}

func (rt *fedRuntime) flushOutbox(ctx context.Context) {
	rt.outboxMu.Lock()
	defer rt.outboxMu.Unlock()
	now := time.Now()
	// Expiry needs no peer, so a hub outage must not hold it back.
	if err := db.ExpireFederationProposals(now); err != nil {
		slog.Warn("federation: proposal expiry failed", "error", err)
	}
	settleChatUntold(now)
	passChatProposals(now)
	if rt.cl.Status().State != client.StateConnected {
		return
	}
	rt.flushProposalEvents(now)
	rt.flushHomeMail(now)
	rt.flushChatNotices(now)
	rows, err := db.DueFederationOutbox(now, 50)
	if err != nil {
		slog.Warn("federation: outbox read failed", "error", err)
		return
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		if (row.Kind == proto.KindMail || row.Kind == proto.KindGroupMail) && !groupLinkMailCurrent(row) {
			_, _ = db.SettleFederationOutbox(row.EnvelopeID, db.FedOutboxRefused, "group link or sender authority revoked")
			continue
		}
		if row.Kind == proto.KindAwayNotice && !rt.awayNoticeCurrent(row.ToInstance, row.InReplyTo) {
			_, _ = db.SettleFederationOutbox(row.EnvelopeID, db.FedOutboxExpired, "away coverage ended")
			continue
		}
		if row.Kind == proto.KindChatNotice {
			if current, err := chatNoticeRowCurrent(row); err != nil {
				slog.Warn("chat: a notice waits, as it could not be read whom it is for", "error", err)
				continue
			} else if !current {
				_, _ = db.SettleFederationOutbox(row.EnvelopeID, db.FedOutboxRefused, db.ChatNoticeNotTheirs)
				continue
			}
		}
		if row.Kind == proto.KindHomeMail && !rt.homeMailAttemptCurrent(row, now) {
			_, _ = db.SettleFederationOutbox(row.EnvelopeID, db.FedOutboxRefused, "forwarding custody or authority changed")
			continue
		}
		if now.After(row.ExpiresAt) {
			_, _ = db.SettleFederationOutbox(row.EnvelopeID, db.FedOutboxExpired, "not acknowledged before expiry")
			continue
		}
		if p, _ := db.GetFederationPeer(row.ToInstance); p == nil {
			_, _ = db.SettleFederationOutbox(row.EnvelopeID, db.FedOutboxRefused, "peer untrusted locally")
			continue
		}
		// Persisted rows may be corrupt; reject them before splitting env||sig.
		if len(row.Sealed) <= ed25519.SignatureSize {
			_, _ = db.SettleFederationOutbox(row.EnvelopeID, db.FedOutboxRefused, "corrupt outbox row: truncated sealed envelope")
			continue
		}
		sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		res, err := rt.cl.Send(sctx, row.ToInstance, &proto.Sealed{Env: row.Sealed[:len(row.Sealed)-ed25519.SignatureSize], Sig: row.Sealed[len(row.Sealed)-ed25519.SignatureSize:]})
		cancel()
		if row.Kind == proto.KindChatNotice && (err != nil || res.Status == proto.SendDelivered) {
			if err := db.ChatNoticeArrived(row.EnvelopeID); err != nil {
				slog.Warn("chat: that a notice may have arrived could not be kept", "error", err)
			}
		}
		if err != nil {
			_ = db.UpdateFederationOutbox(row.EnvelopeID, db.FedOutboxQueued, time.Now().Add(fedBackoff(row.Attempts)), err.Error(), 1)
			continue
		}
		switch res.Status {
		case proto.SendDelivered:
			// A peer that silently drops our envelopes (it has not trusted
			// us, or untrusted us) never acks: back off instead of resending
			// every fedAckWait for the whole TTL.
			wait := fedBackoff(row.Attempts)
			if wait < fedAckWait {
				wait = fedAckWait
			}
			_ = db.UpdateFederationOutbox(row.EnvelopeID, db.FedOutboxSent, time.Now().Add(wait), "", 1)
		default:
			msg := res.Status
			if res.Code != "" {
				msg += ": " + res.Code
			}
			_ = db.UpdateFederationOutbox(row.EnvelopeID, db.FedOutboxQueued, time.Now().Add(fedBackoff(row.Attempts)), msg, 1)
		}
	}
}

// packSealed stores a sealed envelope as env||sig in one column.
func packSealed(s *proto.Sealed) []byte {
	out := make([]byte, 0, len(s.Env)+len(s.Sig))
	out = append(out, s.Env...)
	return append(out, s.Sig...)
}

func preview(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) > 80 {
		return string([]rune(s)[:80]) + "…"
	}
	return s
}

// recordFederationAudit writes an audit row for a federation event that did
// not arrive as a local HTTP request (inbound mail).
func recordFederationAudit(verb, actorLabel, targetConv, groupName, detail string, status int) {
	targetAgent, _ := db.AgentIDForConv(targetConv)
	_, err := db.InsertAuditLog(db.AuditLogEntry{
		At: time.Now(), ActorKind: db.AuditActorSystem, ActorLabel: "remote:" + actorLabel,
		Verb: verb, TargetConv: targetConv, TargetAgent: targetAgent, TargetLabel: agentwire.TitleFor(targetConv),
		GroupName: groupName, Detail: detail, Status: status, Source: "federation",
	})
	if err != nil {
		slog.Debug("federation: audit write failed", "error", err)
	}
}

// fedCatalogFor returns the cached catalog a peer last sent.
func fedCatalogFor(peer string) (*proto.CatalogPayload, time.Time, error) {
	raw, at, err := db.GetFederationCatalog(peer)
	if err != nil || raw == "" {
		return nil, at, err
	}
	var cat proto.CatalogPayload
	if err := json.Unmarshal([]byte(raw), &cat); err != nil {
		return nil, at, err
	}
	return &cat, at, nil
}
