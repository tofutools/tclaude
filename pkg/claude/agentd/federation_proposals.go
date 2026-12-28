package agentd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

const peerProposalTTL = 24 * time.Hour
const maxProposalItems = 32

func proposalHash(p proto.PeerProposalPayload) string {
	b, _ := json.Marshal(p)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func proposalLocalID() (string, error) {
	id, err := federationIdentity()
	if err != nil {
		return "", err
	}
	return id.ID(), nil
}

func validatePeerProposal(p proto.PeerProposalPayload, local, peer string) error {
	deadline, err := time.Parse(time.RFC3339Nano, p.Deadline)
	if err != nil || !deadline.After(time.Now()) || deadline.After(time.Now().Add(peerProposalTTL+time.Minute)) {
		return errors.New("proposal expired or deadline too distant")
	}
	if !proto.ValidStreamID(p.ID) || p.Revision < 1 || p.Revision > 32 || len(p.Note) > 4096 || len(p.Items) < 1 || len(p.Items) > maxProposalItems || p.Origin != local && p.Origin != peer || p.Author != local && p.Author != peer {
		return errors.New("invalid proposal")
	}
	ids := map[string]bool{}
	for _, item := range p.Items {
		if !proto.ValidStreamID(item.ID) || ids[item.ID] || item.Host != local && item.Host != peer || len(item.GroupName) > 128 || len(item.Description) > 4096 || item.MemberCount < 0 || !proto.ValidGroupIdentity(item.GroupID) {
			return errors.New("invalid proposal item")
		}
		ids[item.ID] = true
		switch item.Kind {
		case proto.ProposalShareVisibility:
			if item.GroupID == "" || item.Source != "" || item.SourceGroupID != "" || item.Mode != "" {
				return errors.New("invalid visibility share")
			}
		case proto.ProposalGroupLink:
			if item.Source != local && item.Source != peer || item.Source == item.Host || item.GroupID == "" || item.SourceGroupID == "" || !proto.ValidGroupIdentity(item.SourceGroupID) || len(item.SourceGroupName) > 128 || !db.ValidLinkMode(item.Mode) || item.IncludeMembers {
				return errors.New("invalid group edge")
			}
		default:
			return errors.New("unsupported proposal item")
		}
		if item.Status != "" && item.Status != "pending" {
			return errors.New("proposal items cannot assert approval")
		}
	}
	return nil
}

func proposalEvent(p proto.PeerProposalPayload, peer, kind string, payload any) (db.FederationProposalEvent, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return db.FederationProposalEvent{}, err
	}
	deadline, err := time.Parse(time.RFC3339Nano, p.Deadline)
	return db.FederationProposalEvent{ID: proto.NewEnvelopeID(), ProposalID: p.ID, Peer: peer, Kind: kind, Payload: string(raw), ExpiresAt: deadline}, err
}

// flushProposalEvents converts durable intents to the existing sealed outbox.
// A crash between queue insertion and marking is safe: the intent's fixed
// envelope ID makes insertion/delivery idempotent.
func (rt *fedRuntime) flushProposalEvents(now time.Time) {
	events, err := db.PendingFederationProposalEvents(now)
	if err != nil {
		return
	}
	for _, event := range events {
		peer, err := db.GetFederationPeer(event.Peer)
		if err != nil || peer == nil {
			continue
		}
		row, err := db.GetFederationOutbox(event.ID)
		if err != nil {
			continue
		}
		if row == nil {
			_, err = queueFederatedEnvelope(fedOutgoing{EnvelopeID: event.ID, Peer: peer, Kind: event.Kind, ToLabel: peerDisplay(peer), Subject: "Peer proposal", Preview: "Group sharing and communication proposal", Ttl: time.Until(event.ExpiresAt), Payload: json.RawMessage(event.Payload)})
			if err != nil {
				logLink("could not queue to the peer", "proposal", event.ProposalID, "peer", event.Peer, "kind", event.Kind, "envelope", event.ID, "reason", err.Error())
				continue
			}
			logLink("queued to the peer", "proposal", event.ProposalID, "peer", event.Peer, "kind", event.Kind, "envelope", event.ID)
		}
		_ = db.MarkFederationProposalEventQueued(event.ID)
	}
}

func handleFederationLinkTargets(w http.ResponseWriter, r *http.Request) {
	if !requireHuman(w, r, "choose cross-node group links") {
		return
	}
	type group struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Auto bool   `json:"auto"`
	}
	type peerRow struct {
		Peer        string  `json:"peer"`
		Label       string  `json:"label"`
		Trust       string  `json:"trust"`
		LinkCapable bool    `json:"link_capable"`
		Groups      []group `json:"groups"`
	}
	out := []peerRow{}
	peers, err := db.ListFederationPeers()
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	for _, peer := range peers {
		if !peerHasAccess(peer.InstanceID) {
			continue
		}
		cat, _, err := fedCatalogFor(peer.InstanceID)
		if err != nil || cat == nil {
			continue
		}
		level := "limited"
		if peer.TrustLevel == db.FederationTrustUnrestricted {
			level = "unrestricted"
		}
		row := peerRow{Peer: peer.InstanceID, Label: peerDisplay(&peer), Trust: level, LinkCapable: cat.PeerProposals, Groups: []group{}}
		for _, g := range cat.Groups {
			row.Groups = append(row.Groups, group{ID: g.ID, Name: g.Name, Auto: g.HasCap(proto.CapGroupLinkAccept)})
		}
		out = append(out, row)
	}
	result := map[string]any{"hub_connected": fedConnected(), "peers": out}
	if !fedConnected() {
		result["reason"] = "Connect to the hub to propose a cross-node link"
	}
	writeJSON(w, 200, result)
}

func registerFederationProposalRoutes(mux *http.ServeMux, prefix string, dashboard bool) {
	register := func(pattern string, handler http.HandlerFunc) {
		if dashboard {
			handler = dashboardFederationRoute(handler)
		}
		mux.HandleFunc(pattern, handler)
	}
	register("GET "+prefix+"/link-targets", handleFederationLinkTargets)
	register("POST "+prefix+"/proposals", handlePeerProposalCreate)
	register("GET "+prefix+"/proposals", handlePeerProposalList)
	register("GET "+prefix+"/proposals/{id}", handlePeerProposalList)
	register("POST "+prefix+"/proposals/{id}/decision", handlePeerProposalDecision)
}

// proposalOwnedGroups refreshes local descriptions/counts from authoritative
// storage. Proposal payloads never carry roster names.
func proposalOwnedGroups(p *proto.PeerProposalPayload, local string) error {
	for i := range p.Items {
		item := &p.Items[i]
		if item.Host == local {
			g, err := db.FederationGroupByIdentity(item.GroupID)
			if err != nil {
				return err
			}
			if g == nil || g.IsArchived() {
				return fmt.Errorf("local group no longer exists")
			}
			item.GroupName, item.Description = g.Name, g.Descr
			members, err := db.ListAgentGroupMembers(g.ID)
			if err != nil {
				return err
			}
			item.MemberCount = len(members)
		}
		if item.Source == local {
			g, err := db.FederationGroupByIdentity(item.SourceGroupID)
			if err != nil {
				return err
			}
			if g == nil || g.IsArchived() {
				return fmt.Errorf("source group no longer exists")
			}
			item.SourceGroupName = g.Name
		}
		item.Status = "pending"
	}
	return nil
}

