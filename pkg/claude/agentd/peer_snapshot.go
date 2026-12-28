package agentd

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/common/buildversion"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Build directly in the local dashboard's schema, starting empty. The shared
// gather is immutable private data, not an authorization result or a full local
// dashboard payload. Every request projects current peer authority onto it.
func (v *peerView) snapshot() (snapshotPayload, error) {
	groups, agents, err := v.groups()
	if err != nil {
		return snapshotPayload{}, err
	}
	out := snapshotPayload{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano), Version: buildversion.AppVersion(),
		AssetsVersion: dashboardAssetsVersion(), Groups: groups, Agents: agents, AgentRosterAuthoritative: true,
		ActivityBots:  activityBotsView{Regular: "still", Slop: "sprites", Wizard: "emoji"},
		HScrollFollow: true, GroupQuickOptions: "hover", DefaultTerminal: "web", DefaultDirectoryPicker: "web",
	}
	// Normal dashboard clients expect arrays/maps, even for withheld concepts.
	// Initialize only empty collections; this introduces no values or names.
	fields := allPeerProjectionFields
	// An agent's view carries no spawn catalogs or defaults: profiles can
	// hold environment values, and agents cannot spawn through a view.
	catalogs := v.agent == nil && peerSpawnCatalogReadable(v)
	if catalogs || v.agent == nil && v.allows(peerViewRule{feature: "spawn.defaults", requires: PermNodeSpawnDefaultsManage}, 0) {
		fields = peerDefaultsProjectionFields
		if p := globalDefaultProfile(); p != nil {
			out.SpawnProfileDefault = p.Name
		}
		if p, _ := db.GetGlobalSandboxProfile(); p != nil {
			out.SandboxProfileDefault = p.Name
		}
	}
	if catalogs {
		fields = peerCatalogProjectionFields
		if err := projectPeerCatalogs(&out); err != nil {
			return snapshotPayload{}, err
		}
	}
	filterPeerFields(reflect.ValueOf(&out).Elem(), peerSnapshotGate(fields))
	// The permission editor builds its rows from the slug catalogue, so a
	// peer shown a group's member permissions gets it too: without it the
	// editor would list no rows and save an empty list over them.
	// So does a peer shown an agent's own overrides, which come with the
	// scope picker's group names: only the groups the peer sees.
	editsAgents, err := projectPeerAgentsPermissions(v, &out, agents)
	if err != nil {
		return snapshotPayload{}, err
	}
	if v.agent == nil && (editsAgents || peerReadsAnyGroupPermissions(v.peer.InstanceID, groups)) {
		out.Slugs = visiblePermissionRegistry(configuredProxyVisibility())
		sort.Slice(out.Slugs, func(i, j int) bool { return out.Slugs[i].Slug < out.Slugs[j].Slug })
	}
	emptyPeerCollections(reflect.ValueOf(&out).Elem())
	// The restricted projection always sends its (small) registry fields. Never
	// accept a local static_version, or let cached blobs cross a peer switch or
	// a permission revocation. Auth session fields stay blank for peer requests.
	return out, nil
}

func emptyPeerCollections(v reflect.Value) {
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			emptyPeerCollections(v.Field(i))
		}
	case reflect.Slice:
		if v.CanSet() && v.IsNil() {
			v.Set(reflect.MakeSlice(v.Type(), 0, 0))
		}
		for i := 0; i < v.Len(); i++ {
			emptyPeerCollections(v.Index(i))
		}
	case reflect.Map:
		if v.CanSet() && v.IsNil() {
			v.Set(reflect.MakeMap(v.Type()))
		}
	}
}

func peerDashboardState(s proto.AgentStatus) agentState {
	out := agentState{Status: s.Status, SubagentCount: s.Subagents, BgShellCount: s.BackgroundShells, MonitorCount: s.Monitors, Model: s.Model, EffortLevel: s.Effort, Harness: s.Harness, RecoveryStatus: s.RecoveryStatus}
	if s.WaitingSince != nil {
		out.AwaitingSince = s.WaitingSince.UTC().Format(time.RFC3339)
	}
	if s.Context != nil {
		out.ContextPct = s.Context.Percent
		out.TokensInput = s.Context.InputTokens
		out.TokensOutput = s.Context.OutputTokens
		out.ContextWindowSize = s.Context.Window
	}
	// Translate the coarse federation exit reason back to the dashboard's
	// established labels; arbitrary local exit text is never forwarded.
	switch s.ExitReason {
	case "crashed":
		out.ExitReason = "unexpected"
	case "stopped":
		out.ExitReason = "daemon_kill"
	case "clean":
		out.ExitReason = "logout"
	}
	return out
}

