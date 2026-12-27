package agentd

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

const routeAPIVersion = "v1"

var errRouteStaleLaunchGeneration = errors.New("launch generation is stale")

type routePublishRequest struct {
	Host             bool   `json:"host"`
	Group            string `json:"group"`
	GroupID          int64  `json:"group_id,omitempty"`
	GroupGeneration  *int64 `json:"group_generation,omitempty"`
	LaunchGeneration string `json:"launch_generation"`
	Name             string `json:"name"`
	Transport        string `json:"transport"`
	Target           string `json:"target"`
}

type routeOpenRequest struct {
	RouteID          string `json:"route_id"`
	Group            string `json:"group,omitempty"`
	GroupID          int64  `json:"group_id,omitempty"`
	GroupGeneration  *int64 `json:"group_generation,omitempty"`
	LaunchGeneration string `json:"launch_generation"`
}

type routeView struct {
	HostOnly                  bool             `json:"host_only,omitempty"`
	HostLeases                []hostRouteLease `json:"host_leases,omitempty"`
	APIVersion                string           `json:"api_version"`
	ID                        string           `json:"id"`
	GroupID                   int64            `json:"group_id"`
	Group                     string           `json:"group"`
	PublisherAgentID          string           `json:"publisher_agent_id"`
	PublisherConvID           string           `json:"publisher_conv_id,omitempty"`
	PublisherLaunchGeneration string           `json:"publisher_launch_generation"`
	GroupGeneration           int64            `json:"group_generation"`
	Name                      string           `json:"name"`
	// Reference is intentionally friendly enough to paste into an agent
	// message. StableReference carries the numeric group identity so a group
	// rename cannot change the route selector.
	Reference       string `json:"reference"`
	StableReference string `json:"stable_reference"`
	Transport       string `json:"transport"`
	Target          string `json:"target"`
	State           string `json:"state"`
	CreatedAt       string `json:"created_at"`
	WithdrawnAt     string `json:"withdrawn_at,omitempty"`
	WithdrawReason  string `json:"withdraw_reason,omitempty"`
}

type routeLeaseView struct {
	APIVersion               string `json:"api_version"`
	ID                       string `json:"id"`
	RouteID                  string `json:"route_id"`
	RouteReference           string `json:"route_reference,omitempty"`
	ConsumerAgentID          string `json:"consumer_agent_id"`
	ConsumerConvID           string `json:"consumer_conv_id,omitempty"`
	ConsumerLaunchGeneration string `json:"consumer_launch_generation"`
	GroupGeneration          int64  `json:"group_generation"`
	State                    string `json:"state"`
	OpenedAt                 string `json:"opened_at"`
	ClosedAt                 string `json:"closed_at,omitempty"`
	Endpoint                 string `json:"endpoint,omitempty"`
	EndpointState            string `json:"endpoint_state"`
	EndpointError            string `json:"endpoint_error,omitempty"`
}

func routeViewFor(r *db.AgentRoute) routeView {
	v := routeView{HostOnly: r.HostOnly, APIVersion: routeAPIVersion, ID: r.ID, GroupID: r.GroupID, Group: r.GroupName, PublisherAgentID: r.PublisherAgentID, PublisherConvID: r.PublisherConvID, PublisherLaunchGeneration: r.PublisherLaunchGeneration, GroupGeneration: r.GroupGeneration, Name: r.Name, Reference: routeReferenceFor(r), StableReference: stableRouteReferenceFor(r), Transport: r.Transport, Target: r.Target, State: r.State, CreatedAt: r.CreatedAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00"), WithdrawReason: r.WithdrawReason}
	v.HostLeases = hostRoutesForRoute(r.ID)
	if !r.WithdrawnAt.IsZero() {
		v.WithdrawnAt = r.WithdrawnAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00")
	}
	return v
}

func routeLeaseViewFor(l *db.AgentRouteLease) routeLeaseView {
	routeReference := ""
	if route, err := db.GetAgentRoute(l.RouteID); err == nil && route != nil {
		routeReference = routeReferenceFor(route)
	}
	endpointStatus := routeConsumerEndpointStatusForLease(l.ID)
	if l.State != db.RouteLeaseOpen {
		if endpointStatus.state != "refused" {
			endpointStatus = routeConsumerEndpointStatus{state: "closed"}
		}
	} else if endpointStatus.state == "" {
		endpointStatus.state = "pending"
	}
	v := routeLeaseView{APIVersion: routeAPIVersion, ID: l.ID, RouteID: l.RouteID, RouteReference: routeReference, ConsumerAgentID: l.ConsumerAgentID, ConsumerConvID: l.ConsumerConvID, ConsumerLaunchGeneration: l.ConsumerLaunchGeneration, GroupGeneration: l.GroupGeneration, State: l.State, OpenedAt: l.OpenedAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00"), Endpoint: endpointStatus.endpoint, EndpointState: endpointStatus.state, EndpointError: endpointStatus.err}
	if !l.ClosedAt.IsZero() {
		v.ClosedAt = l.ClosedAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00")
	}
	return v
}

func routeReferenceFor(r *db.AgentRoute) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.PublisherAgentID) + "/" + strings.TrimSpace(r.Name)
}