func proposalPeerGroup(cat *proto.CatalogPayload, id string) *proto.CatalogGroup {
	if cat == nil {
		return nil
	}
	for _, g := range cat.Groups {
		if g.ID == strings.TrimSpace(id) && g.ID != "" {
			return &g
		}
	}
	return nil
}

func proposalItemHash(item proto.ProposalItem) string {
	b, _ := json.Marshal(item)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func proposalAuthority(p proto.PeerProposalPayload, local string) string {
	authority := map[string]string{}
	for _, item := range p.Items {
		if item.Host == local || item.Source == local {
			authority[item.ID] = proposalItemHash(item)
		}
	}
	raw, _ := json.Marshal(authority)
	return string(raw)
}
func proposalRecord(p proto.PeerProposalPayload, peer, authority, state string) db.FederationPeerProposal {
	raw, _ := json.Marshal(p)
	deadline, _ := time.Parse(time.RFC3339Nano, p.Deadline)
	now := time.Now()
	return db.FederationPeerProposal{ID: p.ID, Peer: peer, Origin: p.Origin, Revision: p.Revision, Body: string(raw), Authority: authority, State: state, CreatedAt: now, Deadline: deadline, UpdatedAt: now}
}
func normalizeProposalAPI(p *proto.PeerProposalPayload, local, peer string, previous ...proto.PeerProposalPayload) error {
	cat, _, err := fedCatalogFor(peer)
	if err != nil {
		return err
	}
	if cat == nil || !cat.PeerProposals {
		return errors.New("peer does not support proposals")
	}
	for i := range p.Items {
		item := &p.Items[i]
		if item.ID == "" {
			item.ID = proto.NewEnvelopeID()
		}
		if item.Host == "us" {
			item.Host = local
		}
		if item.Host == "them" {
			item.Host = peer
		}
		if item.Source == "us" {
			item.Source = local
		}
		if item.Source == "them" {
			item.Source = peer
		}
		normalize := func(host string, id *string, name *string) error {
			if host == local {
				g, err := db.FederationGroupByIdentity(*id)
				if err != nil {
					return err
				}
				if g == nil {
					g, err = resolveGroupSelector(*id)
					if err != nil {
						return err
					}
				}
				if g.IsArchived() {
					return errors.New("group is archived")
				}
				*id, err = db.FederationGroupIdentity(g.ID)
				*name = g.Name
				return err
			}
			if host != peer {
				return errors.New("item host must be one of these two nodes")
			}
			g := proposalPeerGroup(cat, *id)
			if g == nil {
				// An offered private group is known from the signed current
				// proposal even before its visibility share is accepted.
				for _, prior := range previous {
					for _, offered := range prior.Items {
						if offered.Host == peer && offered.GroupID == *id {
							*name = offered.GroupName
							return nil
						}
						if offered.Source == peer && offered.SourceGroupID == *id {
							*name = offered.SourceGroupName
							return nil
						}
					}
				}
				return errors.New("peer group is not shared or was deleted")
			}
			*name = g.Name
			return nil
		}
		if err := normalize(item.Host, &item.GroupID, &item.GroupName); err != nil {
			return err
		}
		if item.Kind == proto.ProposalGroupLink {
			if err := normalize(item.Source, &item.SourceGroupID, &item.SourceGroupName); err != nil {
				return err
			}
		}
	}
	return proposalOwnedGroups(p, local)
}

func handlePeerProposalCreate(w http.ResponseWriter, r *http.Request) {
	if !requireHuman(w, r, "propose group sharing and links") {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var in struct {
		Peer  string               `json:"peer"`
		Note  string               `json:"note"`
		Items []proto.ProposalItem `json:"items"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, 400, "invalid_arg", "invalid proposal body")
		return
	}
	peer, err := resolveFederationPeerOpt(in.Peer, false)
	if err != nil {
		writeFedErr(w, err)
		return
	}
	local, err := proposalLocalID()
	if err != nil {
		writeError(w, 503, "identity", err.Error())
		return
	}
	p := proto.PeerProposalPayload{ID: proto.NewEnvelopeID(), Origin: local, Author: local, Revision: 1, Deadline: time.Now().Add(peerProposalTTL).UTC().Format(time.RFC3339Nano), Note: in.Note, Items: in.Items}
	if err = normalizeProposalAPI(&p, local, peer.InstanceID); err == nil {
		err = validatePeerProposal(p, local, peer.InstanceID)
	}
	if err != nil {
		writeError(w, 400, "invalid_arg", err.Error())
		return
	}
	e, err := proposalEvent(p, peer.InstanceID, proto.KindPeerProposal, p)
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	row := proposalRecord(p, peer.InstanceID, proposalAuthority(p, local), "sent")
	links, e2 := proposalLinks(p, local)
	if e2 != nil {
		writeError(w, 400, "invalid_arg", e2.Error())
		return
	}
	if _, err = db.SaveFederationProposal(row, 0, &e, links...); err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	if rt := currentFederation(); rt != nil {
		rt.kickOutbox()
	}
	linkChannelsRead(shownLinkChannels(p)) // the view says it
	writeJSON(w, 202, proposalView(row, local))
}

func handlePeerProposalList(w http.ResponseWriter, r *http.Request) {
	if !requireHuman(w, r, "read peer proposals") {
		return
	}
	local, err := proposalLocalID()
	if err != nil {
		writeError(w, 503, "identity", err.Error())
		return
	}
	if id := r.PathValue("id"); id != "" {
		row, err := db.GetFederationProposal(id)
		if err != nil {
			writeError(w, 500, "io", err.Error())
			return
		}
		if row == nil {
			writeError(w, 404, "not_found", "proposal not found")
			return
		}
		writeJSON(w, 200, proposalView(*row, local))
		return
	}
	rows, err := db.ListFederationProposals()
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	out := []map[string]any{}
	for _, row := range rows {
		if id := r.PathValue("id"); id != "" && row.ID != id {
			continue
		}
		out = append(out, proposalView(row, local))
	}
	if r.PathValue("id") != "" {
		if len(out) == 0 {
			writeError(w, 404, "not_found", "proposal not found")
		} else {
			writeJSON(w, 200, out[0])
		}
		return
	}
	writeJSON(w, 200, map[string]any{"proposals": out})
}
func proposalView(row db.FederationPeerProposal, local string) map[string]any {
	var p proto.PeerProposalPayload
	_ = json.Unmarshal([]byte(row.Body), &p)
	peer, _ := db.GetFederationPeer(row.Peer)
	label := row.Peer
	if peer != nil {
		label = peerDisplay(peer)
	}
	items := []map[string]any{}
	var decision proto.PeerProposalDecisionPayload
	raw, _ := db.FederationProposalDecision(row.ID)
	_ = json.Unmarshal([]byte(raw), &decision)
	selected, narrowed, _ := proposalSelection(p, decision.ItemIDs, decision.WithoutMembers)
	here, remote, _ := db.FederationProposalApplied(row.ID, row.Revision)
	contains := func(ids []string, id string) bool {
		for _, v := range ids {
			if v == id {
				return true
			}
		}
		return false
	}
	for _, item := range p.Items {
		host := "them"
		if item.Host == local {
			host = "us"
		}
		status := "pending"
		if decision.Decision != "" && !selected[item.ID] {
			status = "declined"
		}
		if narrowed[item.ID] {
			item.IncludeMembers = false
		}
		if contains(here, item.ID) || contains(remote, item.ID) {
			status = "accepted"
		}
		v := map[string]any{"id": item.ID, "kind": item.Kind, "host": host, "group_id": item.GroupID, "group_name": item.GroupName, "description": item.Description, "member_count": item.MemberCount, "include_members": item.IncludeMembers, "status": status}
		if item.Kind == proto.ProposalGroupLink {
			direction := "out"
			if item.Host == local {
				direction = "in"
			}
			v["direction"], v["mode"], v["peer_group_id"], v["peer_group_name"] = direction, item.Mode, item.SourceGroupID, item.SourceGroupName
			if status != "declined" && row.State != "expired" && row.State != "withdrawn" {
				if opens, note := proposedLinkChannelsNote(row.ID, item.ID); note != "" {
					v["opens_channels"], v["channels_note"] = opens, note
				}
			}
		}
		items = append(items, v)
	}
	awaiting := ""
	if row.State == "sent" || row.State == "countered" {
		awaiting = "us"
		if p.Author == local {
			awaiting = "them"
		}
	}
	return map[string]any{"id": row.ID, "peer": row.Peer, "peer_label": label, "revision": row.Revision, "state": row.State, "deadline": row.Deadline.UTC().Format(time.RFC3339Nano), "note": p.Note, "ours": row.Origin == local, "awaiting": awaiting, "items": items}
}

func proposalSelection(p proto.PeerProposalPayload, ids, without []string) (map[string]bool, map[string]bool, error) {
	available := map[string]proto.ProposalItem{}
	for _, item := range p.Items {
		available[item.ID] = item
	}
	selected, narrowed := map[string]bool{}, map[string]bool{}
	for _, id := range ids {
		if _, ok := available[id]; !ok || selected[id] {
			return nil, nil, errors.New("unknown or duplicate selected item")
		}
		selected[id] = true
	}
	for _, id := range without {
		item, ok := available[id]
		if !ok || !selected[id] || item.Kind != proto.ProposalShareVisibility || !item.IncludeMembers || narrowed[id] {
			return nil, nil, errors.New("invalid roster narrowing")
		}
		narrowed[id] = true
	}
	return selected, narrowed, nil
}

// Local changes come only from a human decision, a previously authorized exact
// item, or a standing ingress grant. A peer receipt is never local consent.
func proposalChanges(p proto.PeerProposalPayload, row db.FederationPeerProposal, selected, narrowed map[string]bool, human bool) ([]db.ProposalLocalChange, error) {
	local, err := proposalLocalID()
	if err != nil {
		return nil, err
	}
	authority := map[string]string{}
	if err = json.Unmarshal([]byte(row.Authority), &authority); err != nil {
		return nil, err
	}
	changes := []db.ProposalLocalChange{}
	for _, item := range p.Items {
		if !selected[item.ID] || item.Host != local && item.Source != local {
			continue
		}
		groupID := item.GroupID
		direction := "in"
		remoteID, remoteName := item.SourceGroupID, item.SourceGroupName
		if item.Kind == proto.ProposalGroupLink && item.Source == local {
			groupID = item.SourceGroupID
			direction = "out"
			remoteID, remoteName = item.GroupID, item.GroupName
		}
		g, err := db.FederationGroupByIdentity(groupID)
		if err != nil {
			return nil, err
		}
		if g == nil || g.IsArchived() {
			return nil, errors.New("local group was deleted or archived")
		}
		authorized := human || authority[item.ID] == proposalItemHash(item)
		if !authorized && item.Kind == proto.ProposalGroupLink && item.Host == local {
			authorized = fedPeerGroupGrant(row.Peer, g.ID, PermGroupsLinkAccept) != nil
		}
		// An unrestricted peer may already link and share this node's groups
		// itself (groups.link.add across nodes takes unrestricted trust), so
		// its proposal needs no second approval here, either direction.
		if !authorized {
			authorized = db.FederationPeerUnrestricted(row.Peer)
		}
		if !authorized {
			return nil, errors.New("local approval required for changed proposal item")
		}
		change := db.ProposalLocalChange{ItemID: item.ID, GroupID: g.ID}
		switch item.Kind {
		case proto.ProposalShareVisibility:
			change.Share = true
			change.IncludeMembers = item.IncludeMembers && !narrowed[item.ID]
		case proto.ProposalGroupLink:
			// Ingress remains constrained to groups currently shared with this peer.
			if direction == "in" && fedPeerGroupGrant(row.Peer, g.ID, "") == nil {
				sharingNow := false
				for _, share := range p.Items {
					if selected[share.ID] && share.Kind == proto.ProposalShareVisibility && share.Host == local && share.GroupID == item.GroupID && (human || authority[share.ID] == proposalItemHash(share)) {
						sharingNow = true
					}
				}
				if !sharingNow {
					return nil, errors.New("destination group is no longer shared")
				}
			}
			change.Link = &db.FederationGroupLink{ID: "xlink_" + p.ID + "_" + item.ID, RemoteGroupID: remoteID, RemoteGroupName: remoteName, Direction: direction, Mode: item.Mode}
		}
		changes = append(changes, change)
	}
	return changes, nil
}

func applyProposalDecision(row db.FederationPeerProposal, p proto.PeerProposalPayload, d proto.PeerProposalDecisionPayload, human bool, future ...bool) error {
	if d.ID != p.ID || d.Revision != p.Revision || d.RevisionHash != proposalHash(p) || d.Decision != "accept" && d.Decision != "accept_items" && d.Decision != "decline" {
		return errors.New("invalid or stale proposal decision")
	}
	selected, narrowed, err := proposalSelection(p, d.ItemIDs, d.WithoutMembers)
	if err != nil {
		return err
	}
	if d.Decision == "decline" && len(selected) != 0 {
		return errors.New("decline cannot select items")
	}
	// Once a decision is pinned, only the same decision can be retried.
	priorRaw, err := db.FederationProposalDecision(p.ID)
	if err != nil {
		return err
	}
	var prior proto.PeerProposalDecisionPayload
	if priorRaw != "{}" && priorRaw != "" {
		if err = json.Unmarshal([]byte(priorRaw), &prior); err != nil {
			return err
		}
		if d.Decision == "accept_items" {
			approved, _, e := proposalSelection(p, prior.ItemIDs, prior.WithoutMembers)
			if e != nil {
				return e
			}
			for id := range selected {
				if !approved[id] {
					return errors.New("item was declined")
				}
			}
			return nil
		}
		a, b := prior, d
		a.AppliedIDs = nil
		b.AppliedIDs = nil
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		if string(x) != string(y) {
			return errors.New("proposal already decided; counter before deciding")
		}
		return nil // A retry must not create another receipt or reapply revoked grants.
	}
	changes := []db.ProposalLocalChange{}
	if d.Decision == "accept" || d.Decision == "accept_items" {
		changes, err = proposalChanges(p, row, selected, narrowed, human)
		if err != nil {
			return err
		}
	}
	if len(future) > 0 && future[0] {
		if !human || len(p.Items) != 1 || p.Items[0].Kind != proto.ProposalGroupLink || len(changes) != 1 || changes[0].Link == nil || changes[0].Link.Direction != "in" {
			return errors.New("future links require one approved ingress edge")
		}
		changes[0].FutureLinks = true
	}
	if d.Decision == "accept_items" {
		here, _, e := db.FederationProposalApplied(p.ID, p.Revision)
		if e != nil {
			return e
		}
		allApplied := len(changes) > 0
		for _, change := range changes {
			found := false
			for _, id := range here {
				if id == change.ItemID {
					found = true
				}
			}
			if !found {
				allApplied = false
			}
		}
		if allApplied || len(changes) == 0 {
			return nil
		}
	}
	d.AppliedIDs = nil
	for _, change := range changes {
		d.AppliedIDs = append(d.AppliedIDs, change.ItemID)
	}
	state := "declined"
	if d.Decision == "accept" {
		state = "applying"
	}
	raw, _ := json.Marshal(d)
	storedDecision := string(raw)
	if d.Decision == "accept_items" {
		storedDecision = "{}"
		state = "pending_items"
	}
	event, err := proposalEvent(p, row.Peer, proto.KindPeerProposalDecision, d)
	if err != nil {
		return err
	}
	var shown []string
	if human {
		shown = shownLinkChannels(p)
	}
	// One that a standing permission accepted before stays as it is.
	var decided []db.ProposalLocalChange
	for _, c := range changes {
		if c.Link == nil {
			continue
		}
		if l, err := db.GetFederationGroupLink(c.Link.ID); err != nil {
			return err
		} else if l == nil || l.LocalState != "active" {
			decided = append(decided, c)
		}
	}
	before := proposalLinkStates(p)
	resting := linksRestingNow()
	ok, err := db.ApplyFederationProposal(p.ID, row.Peer, p.Revision, storedDecision, state, changes, event)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("proposal expired, revoked, or no longer authorized")
	}
	if human {
		shareMembersOnOperatorAccept(p, changes)
	}
	if human || db.FederationPeerUnrestricted(row.Peer) {
		openChannelsOnAccept(decided, shown)
	}
	core.TellOfLinkChannelsSoon()
	logProposalLinkChanges(p, before, "decision "+d.Decision)
	logLink("decision applied, sending it to the peer", "proposal", p.ID, "revision", p.Revision, "peer", row.Peer, "decision", d.Decision, "items", d.ItemIDs, "applied_here", d.AppliedIDs, "envelope", event.ID, "by_operator", human)
	if rt := currentFederation(); rt != nil {
		rt.kickOutbox()
	}
	broadcastFederationCatalogs()
	// The links of the proposal itself are new, so they aren't among these.
	resting.tell(row.Peer, func(machine string) string {
		switch {
		case human:
			return "You accepted a proposal of " + machine
		case p.Author != row.Peer: // a counter keeps the origin
			return machine + " accepted a proposal of yours"
		}
		return "A proposal of " + machine + " was accepted by a standing permission"
	})
	return nil
}

func handlePeerProposalDecision(w http.ResponseWriter, r *http.Request) {
	if !requireHuman(w, r, "decide peer proposal") {
		return
	}
	var in struct {
		Revision       int                  `json:"revision"`
		Decision       string               `json:"decision"`
		ItemIDs        []string             `json:"item_ids"`
		WithoutMembers []string             `json:"without_members"`
		Items          []proto.ProposalItem `json:"items"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, 400, "invalid_arg", "invalid proposal decision")
		return
	}
	row, err := db.GetFederationProposal(r.PathValue("id"))
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	if row == nil {
		writeError(w, 404, "not_found", "proposal not found")
		return
	}
	var p proto.PeerProposalPayload
	if err = json.Unmarshal([]byte(row.Body), &p); err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	if in.Revision != p.Revision {
		writeError(w, 409, "stale_revision", "proposal changed; refresh before deciding")
		return
	}
	local, err := proposalLocalID()
	if err != nil {
		writeError(w, 503, "identity", err.Error())
		return
	}
	if in.Decision == "withdraw" {
		if p.Origin != local {
			writeError(w, 403, "auth", "only the originator can withdraw this proposal")
			return
		}
		d := proto.PeerProposalDecisionPayload{ID: p.ID, Revision: p.Revision, RevisionHash: proposalHash(p), Decision: "withdraw"}
		event, e := proposalEvent(p, row.Peer, proto.KindPeerProposalDecision, d)
		if e != nil {
			writeError(w, 500, "io", e.Error())
			return
		}
		before := proposalLinkStates(p)
		ok, e := db.WithdrawFederationProposal(p.ID, row.Peer, p.Revision, &event)
		if e != nil {
			writeError(w, 500, "io", e.Error())
			return
		}
		if !ok {
			writeError(w, 409, "proposal_refused", "proposal is already decided or expired")
			return
		}
		logProposalLinkChanges(p, before, "withdrawn by the operator")
		logLink("operator withdrew the proposal, telling the peer", "proposal", p.ID, "peer", row.Peer, "envelope", event.ID)
		if rt := currentFederation(); rt != nil {
			rt.kickOutbox()
		}
		row.State = "withdrawn"
		writeJSON(w, 200, proposalView(*row, local))
		return
	}
	if p.Author == local {
		writeError(w, 409, "awaiting_peer", "waiting for the peer to decide this revision")
		return
	}
	if in.Decision == "counter" {
		next := p
		next.Author = local
		next.Revision++
		next.PreviousHash = proposalHash(p)
		next.Items = in.Items
		if err = normalizeProposalAPI(&next, local, row.Peer, p); err == nil {
			err = validatePeerProposal(next, local, row.Peer)
		}
		if err == nil {
			err = proposalCounterKeepsApplied(p, next)
		}
		if err != nil {
			writeError(w, 400, "invalid_arg", err.Error())
			return
		}
		event, e := proposalEvent(next, row.Peer, proto.KindPeerProposal, next)
		if e != nil {
			writeError(w, 500, "io", e.Error())
			return
		}
		newRow := proposalRecord(next, row.Peer, proposalAuthority(next, local), "countered")
		newRow.CreatedAt = row.CreatedAt
		links, e := proposalLinks(next, local)
		if e != nil {
			writeError(w, 400, "invalid_arg", e.Error())
			return
		}
		ok, e := db.SaveFederationProposal(newRow, row.Revision, &event, links...)
		if e != nil {
			writeError(w, 500, "io", e.Error())
			return
		}
		if !ok {
			writeError(w, 409, "stale_revision", "proposal expired or already decided")
			return
		}
		if rt := currentFederation(); rt != nil {
			rt.kickOutbox()
		}
		linkChannelsRead(shownLinkChannels(next)) // the view says it
		writeJSON(w, 202, proposalView(newRow, local))
		return
	}
	d := proto.PeerProposalDecisionPayload{ID: p.ID, Revision: p.Revision, RevisionHash: proposalHash(p), Decision: in.Decision, ItemIDs: in.ItemIDs, WithoutMembers: in.WithoutMembers}
	logLink("operator decided", "proposal", p.ID, "revision", p.Revision, "peer", row.Peer, "decision", in.Decision, "items", in.ItemIDs)
	if err = applyProposalDecision(*row, p, d, true); err != nil {
		logLink("operator decision refused", "proposal", p.ID, "peer", row.Peer, "decision", in.Decision, "reason", err.Error())
		writeError(w, 409, "proposal_refused", err.Error())
		return
	}
	row, err = db.GetFederationProposal(p.ID)
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	writeJSON(w, 202, proposalView(*row, local))
}

func (rt *fedRuntime) acceptPeerProposal(peer *db.FederationPeer, env *proto.Envelope) {
	refuse := func(reason string) {
		logLink("refused a proposal from the peer", "peer", peer.InstanceID, "envelope", env.ID, "reason", reason)
		rt.sendControl(peer.InstanceID, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckRefused, Code: core.FedCodeMalformed, Reason: reason})
	}
	if env.From.Agent != "" {
		refuse("peer proposals require an operator actor")
		return
	}
	var p proto.PeerProposalPayload
	if err := env.DecodePayload(&p); err != nil {
		refuse("invalid proposal")
		return
	}
	local, err := proposalLocalID()
	if err != nil {
		return
	}
	if p.Author != peer.InstanceID {
		refuse("revision author does not match signed sender")
		return
	}
	if err = validatePeerProposal(p, local, peer.InstanceID); err != nil {
		refuse(err.Error())
		return
	}
	existing, err := db.GetFederationProposal(p.ID)
	if err != nil {
		return
	}
	expected := 0
	authority := "{}"
	if existing != nil {
		var previous proto.PeerProposalPayload
		if json.Unmarshal([]byte(existing.Body), &previous) != nil {
			return
		}
		if p.Revision == existing.Revision && proposalHash(p) == proposalHash(previous) {
			rt.sendControl(peer.InstanceID, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckAccepted})
			return
		}
		if existing.Peer != peer.InstanceID || p.Origin != previous.Origin || p.Deadline != previous.Deadline || p.Revision != previous.Revision+1 || p.PreviousHash != proposalHash(previous) {
			refuse("stale or mismatched proposal revision")
			return
		}
		if err = proposalCounterKeepsApplied(previous, p); err != nil {
			refuse(err.Error())
			return
		}
		expected = existing.Revision
		oldAuth, kept := map[string]string{}, map[string]string{}
		_ = json.Unmarshal([]byte(existing.Authority), &oldAuth)
		for _, item := range p.Items {
			if oldAuth[item.ID] == proposalItemHash(item) {
				kept[item.ID] = oldAuth[item.ID]
			}
		}
		raw, _ := json.Marshal(kept)
		authority = string(raw)
	} else if p.Revision != 1 || p.Origin != peer.InstanceID || p.PreviousHash != "" {
		refuse("invalid initial proposal")
		return
	}
	state := "sent"
	if p.Revision > 1 {
		state = "countered"
	}
	row := proposalRecord(p, peer.InstanceID, authority, state)
	if existing != nil {
		row.CreatedAt = existing.CreatedAt
	}
	links, err := proposalLinks(p, local)
	if err != nil {
		refuse(err.Error())
		return
	}
	// An inbound edge the peer sent asks to reach our group; sharing the
	// group's member status with it is this node's call. Decided per item,
	// not by who started the proposal (a counter keeps the origin): an
	// edge exactly as our operator stored it keeps their choice, and any
	// other starts withheld. An operator who accepts shares it
	// (applyProposalDecision); a delegated auto-accept authorizes only the
	// edge, and the operator can share later per link. The open chat channels
	// go the same way, but that a peer with unrestricted trust opens them.
	for i := range links {
		if links[i].Direction != "in" {
			continue
		}
		links[i].MembersHidden, links[i].ChannelsOff = true, true
		if prior, e := db.GetFederationGroupLink(links[i].ID); e == nil && prior != nil && prior.LocalState == "pending" &&
			prior.LocalGroupID == links[i].LocalGroupID && prior.RemoteGroupID == links[i].RemoteGroupID && prior.Mode == links[i].Mode {
			links[i].MembersHidden, links[i].ChannelsOff = prior.MembersHidden, prior.ChannelsOff
		}
	}
	ok, err := db.SaveFederationProposal(row, expected, nil, links...)
	if err != nil {
		return
	}
	if !ok {
		refuse("proposal no longer pending")
		return
	}
	logLink("received a proposal from the peer", append(proposalLogArgs(p, peer.InstanceID), "envelope", env.ID)...)
	// An unrestricted peer could make every item itself, so its proposal is
	// accepted whole. Otherwise each ingress covered by a standing
	// groups.link.accept grant is accepted independently; the rest of the
	// proposal awaits the operator.
	auto := []string{}
	why := "groups.link.accept grant"
	if peer.TrustLevel == db.FederationTrustUnrestricted || db.FederationPeerUnrestricted(peer.InstanceID) {
		why = "unrestricted trust"
		for _, item := range p.Items {
			auto = append(auto, item.ID)
		}
	} else {
		for _, item := range p.Items {
			if item.Kind != proto.ProposalGroupLink || item.Host != local {
				continue
			}
			if g, e := db.FederationGroupByIdentity(item.GroupID); e == nil && g != nil && fedPeerGroupGrant(peer.InstanceID, g.ID, PermGroupsLinkAccept) != nil {
				auto = append(auto, item.ID)
			}
		}
	}
	if len(auto) > 0 {
		decision := "accept_items"
		if len(auto) == len(p.Items) {
			decision = "accept"
		}
		logLink("auto-accepting", "proposal", p.ID, "peer", peer.InstanceID, "because", why, "decision", decision, "items", auto)
		d := proto.PeerProposalDecisionPayload{ID: p.ID, Revision: p.Revision, RevisionHash: proposalHash(p), Decision: decision, ItemIDs: auto}
		if err := applyProposalDecision(row, p, d, false); err != nil {
			logLink("auto-accept failed; the operator decides", "proposal", p.ID, "peer", peer.InstanceID, "reason", err.Error())
		}
	}
	if len(auto) < len(p.Items) {
		logLink("awaiting the operator's decision", "proposal", p.ID, "peer", peer.InstanceID, "auto_accepted", len(auto), "items", len(p.Items))
	}
	_, _ = db.MarkFederationEnvelopeSeen(peer.InstanceID, env.ID, env.ExpiresAt)
	rt.sendControl(peer.InstanceID, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckAccepted})
}