func (v *peerView) gatheredStatusSnapshot() *statusSnapshot {
	if v == nil {
		return gatheredStatusSnapshot()
	}
	return gatheredPeerStatusSnapshot()
}

func (v *peerView) groups() ([]dashboardGroup, []dashboardAgent, error) {
	subscriptions := snapshotClaudeSubscriptions()
	groups, err := db.ListAgentGroups()
	if err != nil {
		return nil, nil, err
	}
	out := []dashboardGroup{}
	agents := map[string]dashboardAgent{}
	var shared *statusSnapshot
	rules := peerViewRules()
	// The settings a peer may change in a group reach it too, so its editors
	// start from the real values (peerGroupGrants lists its grants once).
	// An agent's view gets neither: its routes change no setting it would
	// need to read first, and environment or startup context are the
	// operator's.
	var settings, agentHeld map[string][]string
	if v != nil && v.agent == nil {
		settings = peerGroupGrants(v.peer.InstanceID, groups)
		// So do the member settings its editors change (peerAgentGrants).
		agentHeld = v.agentGrants(groups)
	}
	for _, g := range groups {
		if g.IsArchived() || (v != nil && !fedPeerGroupVisible(v.peer.InstanceID, g.ID)) {
			continue
		}
		row := dashboardGroup{ID: g.ID, Name: g.Name, Descr: g.Descr, Members: []dashboardMember{}}
		descrs := map[string]string{}
		status := v.allows(rules["GET /api/snapshot"], g.ID)
		roster := v.allows(rules["feature:roster"], g.ID)
		presence := v.allows(rules["feature:presence"], g.ID)
		mail := v.allows(rules["POST /api/operator-message"], g.ID)
		states := map[string]proto.AgentStatus{}
		if status || presence {
			if shared == nil {
				shared = v.gatheredStatusSnapshot()
			}
			for _, s := range fedGroupAgentStatuses(g.ID, shared) {
				states[s.Agent] = s
			}
		}
		if status || roster || presence || mail {
			members, err := db.ListAgentGroupMembers(g.ID)
			if err != nil {
				return nil, nil, err
			}
			for _, m := range members {
				aid, err := db.AgentIDForConv(m.ConvID)
				if err != nil {
					return nil, nil, err
				}
				a, err := db.GetAgent(aid)
				if err != nil {
					return nil, nil, err
				}
				if a == nil || !a.Active() && !db.AgentAway(aid) || a.CurrentConvID != m.ConvID {
					continue
				}
				ar := dashboardMember{AgentID: aid, ConvID: m.ConvID, Title: agentwire.ShownTitle(agentwire.TitleFor(m.ConvID), aid)}
				// A viewer learns only of agents running on its own subscription.
				if sub := subscriptions.forAgent(aid); sub != nil && v != nil && sub.Peer == v.peer.InstanceID {
					ar.ClaudeSubscription = sub
				}
				descrs[aid] = db.ShownMemberDescr(m.Descr)
				fp, err := db.ProjectedAgentFederationPresence(aid)
				if err != nil {
					return nil, nil, err
				}
				if fp != nil {
					ar.FederationPresence = &db.AgentFederationPresence{AgentID: aid, HomeInstance: fp.HomeInstance, State: fp.State, CurrentInstance: fp.CurrentInstance, HopCount: fp.HopCount, ArrivedAt: fp.ArrivedAt, PredecessorInstance: fp.PredecessorInstance}
				}
				if roster {
					ar.Role = m.Role
				}
				if s, ok := states[aid]; ok {
					if status {
						ar.State = peerDashboardState(s)
						ar.taskRefView = taskRefView{TaskURL: s.TaskURL, TaskLabel: s.TaskLabel}
					}
					ar.Online = s.Online
				}
				if fp != nil && fp.State == "away" {
					ar.Online = false
					ar.State.Status = "away"
				}
				if ar.Online {
					row.Online++
				}
				filterPeerFields(reflect.ValueOf(&ar).Elem(), map[string]bool{"identity": true, "roster": roster, "presence": presence || status, "status": status})
				row.Members = append(row.Members, ar)
				if !a.Active() {
					continue
				}
				prior, exists := agents[aid]
				if !exists {
					prior = dashboardAgent{AgentID: aid, ConvID: m.ConvID, Title: ar.Title, Groups: []string{}, OwnedGroups: []string{}, Effective: []string{}}
				}
				if status {
					// A link one of its groups showed stays when a later
					// group, whose grants show none, refreshes its state.
					link := prior.State.RemoteControlURL
					prior.State = ar.State
					if prior.State.RemoteControlURL == "" {
						prior.State.RemoteControlURL = link
					}
					prior.taskRefView = ar.taskRefView
				}
				if status || presence {
					prior.Online = ar.Online
				}
				prior.Groups = append(prior.Groups, g.Name)
				agents[aid] = prior
			}
		}
		sort.Slice(row.Members, func(i, j int) bool { return row.Members[i].AgentID < row.Members[j].AgentID })
		filterPeerFields(reflect.ValueOf(&row).Elem(), allPeerProjectionFields)
		emptyPeerCollections(reflect.ValueOf(&row).Elem())
		if held := settings[g.Name]; len(held) > 0 {
			projectPeerGroupSettings(&row, g, v.peer.InstanceID, held)
			if err := projectPeerGroupPermissions(&row, g, held); err != nil {
				return nil, nil, err
			}
		}
		// The Remote Access link controls the session as an interactive terminal
		// does, so the peer's operator gets it where it may attach to the
		// group's agents; a peer's agent, which cannot attach, never does. It
		// comes from the shared gather, which read no pane for it.
		if status && shared != nil && v != nil && v.agent == nil && fedPeerAllows(v.peer.InstanceID, g.ID, PermSessionsAttach) {
			for i := range row.Members {
				m := &row.Members[i]
				if !m.Online {
					continue
				}
				if url := shared.states[m.ConvID].RemoteControlURL; url != "" {
					m.State.RemoteControlURL = url
					if a, ok := agents[m.AgentID]; ok {
						a.State.RemoteControlURL = url
						agents[m.AgentID] = a
					}
				}
			}
		}
		for i := range row.Members {
			if m := &row.Members[i]; slices.Contains(settings[g.Name], PermGroupsMembersManage) || len(agentHeld[m.AgentID]) > 0 {
				if err := projectPeerMemberSettings(m, descrs[m.AgentID], settings[g.Name], agentHeld[m.AgentID]); err != nil {
					return nil, nil, err
				}
			}
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	rows := []dashboardAgent{}
	for _, a := range agents {
		sort.Strings(a.Groups)
		rows = append(rows, a)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].AgentID < rows[j].AgentID })
	return out, rows, nil
}