func stableRouteReferenceFor(r *db.AgentRoute) string {
	if r == nil {
		return ""
	}
	if r.HostOnly {
		return "host/" + routeReferenceFor(r)
	}
	return strconv.FormatInt(r.GroupID, 10) + "/" + strings.TrimSpace(r.PublisherAgentID) + "/" + strings.TrimSpace(r.Name)
}

func writeRouteError(w http.ResponseWriter, status int, code, detail string) {
	writeJSON(w, status, map[string]any{"api_version": routeAPIVersion, "error": detail, "code": code})
}

func routeGroup(group string, groupID int64) (*db.AgentGroup, error) {
	if groupID != 0 {
		g, err := db.GetAgentGroupByID(groupID)
		if err != nil {
			return nil, err
		}
		if g == nil {
			return nil, sql.ErrNoRows
		}
		if named := strings.TrimSpace(group); named != "" {
			selected, selectErr := routeGroup(named, 0)
			if selectErr != nil || selected == nil || selected.ID != g.ID {
				return nil, errors.New("group and group_id select different groups")
			}
		}
		return g, nil
	}
	group = strings.TrimSpace(group)
	if group == "" {
		return nil, errors.New("explicit group selection is required")
	}
	if id, err := strconv.ParseInt(group, 10, 64); err == nil && id > 0 {
		return routeGroup("", id)
	}
	g, err := db.GetAgentGroupByName(group)
	if err != nil {
		return nil, err
	}
	if g == nil {
		return nil, sql.ErrNoRows
	}
	return g, nil
}

func routeGeneration(g *db.AgentGroup, requested *int64) int64 {
	if requested != nil {
		return *requested
	}
	return g.RouteGeneration
}

// routeLaunchGeneration derives the current launch identity when the caller
// does not send one. Existing session launch generations are preferred; test
// and legacy sessions without one fall back to the current conversation
// generation, which still prevents a rotated agent from inheriting a route.
func routeLaunchGeneration(convID, supplied string) (string, error) {
	supplied = strings.TrimSpace(supplied)
	if supplied != "" {
		if current, known := knownRouteLaunchGeneration(convID); known && current != supplied {
			return "", fmt.Errorf("%w: current launch generation is %q", errRouteStaleLaunchGeneration, current)
		}
		return supplied, nil
	}
	rows, err := db.FindSessionsByConvID(convID)
	if err != nil {
		return "", err
	}
	for _, row := range rows {
		identity, err := db.GetSessionExitLaunchIdentity(row.ID)
		if err == nil && strings.TrimSpace(identity.Generation) != "" {
			return identity.Generation, nil
		}
	}
	return convID, nil
}

func knownRouteLaunchGeneration(convID string) (string, bool) {
	rows, err := db.FindSessionsByConvID(convID)
	if err != nil {
		return "", false
	}
	for _, row := range rows {
		identity, err := db.GetSessionExitLaunchIdentity(row.ID)
		if err == nil && identity.Generation != "" {
			return identity.Generation, true
		}
	}
	return "", false
}

func routeCallerAgent(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	// The namespace helper is a sibling process, not a harness descendant. Its
	// opaque capability is accepted on read-only route discovery; mutation uses
	// the narrower consume-lifecycle helper below.
	if r.Method == http.MethodGet {
		if capability, present, valid := routeHelperCredentialForRequest(r); present {
			if !valid {
				writeRouteError(w, http.StatusUnauthorized, "route_helper_auth", "route helper credential is missing, stale, or invalid")
				return "", "", false
			}
			return capability.convID, capability.agentID, true
		}
	}
	convID, ok := requireAgent(w, r)
	if !ok {
		return "", "", false
	}
	agentID, err := db.AgentIDForConv(convID)
	if err != nil || agentID == "" {
		writeRouteError(w, http.StatusForbidden, "route_identity", "caller has no stable agent identity")
		return "", "", false
	}
	return convID, agentID, true
}