func (rt *fedRuntime) acceptPeerProposalDecision(peer *db.FederationPeer, env *proto.Envelope) {
	refuse := func(reason string) {
		logLink("refused the peer's decision", "peer", peer.InstanceID, "envelope", env.ID, "reason", reason)
		rt.sendControl(peer.InstanceID, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckRefused, Code: core.FedCodeMalformed, Reason: reason})
	}
	if env.From.Agent != "" {
		refuse("proposal decisions require an operator actor")
		return
	}
	var d proto.PeerProposalDecisionPayload
	if env.DecodePayload(&d) != nil {
		refuse("invalid decision")
		return
	}
	row, err := db.GetFederationProposal(d.ID)
	if err != nil {
		return
	}
	if row == nil || row.Peer != peer.InstanceID {
		refuse("unknown proposal")
		return
	}
	var p proto.PeerProposalPayload
	if json.Unmarshal([]byte(row.Body), &p) != nil {
		return
	}
	if d.Revision != p.Revision || d.RevisionHash != proposalHash(p) {
		refuse("stale decision")
		return
	}
	if d.Decision == "withdraw" {
		if p.Origin != peer.InstanceID || len(d.ItemIDs) > 0 || len(d.AppliedIDs) > 0 || len(d.WithoutMembers) > 0 {
			refuse("invalid withdrawal")
			return
		}
		if _, err = db.WithdrawFederationProposal(p.ID, peer.InstanceID, p.Revision, nil); err != nil {
			return
		}
		rt.sendControl(peer.InstanceID, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckAccepted})
		return
	}
	selected, _, err := proposalSelection(p, d.ItemIDs, d.WithoutMembers)
	if err != nil {
		refuse(err.Error())
		return
	}
	applied := map[string]bool{}
	for _, id := range d.AppliedIDs {
		if !selected[id] || applied[id] {
			refuse("invalid receipt item")
			return
		}
		applied[id] = true
	}
	// Shares have a single authorizing host; group links require both halves.
	for _, item := range p.Items {
		if applied[item.ID] && item.Host != peer.InstanceID && item.Source != peer.InstanceID {
			refuse("peer cannot apply this item")
			return
		}
	}
	logLink("received the peer's decision", "proposal", p.ID, "revision", p.Revision, "peer", peer.InstanceID, "decision", d.Decision, "items", d.ItemIDs, "applied_there", d.AppliedIDs, "envelope", env.ID)
	if err = applyProposalDecision(*row, p, d, false); err != nil {
		refuse(err.Error())
		return
	}
	before := proposalLinkStates(p)
	if err = db.RecordFederationProposalReceipt(p.ID, peer.InstanceID, p.Revision, d.AppliedIDs, time.Now()); err != nil {
		return
	}
	logProposalLinkChanges(p, before, "peer applied its half")
	core.TellOfLinkChannelsSoon()
	// A link that opened may share member status with the peer now.
	broadcastFederationCatalogs()
	local, _ := proposalLocalID()
	proposalComplete(p, d, local)
	_, _ = db.MarkFederationEnvelopeSeen(peer.InstanceID, env.ID, env.ExpiresAt)
	rt.sendControl(peer.InstanceID, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckAccepted})
}