// Only counts of shared, identifiable agents enter a map card. Online and
// attention are computed from individually authorized presence/status fields.
// Resources are already cached node metadata, never a new probe on this path.
func servePeerSummary(w http.ResponseWriter, _ *http.Request, v *peerView, _ peerViewRule) {
	groups, agents, err := v.groups()
	if err != nil {
		writeError(w, 503, "snapshot_unavailable", "shared status unavailable")
		return
	}
	online, waiting := 0, 0
	for _, a := range agents {
		if a.Online {
			online++
		}
		if a.Online && (a.State.Status == session.StatusAwaitingInput || a.State.Status == session.StatusAwaitingPermission) {
			waiting++
		}
	}
	if v == nil || v.unrestricted() {
		// Unrestricted visibility includes loose agents, which are deliberately
		// absent from a restricted peer's group-scoped projection.
		active, err := db.ListActiveAgents()
		if err != nil {
			writeError(w, 503, "snapshot_unavailable", "shared status unavailable")
			return
		}
		seen := map[string]bool{}
		for _, a := range agents {
			seen[a.AgentID] = true
		}
		var shared *statusSnapshot
		for _, a := range active {
			if seen[a.AgentID] {
				continue
			}
			if shared == nil {
				shared = v.gatheredStatusSnapshot()
			}
			agents = append(agents, dashboardAgent{AgentID: a.AgentID})
			st := shared.states[a.CurrentConvID]
			live := core.IsConvOnlineInSessions(shared.sessions[a.CurrentConvID], shared.alive)
			if live {
				online++
			}
			if live && (st.Status == session.StatusAwaitingInput || st.Status == session.StatusAwaitingPermission) {
				waiting++
			}
		}
	}
	out := map[string]any{"version": buildversion.AppVersion(), "update_available": nil, "presence": "online", "shared_groups": len(groups), "shared_agents": len(agents), "online_agents": online, "waiting_for_input": waiting}
	nodeUpdates.Lock()
	updateService := nodeUpdates.service
	nodeUpdates.Unlock()
	if updateService != nil {
		status := updateService.Status()
		out["update_available"] = status.UpdateAvailable
		if status.LatestVersion != "" {
			out["latest_version"] = status.LatestVersion
		}
		out["update_checked_at"] = status.CheckedAt
	}
	if v == nil || fedPeerReadsNode(v.peer.InstanceID) {
		if node := localNodeMetadata(); node != nil {
			resources := node.Resources
			// Host-wide agent totals are not the shared counts displayed by the map.
			resources.Agents = nil
			out["resources"] = resources
			out["health"] = resources.Status
		}
	}
	// The task boards it reads, summed, for the fleet map card.
	if counts := peerSummaryTaskboardCounts(v); counts != nil {
		out["taskboard"] = counts
	}
	// Revalidate every request so trust and grants cannot remain usable in a
	// browser cache after revocation. The ETag is over the authorized response.
	w.Header().Set("Cache-Control", "private, no-cache")
	writeJSON(w, 200, out)
}