func requireRouteConsumeCapability(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, context ...ActionContext) (string, string, bool) {
	if capability, present, valid := routeHelperCredentialForRequest(r); present {
		if !valid {
			writeRouteError(w, http.StatusUnauthorized, "route_helper_auth", "route helper credential is missing, stale, or invalid")
			return "", "", false
		}
		member, err := db.FindAgentMemberInGroup(g.ID, capability.agentID)
		if err != nil {
			writeRouteError(w, http.StatusInternalServerError, "route_authority", "could not verify group membership")
			return "", "", false
		}
		if member == nil {
			writeRouteError(w, http.StatusForbidden, "route_not_member", "caller is not a member of the target group")
			return "", "", false
		}
		return requireRoutePermissionForIdentity(w, r, g, capability.convID, capability.agentID, PermRoutesConsume, context...)
	}
	return requireRouteCapability(w, r, g, PermRoutesConsume, context...)
}

func requireRouteMembership(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) (string, string, bool) {
	convID, agentID, ok := routeCallerAgent(w, r)
	if !ok {
		return "", "", false
	}
	member, err := db.FindAgentMemberInGroup(g.ID, agentID)
	if err != nil {
		writeRouteError(w, http.StatusInternalServerError, "route_authority", "could not verify group membership")
		return "", "", false
	}
	if member == nil {
		writeRouteError(w, http.StatusForbidden, "route_not_member", fmt.Sprintf("caller is not a member of target group %q", g.Name))
		return "", "", false
	}
	return convID, agentID, true
}

// requireRouteCapability keeps route membership as a structural prerequisite,
// then delegates permission precedence and scope evaluation to the central
// resolver. Group-tier grants are restricted to this exact target group by
// resolveGroupBoundPermissionVerdictForRequest.
func requireRouteCapability(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, slug string, context ...ActionContext) (string, string, bool) {
	convID, agentID, ok := requireRouteMembership(w, r, g)
	if !ok {
		return "", "", false
	}

	return requireRoutePermissionForIdentity(w, r, g, convID, agentID, slug, context...)
}

func requireRoutePermissionForIdentity(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, convID, agentID, slug string, context ...ActionContext) (string, string, bool) {
	actx := ActionContext{Group: g.Name}
	if len(context) != 0 {
		actx = context[0]
	}
	var verdict permVerdict
	var err error
	if actx.RemotePeer != "" {
		src, readErr := loadPermSourcesWithReadPolicy(convID, true)
		err = readErr
		verdict = resolveRemotePermissionVerdictForActionFrom(r, src, slug, actx)
	} else {
		verdict, err = resolveGroupBoundPermissionVerdictForRequest(r, convID, slug, g.ID)
	}
	if err != nil {
		writeRouteError(w, http.StatusInternalServerError, "route_authority", "could not resolve permission")
		return "", "", false
	}
	if verdict.Resolution == permAllow {
		eval := evalPermissionScope(verdict, convID, actx)
		if eval.Satisfied {
			recordAuditPermissionScope(r, slug, eval.Matched)
			return convID, agentID, true
		}
	}
	writeRoutePermissionRefusal(w, g, slug)
	return "", "", false
}

func writeRoutePermissionRefusal(w http.ResponseWriter, g *db.AgentGroup, slug string) {
	writeRouteError(w, http.StatusForbidden, "route_permission", fmt.Sprintf("caller is not granted %q for target group %q; grant the capability on that group, to this agent, globally, or via sudo", slug, g.Name))
}

// routeMembershipMutationAllowed freezes a route-enabled group's online
// roster. Offline changes remain available and advance route_generation via
// the DB membership primitive, invalidating old route credentials at next use.
func routeMembershipMutationAllowed(w http.ResponseWriter, g *db.AgentGroup) bool {
	enabled, err := db.IsAgentGroupRouteEnabled(g.ID, PermRoutesPublish, PermRoutesConsume)
	if err != nil {
		writeRouteError(w, http.StatusInternalServerError, "route_authority", "could not inspect route-enabled group policy")
		return false
	}
	if !enabled {
		return true
	}
	members, err := db.ListAgentGroupMembers(g.ID)
	if err != nil {
		writeRouteError(w, http.StatusInternalServerError, "route_authority", "could not inspect route-enabled group members")
		return false
	}
	for _, member := range members {
		if isConvOnline(member.ConvID) {
			writeRouteError(w, http.StatusConflict, "route_membership_locked", fmt.Sprintf("group %q has live route participants; membership changes require all members to be offline", g.Name))
			return false
		}
	}
	return true
}