func proposalComplete(p proto.PeerProposalPayload, d proto.PeerProposalDecisionPayload, local string) {
	if d.Decision != "accept" {
		return
	}
	here, remote, err := db.FederationProposalApplied(p.ID, p.Revision)
	if err != nil {
		return
	}
	has := func(ids []string, id string) bool {
		for _, v := range ids {
			if id == v {
				return true
			}
		}
		return false
	}
	selected, _, err := proposalSelection(p, d.ItemIDs, d.WithoutMembers)
	if err != nil {
		return
	}
	for _, item := range p.Items {
		if !selected[item.ID] {
			continue
		}
		if (item.Host == local || item.Source == local) && !has(here, item.ID) {
			return
		}
		if (item.Host != local || item.Kind == proto.ProposalGroupLink && item.Source != local) && !has(remote, item.ID) {
			return
		}
	}
	state := "accepted"
	if len(selected) < len(p.Items) {
		state = "partially_accepted"
	}
	_ = db.CompleteFederationProposal(p.ID, p.Revision, state)
}

// shareMembersOnOperatorAccept shares the member status of each inbound edge
// an operator just accepted from a peer's proposal: the operator, not a
// delegation, consented to the link, and member visibility is on by default.
func shareMembersOnOperatorAccept(p proto.PeerProposalPayload, changes []db.ProposalLocalChange) {
	local, err := proposalLocalID()
	if err != nil || p.Origin == local {
		return
	}
	visible := false
	for _, c := range changes {
		if c.Link != nil && c.Link.Direction == "in" {
			if _, err := db.SetFederationGroupLinkFlags(c.Link.ID, &visible, nil, nil); err != nil {
				logLink("could not share member status on the accepted link", append(linkLogArgs(c.Link), "error", err)...)
			}
		}
	}
}