func peerSummaryETag(w *peerViewResponse, r *http.Request) {
	peerETag(w, r, w.body.Bytes())
}

// peerSnapshotGeneratedAt matches the snapshot's own timestamp, which changes
// on every build and so stays out of its ETag.
var peerSnapshotGeneratedAt = regexp.MustCompile(`"generated_at":"[^"]*"`)

// peerSnapshotETag lets a polling peer ask conditionally (tcl-qamqg7): an
// unchanged projection answers 304 without its tens of KB.
func peerSnapshotETag(w *peerViewResponse, r *http.Request) {
	peerETag(w, r, peerSnapshotGeneratedAt.ReplaceAll(w.body.Bytes(), nil))
}

func peerETag(w *peerViewResponse, r *http.Request, content []byte) {
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(content))
	w.Header().Set("ETag", tag)
	if etagMatches(r.Header.Get("If-None-Match"), tag) {
		w.status = http.StatusNotModified
		w.body.Reset()
		w.Header().Del("Content-Length")
	}
}

// Local map cards use the same lightweight summary without a federation scope.
// The cookie/Origin gate remains the local human authorization boundary.
func handleDashboardNodeSummary(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	serveLocalNodeSummary(w, r)
}

func serveLocalNodeSummary(w http.ResponseWriter, r *http.Request) {
	out := &peerViewResponse{header: make(http.Header)}
	servePeerSummary(out, r, nil, peerViewRule{})
	if out.statusCode() == 200 {
		peerSummaryETag(out, r)
	}
	for k, vals := range out.Header() {
		w.Header()[k] = vals
	}
	w.WriteHeader(out.statusCode())
	if r.Method != http.MethodHead {
		_, _ = w.Write(out.body.Bytes())
	}
}

// projectPeerCatalogs fills the catalogs a node.spawn.read peer reads with
// this node's own snapshot collectors, so the fused dock lists them as this
// node's dashboard does.
func projectPeerCatalogs(out *snapshotPayload) error {
	sandboxProfiles, err := db.ListSandboxProfiles()
	if err != nil {
		return err
	}
	out.SandboxProfiles, out.SandboxProfilesRev = sandboxProfileNamesRev(sandboxProfiles)
	out.Templates = collectTemplatesSnapshot()
	out.Profiles = collectProfilesSnapshot()
	out.Roles = collectRolesSnapshot()
	if out.SavedPrompts, err = db.ListSavedPrompts(); err != nil {
		return err
	}
	return nil
}