func routePublisherLive(route *db.AgentRoute) bool {
	a, err := db.GetAgent(route.PublisherAgentID)
	if err != nil || a == nil || !a.Active() || a.CurrentConvID != route.PublisherConvID {
		return false
	}
	if generation, known := knownRouteLaunchGeneration(route.PublisherConvID); known && generation != route.PublisherLaunchGeneration {
		return false
	}
	return true
}

func refreshRoutePublisher(route *db.AgentRoute) *db.AgentRoute {
	if route == nil || route.State != db.RouteStateReady || routePublisherLive(route) {
		return route
	}
	if err := db.MarkAgentRoutePublisherLost(route.ID, "publisher generation is no longer current"); err == nil {
		routeAdapterCloseRoute(route.ID)
		broadcastFederationCatalogs()
	}
	updated, err := db.GetAgentRoute(route.ID)
	if err == nil && updated != nil {
		return updated
	}
	return route
}

func handleRoutes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		handleRoutesList(w, r)
	case http.MethodPost:
		handleRoutePublish(w, r)
	default:
		writeRouteError(w, http.StatusMethodNotAllowed, "method", "GET or POST required")
	}
}

func handleRoutesList(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("host") == "true" {
		if r.URL.Query().Get("group") != "" || r.URL.Query().Get("group_id") != "" {
			writeRouteError(w, 400, "route_group", "host and group are mutually exclusive")
			return
		}
		handleHostOnlyRoutesList(w, r)
		return
	}
	groupName := strings.TrimSpace(r.URL.Query().Get("group"))
	groupID := parseRouteGroupID(r.URL.Query().Get("group_id"))
	// A caller may omit --group only when the selection is unambiguous. This
	// keeps `routes ls` convenient for a one-group agent while refusing to
	// guess for a member of several groups. Human callers can inspect all
	// groups, which is useful for the operator/dashboard read surface.
	if groupName == "" && groupID == 0 {
		peerClass := classify(peerFromContext(r.Context()))
		switch peerClass {
		case classAgent:
			_, agentID, ok := routeCallerAgent(w, r)
			if !ok {
				return
			}
			groups, groupsErr := db.ListGroupsForAgent(agentID)
			if groupsErr != nil {
				writeRouteError(w, http.StatusInternalServerError, "route_io", "could not resolve caller groups")
				return
			}
			switch len(groups) {
			case 0:
				writeRouteError(w, http.StatusBadRequest, "route_group", "explicit group selection is required")
				return
			case 1:
				groupID = groups[0].ID
			default:
				writeRouteError(w, http.StatusConflict, "ambiguous", routeGroupCandidatesMessage(groups))
				return
			}
		case classHuman:
			handleAllRouteGroupsList(w)
			return
		}
	}
	g, err := routeGroup(groupName, groupID)
	if err != nil {
		writeRouteError(w, http.StatusBadRequest, "route_group", err.Error())
		return
	}
	if classify(peerFromContext(r.Context())) != classHuman {
		// Namespace helpers authenticate with a launch credential rather
		// than harness ancestry. Membership still gates every read.
		if _, _, ok := requireRouteMembership(w, r, g); !ok {
			return
		}
	}
	routes, err := db.ListAgentRoutes(g.ID)
	if err != nil {
		writeRouteError(w, http.StatusInternalServerError, "route_io", "route registry unavailable")
		return
	}
	out := make([]routeView, 0, len(routes))
	for _, route := range routes {
		out = append(out, routeViewFor(refreshRoutePublisher(route)))
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_version": routeAPIVersion, "group_id": g.ID, "group": g.Name, "group_generation": g.RouteGeneration, "routes": out})
}

func routeGroupCandidatesMessage(groups []*db.AgentGroup) string {
	names := make([]string, 0, len(groups))
	for _, group := range groups {
		if group == nil {
			continue
		}
		names = append(names, fmt.Sprintf("%s (#%d)", group.Name, group.ID))
	}
	return fmt.Sprintf("group selection is ambiguous; pass --group (candidates: %s)", strings.Join(names, ", "))
}

func handleAllRouteGroupsList(w http.ResponseWriter) {
	groups, err := db.ListAgentGroups()
	if err != nil {
		writeRouteError(w, http.StatusInternalServerError, "route_io", "route registry unavailable")
		return
	}
	outGroups := make([]map[string]any, 0, len(groups))
	for _, group := range groups {
		if group == nil {
			continue
		}
		routes, routesErr := db.ListAgentRoutes(group.ID)
		if routesErr != nil {
			writeRouteError(w, http.StatusInternalServerError, "route_io", "route registry unavailable")
			return
		}
		views := make([]routeView, 0, len(routes))
		for _, route := range routes {
			views = append(views, routeViewFor(refreshRoutePublisher(route)))
		}
		outGroups = append(outGroups, map[string]any{
			"group_id":         group.ID,
			"group":            group.Name,
			"group_generation": group.RouteGeneration,
			"routes":           views,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_version": routeAPIVersion, "groups": outGroups})
}

// handleRouteLeasesList is the launch-helper read surface. It is intentionally
// consumer-scoped: a helper can discover only its own leases, and group
// membership is checked before the durable rows are read.
func handleRouteLeasesList(w http.ResponseWriter, r *http.Request) {
	g, err := routeGroup(r.URL.Query().Get("group"), parseRouteGroupID(r.URL.Query().Get("group_id")))
	if err != nil {
		writeRouteError(w, http.StatusBadRequest, "route_group", err.Error())
		return
	}
	convID, agentID, ok := requireRouteMembership(w, r, g)
	if !ok {
		return
	}
	leases, err := db.ListAgentRouteLeases(g.ID, agentID, convID)
	if err != nil {
		writeRouteError(w, http.StatusInternalServerError, "route_io", "route lease registry unavailable")
		return
	}
	out := make([]routeLeaseView, 0, len(leases))
	for _, lease := range leases {
		out = append(out, routeLeaseViewFor(lease))
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_version": routeAPIVersion, "group_id": g.ID, "group": g.Name, "group_generation": g.RouteGeneration, "leases": out})
}

type routeEndpointStatusRequest struct {
	State    string `json:"state"`
	Endpoint string `json:"endpoint,omitempty"`
	Error    string `json:"error,omitempty"`
}

// handleRouteLeaseEndpointStatus is the narrow write-back seam for a sibling
// namespace helper. The helper's launch capability may report only its own
// consumer lease; all route and generation authority remains in agentd.
func handleRouteLeaseEndpointStatus(w http.ResponseWriter, r *http.Request) {
	capability, present, valid := routeHelperCredentialForRequest(r)
	if !present || !valid {
		writeRouteError(w, http.StatusUnauthorized, "route_helper_auth", "route helper credential is missing, stale, or invalid")
		return
	}
	lease, err := db.GetAgentRouteLease(r.PathValue("lease"))
	if errors.Is(err, sql.ErrNoRows) || lease == nil {
		writeRouteError(w, http.StatusNotFound, "route_lease_not_found", "no such route lease")
		return
	}
	if lease.ConsumerAgentID != capability.agentID || lease.ConsumerConvID != capability.convID {
		writeRouteError(w, http.StatusForbidden, "route_identity", "route helper does not own this lease")
		return
	}
	if lease.ConsumerLaunchGeneration != capability.launchGeneration {
		writeRouteError(w, http.StatusForbidden, "route_generation_stale", "route helper launch generation does not match this lease")
		return
	}
	if lease.State != db.RouteLeaseOpen {
		writeRouteError(w, http.StatusConflict, "route_endpoint_closed", "route lease is no longer open")
		return
	}
	var body routeEndpointStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeRouteError(w, http.StatusBadRequest, "route_invalid_argument", "endpoint status must be a JSON object")
		return
	}
	state := strings.ToLower(strings.TrimSpace(body.State))
	switch state {
	case "ready":
		endpoint := strings.TrimSpace(body.Endpoint)
		_, endpointErr := validateRouteConsumerEndpoint(endpoint)
		if endpointErr != nil {
			writeRouteError(w, http.StatusBadRequest, "route_endpoint_invalid", endpointErr.Error())
			return
		}
		if !setRouteConsumerEndpointReady(lease.ID, endpoint) {
			writeRouteError(w, http.StatusConflict, "route_endpoint_terminal", "route lease endpoint has already reached a terminal state")
			return
		}
	case "pending":
		if strings.TrimSpace(body.Endpoint) != "" || strings.TrimSpace(body.Error) != "" {
			writeRouteError(w, http.StatusBadRequest, "route_invalid_argument", "pending endpoint status cannot include endpoint or error")
			return
		}
		setRouteConsumerEndpointPending(lease.ID)
	case "refused":
		detail := strings.TrimSpace(body.Error)
		if detail == "" || len(detail) > 256 || !utf8.ValidString(detail) || strings.IndexFunc(detail, unicode.IsControl) >= 0 {
			writeRouteError(w, http.StatusBadRequest, "route_invalid_argument", "refused endpoint status requires a 1–256 byte printable error")
			return
		}
		if err := db.CloseAgentRouteLease(lease.ID, capability.agentID, capability.convID); err != nil {
			writeRouteError(w, http.StatusConflict, "route_transition", "could not close refused route lease")
			return
		}
		setRouteConsumerEndpointRefused(lease.ID, detail)
	default:
		writeRouteError(w, http.StatusBadRequest, "route_invalid_argument", "endpoint status must be ready, pending, or refused")
		return
	}
	updated, _ := db.GetAgentRouteLease(lease.ID)
	writeJSON(w, http.StatusOK, routeLeaseViewFor(updated))
}

func parseRouteGroupID(raw string) int64 {
	id, _ := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	return id
}

func handleRoutePublish(w http.ResponseWriter, r *http.Request) {
	var body routePublishRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeRouteError(w, http.StatusBadRequest, "route_invalid_argument", err.Error())
		return
	}
	var g *db.AgentGroup
	var convID, agentID string
	var ok bool
	var err error
	if body.Host {
		if body.Group != "" || body.GroupID != 0 || body.GroupGeneration != nil {
			writeRouteError(w, 400, "route_group", "host and group are mutually exclusive")
			return
		}
		convID, agentID, ok = routeCallerAgent(w, r)
		if !ok {
			return
		}
		if !hostPublishAllowed(convID) {
			writeRouteError(w, 403, "route_permission", "host publication requires a live routes.publish-host grant; one-shot approvals cannot create persistent publications")
			return
		}
		if _, ok = requirePermission(w, r, PermRoutesPublishHost); !ok {
			return
		}
	} else {
		g, err = routeGroup(body.Group, body.GroupID)
		if err != nil {
			writeRouteError(w, 400, "route_group", err.Error())
			return
		}
		convID, agentID, ok = requireRouteCapability(w, r, g, PermRoutesPublish)
		if !ok {
			return
		}
	}
	launchGeneration, err := routeLaunchGeneration(convID, body.LaunchGeneration)
	if err != nil {
		if errors.Is(err, errRouteStaleLaunchGeneration) {
			writeRouteError(w, http.StatusConflict, "route_generation_stale", err.Error())
			return
		}
		writeRouteError(w, http.StatusInternalServerError, "route_authority", "could not resolve launch generation")
		return
	}
	transport := strings.TrimSpace(body.Transport)
	if transport == "" {
		transport = "tcp"
	}
	if transport != "tcp" {
		writeRouteError(w, http.StatusBadRequest, "route_invalid_transport", "only tcp routes are in the M1 contract")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 128 || !utf8.ValidString(name) || strings.ContainsRune(name, '/') || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		writeRouteError(w, http.StatusBadRequest, "route_invalid_name", "route name must be 1–128 bytes without slash or control characters")
		return
	}
	if strings.TrimSpace(body.Target) == "" {
		writeRouteError(w, http.StatusBadRequest, "route_invalid_target", "target is required")
		return
	}
	if err := validateLinuxRoutePublishTarget(strings.TrimSpace(body.Target)); err != nil {
		writeRouteError(w, http.StatusBadRequest, "route_target_not_local", err.Error())
		return
	}
	var route *db.AgentRoute
	if body.Host {
		if !hostPublishAllowed(convID) {
			writeRouteError(w, 403, "route_permission", "host publication requires a live routes.publish-host grant")
			return
		}
		if err := validateHostPublishLaunch(agentID, convID, launchGeneration); err != nil {
			writeRouteError(w, 409, "route_launch", err.Error())
			return
		}
		route, err = db.CreateHostAgentRoute(agentID, convID, launchGeneration, name, transport, strings.TrimSpace(body.Target))
	} else {
		route, err = db.CreateAgentRoute(g.ID, agentID, convID, launchGeneration, routeGeneration(g, body.GroupGeneration), name, transport, strings.TrimSpace(body.Target))
	}
	if err != nil {
		writeRouteError(w, http.StatusConflict, "route_conflict", err.Error())
		return
	}
	// The adapter lifetime is the durable route/lease lifecycle, not the
	// short-lived HTTP request context that created it.
	if _, err := routeAdapterPublish(context.Background(), route); err != nil {
		_ = db.WithdrawAgentRoute(route.ID, agentID, convID, "Darwin route adapter activation failed")
		writeRouteError(w, http.StatusConflict, "route_adapter", err.Error())
		return
	}
	broadcastFederationCatalogs()
	writeJSON(w, http.StatusCreated, routeViewFor(route))
}

func handleRouteByID(w http.ResponseWriter, r *http.Request) {
	routeID := r.PathValue("route")
	route, err := db.GetAgentRoute(routeID)
	if errors.Is(err, sql.ErrNoRows) || route == nil {
		writeRouteError(w, http.StatusNotFound, "route_not_found", "no such route")
		return
	}
	route = refreshRoutePublisher(route)
	if route.HostOnly {
		handleHostOnlyRoute(w, r, route)
		return
	}
	g, err := db.GetAgentGroupByID(route.GroupID)
	if err != nil || g == nil {
		writeRouteError(w, http.StatusNotFound, "route_group", "route target group no longer exists")
		return
	}
	switch r.Method {
	case http.MethodGet:
		if classify(peerFromContext(r.Context())) != classHuman {
			_, agentID, ok := requireRouteMembership(w, r, g)
			if !ok {
				return
			}
			if m, _ := db.GetFederationRouteMirror(route.ID); m != nil && route.PublisherAgentID != agentID {
				writeRouteError(w, http.StatusNotFound, "route_not_found", "no such route")
				return
			}
		}
		writeJSON(w, http.StatusOK, routeViewFor(route))
	case http.MethodDelete:
		convID, agentID, ok := requireRouteCapability(w, r, g, PermRoutesPublish)
		if !ok {
			return
		}
		if route.PublisherAgentID != agentID {
			writeRouteError(w, http.StatusForbidden, "route_not_owner", "only the publisher may withdraw this route")
			return
		}
		if err := db.WithdrawAgentRoute(route.ID, agentID, convID, "publisher requested withdrawal"); err != nil {
			writeRouteError(w, http.StatusConflict, "route_transition", err.Error())
			return
		}
		closeHostRoutesOf(route.ID, "publisher requested withdrawal")
		routeAdapterCloseRoute(route.ID)
		broadcastFederationCatalogs()
		writeJSON(w, http.StatusOK, routeViewFor(refreshRoutePublisher(mustRoute(route.ID))))
	case http.MethodPost:
		handleRouteAction(w, r, route, g)
	default:
		writeRouteError(w, http.StatusMethodNotAllowed, "method", "GET, POST, or DELETE required")
	}
}

func mustRoute(routeID string) *db.AgentRoute {
	route, _ := db.GetAgentRoute(routeID)
	return route
}

func handleRouteAction(w http.ResponseWriter, r *http.Request, route *db.AgentRoute, g *db.AgentGroup) {
	action := strings.Trim(strings.TrimSpace(r.PathValue("action")), "/")
	switch action {
	case "open", "consume":
		var body routeOpenRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeRouteError(w, http.StatusBadRequest, "route_invalid_argument", err.Error())
			return
		}
		if body.RouteID != "" && body.RouteID != route.ID {
			writeRouteError(w, http.StatusBadRequest, "route_invalid_argument", "route_id does not match path")
			return
		}
		if body.Group == "" && body.GroupID == 0 {
			writeRouteError(w, http.StatusBadRequest, "route_group", "explicit group selection is required")
			return
		}
		if body.Group != "" || body.GroupID != 0 {
			selected, err := routeGroup(body.Group, body.GroupID)
			if err != nil || selected.ID != g.ID {
				writeRouteError(w, http.StatusForbidden, "route_group", "explicit group selection does not match route group")
				return
			}
		}
		convID, agentID, ok := requireRouteConsumeCapability(w, r, g)
		if !ok {
			return
		}
		if body.GroupGeneration == nil {
			body.GroupGeneration = &g.RouteGeneration
		}
		// A federation mirror is private to the agent that opened it.
		if m, _ := db.GetFederationRouteMirror(route.ID); m != nil && route.PublisherAgentID != agentID {
			writeRouteError(w, http.StatusNotFound, "route_not_found", "no such route")
			return
		}
		launchGeneration, err := routeLaunchGeneration(convID, body.LaunchGeneration)
		if err != nil {
			if errors.Is(err, errRouteStaleLaunchGeneration) {
				writeRouteError(w, http.StatusConflict, "route_generation_stale", err.Error())
				return
			}
			writeRouteError(w, http.StatusInternalServerError, "route_authority", "could not resolve launch generation")
			return
		}
		lease, err := db.OpenAgentRouteLease(route.ID, agentID, convID, launchGeneration, *body.GroupGeneration)
		if err != nil {
			writeRouteError(w, http.StatusConflict, "route_open_refused", err.Error())
			return
		}
		endpoint, enabled, err := routeAdapterOpen(context.Background(), route, lease)
		if err != nil {
			_ = db.CloseAgentRouteLease(lease.ID, agentID, convID)
			writeRouteError(w, http.StatusConflict, "route_adapter", err.Error())
			return
		}
		if enabled && strings.TrimSpace(endpoint) != "" {
			// Darwin may have a usable listener before the sibling helper's
			// asynchronous status callback. Publish it through the same monotonic
			// state machine so subsequent lease reads agree with this response.
			_ = setRouteConsumerEndpointReady(lease.ID, endpoint)
		}
		view := routeLeaseViewFor(lease)
		writeJSON(w, http.StatusCreated, view)
	case "withdraw":
		convID, agentID, ok := requireRouteCapability(w, r, g, PermRoutesPublish)
		if !ok {
			return
		}
		if route.PublisherAgentID != agentID {
			writeRouteError(w, http.StatusForbidden, "route_not_owner", "only the publisher may withdraw this route")
			return
		}
		if err := db.WithdrawAgentRoute(route.ID, agentID, convID, "publisher requested withdrawal"); err != nil {
			writeRouteError(w, http.StatusConflict, "route_transition", err.Error())
			return
		}
		closeHostRoutesOf(route.ID, "publisher requested withdrawal")
		routeAdapterCloseRoute(route.ID)
		broadcastFederationCatalogs()
		writeJSON(w, http.StatusOK, routeViewFor(mustRoute(route.ID)))
	default:
		writeRouteError(w, http.StatusNotFound, "route_action", "unknown route action")
	}
}

func handleRouteOpenCollection(w http.ResponseWriter, r *http.Request) {
	var body routeOpenRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.RouteID) == "" {
		writeRouteError(w, http.StatusBadRequest, "route_invalid_argument", "route_id and group are required")
		return
	}
	if strings.TrimSpace(body.Group) == "" && body.GroupID == 0 {
		writeRouteError(w, http.StatusBadRequest, "route_group", "explicit group selection is required")
		return
	}
	route, err := db.GetAgentRoute(body.RouteID)
	if err != nil || route == nil {
		writeRouteError(w, http.StatusNotFound, "route_not_found", "no such route")
		return
	}
	// Reuse the path-shaped handler so both API spellings have identical
	// authorization and generation behavior.
	cloned := r.Clone(r.Context())
	cloned.SetPathValue("route", route.ID)
	cloned.SetPathValue("action", "open")
	payload, _ := json.Marshal(body)
	cloned.Body = io.NopCloser(bytes.NewReader(payload))
	handleRouteByID(w, cloned)
}

func handleRouteLeaseClose(w http.ResponseWriter, r *http.Request) {
	leaseID := r.PathValue("lease")
	lease, err := db.GetAgentRouteLease(leaseID)
	if errors.Is(err, sql.ErrNoRows) || lease == nil {
		writeRouteError(w, http.StatusNotFound, "route_lease_not_found", "no such route lease")
		return
	}
	route, err := db.GetAgentRoute(lease.RouteID)
	if err != nil || route == nil {
		writeRouteError(w, http.StatusNotFound, "route_not_found", "lease route no longer exists")
		return
	}
	g, err := db.GetAgentGroupByID(route.GroupID)
	if err != nil || g == nil {
		writeRouteError(w, http.StatusNotFound, "route_group", "route target group no longer exists")
		return
	}
	convID, agentID, ok := requireRouteConsumeCapability(w, r, g)
	if !ok {
		return
	}
	if lease.ConsumerAgentID != agentID {
		writeRouteError(w, http.StatusForbidden, "route_not_owner", "only the lease owner may close this lease")
		return
	}
	if lease.State != db.RouteLeaseOpen {
		writeJSON(w, http.StatusOK, routeLeaseViewFor(lease))
		return
	}
	if err := db.CloseAgentRouteLease(lease.ID, agentID, convID); err != nil {
		writeRouteError(w, http.StatusConflict, "route_transition", err.Error())
		return
	}
	setRouteConsumerEndpointClosed(lease.ID)
	routeAdapterCloseLease(lease.ID)
	updated, _ := db.GetAgentRouteLease(lease.ID)
	writeJSON(w, http.StatusOK, routeLeaseViewFor(updated))
}