// openChannelsOnAccept opens the chat channels over each inbound edge that an operator just
// accepted, or that is accepted since the peer may do everything here. Whoever proposed it first:
// the peer may have added or changed it in a counter. One that the operator set to messages only
// before that stays so. shown are the links of which an operator read in the proposal what they open.
func openChannelsOnAccept(changes []db.ProposalLocalChange, shown []string) {
	off := false
	var read []string
	for _, c := range changes {
		if c.Link == nil {
			continue
		}
		l, err := db.GetFederationGroupLink(c.Link.ID)
		if err != nil || l == nil || l.ChannelsTold && l.ChannelsOff {
			continue
		}
		if slices.Contains(shown, l.ID) {
			read = append(read, l.ID)
		}
		if l.Direction == "in" {
			if _, err := db.SetFederationGroupLinkFlags(c.Link.ID, nil, nil, &off); err != nil {
				logLink("could not open the chat channels on the accepted link", append(linkLogArgs(c.Link), "error", err)...)
			}
		}
	}
	linkChannelsRead(read)
}

func proposalLinks(p proto.PeerProposalPayload, local string) ([]db.FederationGroupLink, error) {
	links := []db.FederationGroupLink{}
	for _, item := range p.Items {
		if item.Kind != proto.ProposalGroupLink {
			continue
		}
		groupID, direction, remoteID, remoteName := item.GroupID, "in", item.SourceGroupID, item.SourceGroupName
		if item.Source == local {
			groupID, direction, remoteID, remoteName = item.SourceGroupID, "out", item.GroupID, item.GroupName
		}
		g, err := db.FederationGroupByIdentity(groupID)
		if err != nil {
			return nil, err
		}
		if g == nil || g.IsArchived() {
			return nil, errors.New("local group no longer exists")
		}
		links = append(links, db.FederationGroupLink{ID: "xlink_" + p.ID + "_" + item.ID, LocalGroupID: g.ID, RemoteGroupID: remoteID, RemoteGroupName: remoteName, Direction: direction, Mode: item.Mode, ItemID: item.ID})
	}
	return links, nil
}

func handleRemoteGroupLinkAdd(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, in linkAddBody) {
	if !requireHuman(w, r, "link groups across nodes") {
		return
	}
	peer, err := resolveFederationPeerOpt(in.ToPeer, false)
	if err != nil {
		writeFedErr(w, err)
		return
	}
	local, err := proposalLocalID()
	if err != nil {
		writeError(w, 503, "identity", err.Error())
		return
	}
	mode := in.Mode
	if mode == "" {
		mode = db.LinkModeMembersToMembers
	}
	gid, err := db.FederationGroupIdentity(g.ID)
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	p := proto.PeerProposalPayload{ID: proto.NewEnvelopeID(), Origin: local, Author: local, Revision: 1, Deadline: time.Now().Add(peerProposalTTL).UTC().Format(time.RFC3339Nano), Items: []proto.ProposalItem{{Kind: proto.ProposalGroupLink, Host: peer.InstanceID, GroupID: in.ToGroupID, Source: local, SourceGroupID: gid, Mode: mode}}}
	if in.Bidir {
		p.Items = append(p.Items, proto.ProposalItem{Kind: proto.ProposalGroupLink, Host: local, GroupID: gid, Source: peer.InstanceID, SourceGroupID: in.ToGroupID, Mode: mode})
		// The reverse edge delivers into this group, which the peer must be
		// able to see: its sender resolves the group from our catalog, and we
		// only accept ingress into a group shared with the peer. Asking for
		// the edge consents to that much, so share the name and description
		// (never the member list) in the same proposal when not shared yet.
		if fedPeerGroupGrant(peer.InstanceID, g.ID, "") == nil {
			p.Items = append(p.Items, proto.ProposalItem{Kind: proto.ProposalShareVisibility, Host: local, GroupID: gid})
		}
	}
	if err = normalizeProposalAPI(&p, local, peer.InstanceID); err == nil {
		err = validatePeerProposal(p, local, peer.InstanceID)
	}
	if err != nil {
		writeError(w, 400, "invalid_arg", err.Error())
		return
	}
	links, err := proposalLinks(p, local)
	if err != nil {
		writeError(w, 400, "invalid_arg", err.Error())
		return
	}
	for i := range links {
		links[i].MembersHidden = in.MemberVisibility != nil && !*in.MemberVisibility
		links[i].MessagingOff = in.Messaging != nil && !*in.Messaging
	}
	event, err := proposalEvent(p, peer.InstanceID, proto.KindPeerProposal, p)
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	row := proposalRecord(p, peer.InstanceID, proposalAuthority(p, local), "sent")
	if _, err = db.SaveFederationProposal(row, 0, &event, links...); err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	for i := range links {
		links[i].Peer, links[i].ProposalID = peer.InstanceID, p.ID
		logLink("create requested", append(linkLogArgs(&links[i]), "group", g.Name, "envelope", event.ID, "member_visibility", !links[i].MembersHidden, "messaging", !links[i].MessagingOff)...)
	}
	cat, _, _ := fedCatalogFor(peer.InstanceID)
	remoteGroup := proposalPeerGroup(cat, in.ToGroupID)
	edges, notes, read := []map[string]any{}, []string{}, []string{}
	for _, l := range links {
		opens, note := linkChannelsNote(&l)
		if note != "" {
			notes = append(notes, note)
			read = append(read, l.ID)
		}
		state := "pending"
		if l.Direction == "out" && remoteGroup != nil && remoteGroup.HasCap(proto.CapGroupLinkAccept) {
			state = "connecting"
		}
		edge := map[string]any{"id": l.ID, "direction": l.Direction, "state": state, "request_id": p.ID, "deadline": p.Deadline}
		if opens != "" {
			edge["opens_channels"] = opens
		}
		edges = append(edges, edge)
	}
	linkChannelsRead(read)
	if rt := currentFederation(); rt != nil {
		rt.kickOutbox()
	}
	out := map[string]any{"edges": edges}
	if len(notes) > 0 {
		out["channels_note"] = strings.Join(notes, "\n  ")
	}
	writeJSON(w, 202, out)
}

// handleRemoteGroupLinkUpdate changes this node's half of a cross-node
// link's member visibility, messaging and chat channels. The mode stays as both nodes
// agreed it: remove the link and link again to change that.
func handleRemoteGroupLinkUpdate(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, id string) {
	if !requireHuman(w, r, "change a cross-node group link") {
		return
	}
	var in struct {
		Mode             string `json:"mode,omitempty"`
		MemberVisibility *bool  `json:"member_visibility"`
		Messaging        *bool  `json:"messaging"`
		Channels         *bool  `json:"channels"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeError(w, 400, "invalid_arg", "bad body: "+err.Error())
		return
	}
	if in.Mode != "" {
		writeError(w, 400, "invalid_arg", "a cross-node link keeps the mode both nodes agreed; remove it and link again to change it")
		return
	}
	if in.Channels != nil && !chatMachinesOn() {
		writeError(w, 400, "invalid_arg", "a link between machines carries messages only, no chat channels")
		return
	}
	if in.MemberVisibility == nil && in.Messaging == nil && in.Channels == nil {
		writeError(w, 400, "invalid_arg", "member_visibility, messaging or channels is required")
		return
	}
	link, err := db.GetFederationGroupLink(id)
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	if link == nil || link.LocalGroupID != g.ID {
		writeError(w, 404, "not_found", "no link in this group")
		return
	}
	var hidden, off, channelsOff *bool
	if in.MemberVisibility != nil {
		v := !*in.MemberVisibility
		hidden = &v
	}
	if in.Messaging != nil {
		v := !*in.Messaging
		off = &v
	}
	if in.Channels != nil {
		v := !*in.Channels
		channelsOff = &v
	}
	if ok, err := db.SetFederationGroupLinkFlags(id, hidden, off, channelsOff); err != nil {
		writeError(w, 500, "io", err.Error())
		return
	} else if !ok {
		writeError(w, 404, "not_found", "no link in this group")
		return
	}
	if in.Channels != nil {
		linkChannelsRead([]string{id}) // it is what they just decided
	}
	link, err = db.GetFederationGroupLink(id)
	if err != nil || link == nil {
		writeError(w, 500, "io", "link changed while updating it")
		return
	}
	logLink("link settings changed", append(linkLogArgs(link), "group", g.Name, "member_visibility", !link.MembersHidden, "messaging", !link.MessagingOff, "channels", !link.ChannelsOff)...)
	// The peer's catalog of this node carries the shared member status.
	if link.Direction == "in" && in.MemberVisibility != nil {
		broadcastFederationCatalogs()
	}
	out := map[string]any{"id": id, "member_visibility": !link.MembersHidden, "messaging": !link.MessagingOff}
	if on := core.RemoteLinkChannelsShown(link); on != nil {
		out["channels"] = *on
	}
	writeJSON(w, 200, out)
}

func handleRemoteGroupLinkRemove(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, id string) {
	if !requireHuman(w, r, "revoke cross-node group link") {
		return
	}
	link, err := db.GetFederationGroupLink(id)
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	if link == nil || link.LocalGroupID != g.ID {
		writeError(w, 404, "not_found", "no link in this group")
		return
	}
	// Deleting removes the edge on both nodes: the peer is told to drop its
	// half, and the row here becomes a hidden tombstone so no old acceptance
	// can bring it back. A revoked link was already settled with the peer
	// and is simply removed.
	payload := proto.GroupLinkRevokePayload{ProposalID: link.ProposalID, ItemID: link.ItemID}
	raw, _ := json.Marshal(payload)
	event := db.FederationProposalEvent{ID: proto.NewEnvelopeID(), ProposalID: link.ProposalID, Peer: link.Peer, Kind: proto.KindGroupLinkRevoke, Payload: string(raw), ExpiresAt: time.Now().Add(peerProposalTTL)}
	prev, err := db.DeleteFederationGroupLink(id, &event)
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	if prev == "" {
		writeError(w, 404, "not_found", "no link in this group")
		return
	}
	told := prev != "revoked"
	logLink("deleted by the operator", append(linkLogArgs(link), "from", prev, "to", db.LinkStateDeleted, "revoke_sent", told, "envelope", event.ID)...)
	retireLinkShare(link)
	if rt := currentFederation(); rt != nil {
		rt.kickOutbox()
	}
	w.WriteHeader(204)
}

// retireLinkShare removes the visibility share a two-way link request made
// for its inbound edge (handleRemoteGroupLinkAdd), once that edge is deleted
// and no other inbound link from the peer into the group is left. A share
// that predates the request was never part of it and is kept, and so is one
// the operator has since widened to include the member list. A peer's
// proposal never adds a share on our behalf, so its shares are left alone.
func retireLinkShare(link *db.FederationGroupLink) {
	if link.Direction != "in" {
		return
	}
	// Whatever happens to the share, the link's own member status share
	// (federation_link_visibility.go) has ended: refresh the peer's catalog.
	defer broadcastFederationCatalogs()
	row, err := db.GetFederationProposal(link.ProposalID)
	if err != nil || row == nil {
		return
	}
	var p proto.PeerProposalPayload
	if json.Unmarshal([]byte(row.Body), &p) != nil {
		return
	}
	local, err := proposalLocalID()
	if err != nil || p.Origin != local {
		return // only our own two-way request adds a share for its edge
	}
	gid, err := db.FederationGroupIdentity(link.LocalGroupID)
	if err != nil {
		return
	}
	share := ""
	for _, item := range p.Items {
		if item.Kind == proto.ProposalShareVisibility && item.Host == local && item.GroupID == gid {
			share = item.ID
		}
	}
	if share == "" {
		return
	}
	here, _, err := db.FederationProposalApplied(p.ID, row.Revision)
	if err != nil || !slices.Contains(here, share) {
		return
	}
	links, err := db.ListFederationGroupLinks(link.LocalGroupID)
	if err != nil {
		return
	}
	for _, other := range links {
		if other.ID != link.ID && other.Peer == link.Peer && other.Direction == "in" && (other.LocalState == "active" || other.LocalState == "pending") {
			return
		}
	}
	scope := db.FederationGroupScope(link.LocalGroupID)
	grants, err := db.ListFederationPeerGrants(link.Peer)
	if err != nil {
		return
	}
	for _, g := range grants {
		// A share applied over an existing grant keeps that grant's
		// created_at, so an older grant was not made by this request.
		if g.Slug != PermGroupsVisibilityRead || g.Scope != scope || g.SpawnPolicy.IncludeMembers || g.CreatedAt.Before(row.CreatedAt) {
			continue
		}
		if removed, err := db.DeleteFederationPeerGrant(link.Peer, g.Slug, g.Scope); err == nil && removed {
			logLink("removed the share made for the link", append(linkLogArgs(link), "slug", g.Slug)...)
		}
	}
}

func (rt *fedRuntime) acceptGroupLinkRevoke(peer *db.FederationPeer, env *proto.Envelope) {
	var p proto.GroupLinkRevokePayload
	if env.From.Agent != "" || env.DecodePayload(&p) != nil {
		return
	}
	id := "xlink_" + p.ProposalID + "_" + p.ItemID
	link, err := db.GetFederationGroupLink(id)
	if err != nil {
		return
	}
	prev, err := db.RecordFederationGroupLinkRevoked(id, peer.InstanceID)
	if err != nil {
		return
	}
	if link != nil && link.Peer == peer.InstanceID && prev != "" {
		logLink("deleted by the peer", append(linkLogArgs(link), "from", prev, "to", db.LinkStateDeleted, "envelope", env.ID)...)
		retireLinkShare(link)
	} else {
		// Already gone here (or never existed): acknowledge, so the peer's
		// revoke settles instead of retrying until it expires.
		logLink("peer deleted a link not listed here", "link", id, "peer", peer.InstanceID, "envelope", env.ID)
	}
	rt.sendControl(peer.InstanceID, proto.KindAck, env.ID, proto.AckPayload{Status: proto.AckAccepted})
}

func proposalAccessRequests() []dashboardAccessRequest {
	out := []dashboardAccessRequest{}
	local, err := proposalLocalID()
	if err != nil {
		return out
	}
	rows, err := db.ListActionableFederationProposals(time.Now(), maxResolvedApprovals)
	if err != nil {
		return out
	}
	for _, row := range rows {
		view := proposalView(row, local)
		purpose := "peer_proposal"
		var link map[string]any
		var p proto.PeerProposalPayload
		_ = json.Unmarshal([]byte(row.Body), &p)
		if len(p.Items) == 1 && p.Items[0].Kind == proto.ProposalGroupLink {
			purpose = "group_link"
			item := p.Items[0]
			direction := "out"
			if item.Host == local {
				direction = "in"
			}
			link = map[string]any{"source_group": item.SourceGroupName, "source_peer_label": view["peer_label"], "dest_group": item.GroupName, "mode": item.Mode, "direction": direction}
		}
		status := row.State
		if status == "sent" || status == "countered" {
			status = "pending"
		}
		out = append(out, dashboardAccessRequest{ID: row.ID, Purpose: purpose, Proposal: view, Link: link, OriginPeer: row.Peer, Perm: PermGroupsLinkAccept, Status: status, CreatedAt: row.CreatedAt.UTC().Format(time.RFC3339), Deadline: row.Deadline.UTC().Format(time.RFC3339), BodyLabel: p.Note})
	}
	return out
}

func serveProposalAccessDecision(w http.ResponseWriter, r *http.Request, row db.FederationPeerProposal) {
	if !requireHuman(w, r, "decide peer link request") {
		return
	}
	var in struct {
		Decision string `json:"decision"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil {
		writeError(w, 400, "invalid_arg", "invalid link decision")
		return
	}
	var p proto.PeerProposalPayload
	if json.Unmarshal([]byte(row.Body), &p) != nil {
		writeError(w, 500, "io", "invalid stored proposal")
		return
	}
	if len(p.Items) != 1 || p.Items[0].Kind != proto.ProposalGroupLink {
		writeError(w, 400, "invalid_arg", "use the proposal decision route to select items")
		return
	}
	local, err := proposalLocalID()
	if err != nil {
		writeError(w, 503, "identity", err.Error())
		return
	}
	if p.Author == local {
		writeError(w, 409, "awaiting_peer", "waiting for the peer to decide this revision")
		return
	}
	d := proto.PeerProposalDecisionPayload{ID: p.ID, Revision: p.Revision, RevisionHash: proposalHash(p), Decision: "accept", ItemIDs: []string{p.Items[0].ID}}
	switch in.Decision {
	case "approve", "approve_future":
	case "deny":
		d.Decision = "decline"
		d.ItemIDs = nil
	default:
		writeError(w, 400, "invalid_arg", "use approve, approve_future, or deny")
		return
	}
	logLink("operator decided", "proposal", p.ID, "peer", row.Peer, "decision", in.Decision, "link", "xlink_"+p.ID+"_"+p.Items[0].ID)
	setAuditDetail(r, in.Decision+": group link, peer="+row.Peer)
	if err := applyProposalDecision(row, p, d, true, in.Decision == "approve_future"); err != nil {
		logLink("operator decision refused", "proposal", p.ID, "peer", row.Peer, "decision", in.Decision, "reason", err.Error())
		writeError(w, 409, "proposal_refused", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"decision": in.Decision})
}

func proposalCounterKeepsApplied(previous, next proto.PeerProposalPayload) error {
	here, remote, err := db.FederationProposalApplied(previous.ID, previous.Revision)
	if err != nil {
		return err
	}
	applied := map[string]bool{}
	for _, id := range append(here, remote...) {
		applied[id] = true
	}
	replacements := map[string]string{}
	for _, item := range next.Items {
		replacements[item.ID] = proposalItemHash(item)
	}
	for _, item := range previous.Items {
		if applied[item.ID] && replacements[item.ID] != proposalItemHash(item) {
			return errors.New("an applied item cannot be removed or changed; revoke its link or grant separately")
		}
	}
	return nil
}
