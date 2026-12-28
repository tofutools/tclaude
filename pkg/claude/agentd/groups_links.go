package agentd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// handleLinksAll is GET /v1/links — every link in the system, with
// group names resolved. Read-only and open to anyone (matches
// /v1/groups). Useful for the dashboard's graph view and the human-
// facing `tclaude agent groups links` overview verb.
func handleLinksAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	links, err := db.ListAllAgentGroupLinks()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	names := loadGroupNames()
	out := make([]linkJSON, 0, len(links))
	for _, l := range links {
		out = append(out, toLinkJSON(l, names))
	}
	out = append(out, remoteLinkJSON(0, "", names)...)
	writeJSON(w, http.StatusOK, out)
}

// canMessageResp is the wire form of GET /v1/can-message?from=&to=.
type canMessageResp struct {
	Allowed  bool   `json:"allowed"`
	Reason   string `json:"reason,omitempty"`
	ViaGroup string `json:"via_group,omitempty"`
	LinkID   any    `json:"link_id,omitempty"`
	Message  string `json:"message,omitempty"`
}

// handleCanMessage is GET /v1/can-message?to=<conv>[&from=<conv>] — a
// debug probe for the "why can I message X?" CLI verb. `from` defaults
// to the caller's conv-id; a human can pass an explicit `from`. Always
// open: the answer is derivable by trial-and-error against the send
// endpoint anyway, and exposing it cleanly helps agents self-diagnose
// routing issues without spamming `tclaude agent message`.
func handleCanMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	toSel := strings.TrimSpace(r.URL.Query().Get("to"))
	if toSel == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "to is required")
		return
	}
	fromSel := strings.TrimSpace(r.URL.Query().Get("from"))
	if fromSel == "" {
		p := peerFromContext(r.Context())
		fromSel = p.ConvID
	}
	if fromSel == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg",
			"from is required when caller has no conv-id (human path)")
		return
	}

	fromRes, _, err := agentwire.ResolveSelector(fromSel)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found",
			fmt.Sprintf("from: %s", err.Error()))
		return
	}
	if handleCanMessageFederated(w, r, fromRes.ConvID, toSel) {
		return
	}
	toRes, _, err := agentwire.ResolveSelector(toSel)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found",
			fmt.Sprintf("to: %s", err.Error()))
		return
	}

	if fromRes.ConvID == toRes.ConvID {
		writeJSON(w, http.StatusOK, canMessageResp{
			Allowed: false, Message: "cannot message self",
		})
		return
	}

	via, reason, err := db.CanSenderReachTarget(fromRes.ConvID, toRes.ConvID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if via == nil {
		writeJSON(w, http.StatusOK, canMessageResp{
			Allowed: false,
			Message: "no shared group, no owner-of relation, and no inter-group link reaches this target",
		})
		return
	}
	resp := canMessageResp{
		Allowed:  true,
		ViaGroup: via.Name,
	}
	// Reason is "shared-group" | "owner-of-group" | "via-link:<id>".
	if strings.HasPrefix(reason, "via-link:") {
		resp.Reason = "via-link"
		if id, perr := strconv.ParseInt(strings.TrimPrefix(reason, "via-link:"), 10, 64); perr == nil {
			resp.LinkID = id
		}
	} else {
		resp.Reason = reason
	}
	writeJSON(w, http.StatusOK, resp)
}

// linkJSON is the wire form of an agent_group_links row. group names
// are denormalised onto the response so the CLI / dashboard don't
// need to do a second hop to translate ids → names.
type linkJSON struct {
	Peer        string `json:"peer,omitempty"`
	Direction   string `json:"direction,omitempty"`
	LocalState  string `json:"local_state,omitempty"`
	RemoteState string `json:"remote_state,omitempty"`
	// MemberVisibility is a cross-node link's half of member visibility on
	// this node (absent for a local link).
	MemberVisibility *bool `json:"member_visibility,omitempty"`
	// Messaging is a cross-node link's half of messaging on this node.
	Messaging *bool  `json:"messaging,omitempty"`
	ID        any    `json:"id"`
	From      string `json:"from"`
	To        string `json:"to"`
	Mode      string `json:"mode"`
	CreatedAt string `json:"created_at"`
	// ByAgent is the stable agent_id of the creator (the actor); ByConv is
	// the conv-id snapshot kept for forensics. ByAgent is "" for a
	// human/un-enrolled creator (then only ByConv is meaningful).
	ByAgent string `json:"by_agent,omitempty"`
	ByConv  string `json:"by_conv,omitempty"`
	// Channels: the link also opens the open chat channels of To. Absent while the chat is
	// off; of a cross-node link it is this node's half (remoteLinkChannelsShown).
	Channels *bool `json:"channels,omitempty"`
	// Rests: why a cross-node link carries nothing now though it is active (linkRests).
	Rests string `json:"rests,omitempty"`
}

// toLinkJSON renders a link row for the wire. `names` is a preloaded
// group-id→name map (see loadGroupNames) so a list of N links does
// 1 DB roundtrip total instead of 2N. Empty string is rendered when
// the referenced group is missing (deleted between fetch and resolve
// — shouldn't happen under FK CASCADE but the wire form stays valid
// either way).
func toLinkJSON(l *db.AgentGroupLink, names map[int64]string) linkJSON {
	return linkJSON{
		ID:        l.ID,
		From:      names[l.FromGroupID],
		To:        names[l.ToGroupID],
		Mode:      l.Mode,
		CreatedAt: l.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		ByAgent:   l.ByAgent,
		ByConv:    l.ByConv,
		Channels:  linkChannelsShown(l),
	}
}

// loadGroupNames returns id→name for every group. Used by the link
// list handlers to resolve from/to references without per-row lookups.
// Errors are swallowed so a transient DB hiccup just shows the names
// as empty strings rather than blocking the whole response.
func loadGroupNames() map[int64]string {
	groups, err := db.ListAgentGroups()
	if err != nil {
		return map[int64]string{}
	}
	out := make(map[int64]string, len(groups))
	for _, g := range groups {
		out[g.ID] = g.Name
	}
	return out
}

// handleGroupLinks dispatches GET / POST / PATCH / DELETE under
// /v1/groups/{name}/links[/{id}].
func handleGroupLinks(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, rest []string) {
	switch r.Method {
	case http.MethodGet:
		handleGroupLinksList(w, r, g)
	case http.MethodPost:
		handleGroupLinksAdd(w, r, g)
	case http.MethodPatch:
		if len(rest) < 1 || rest[0] == "" {
			writeError(w, http.StatusBadRequest, "invalid_arg", "missing link id")
			return
		}
		handleGroupLinksUpdate(w, r, g, rest[0])
	case http.MethodDelete:
		if len(rest) < 1 || rest[0] == "" {
			writeError(w, http.StatusBadRequest, "invalid_arg", "missing link id")
			return
		}
		handleGroupLinksRemove(w, r, g, rest[0])
	default:
		writeError(w, http.StatusMethodNotAllowed, "method", "GET, POST, PATCH, or DELETE")
	}
}

func handleGroupLinksList(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	dir := db.LinkDirection(strings.TrimSpace(r.URL.Query().Get("dir")))
	if dir == "" {
		dir = db.LinkBoth
	}
	switch dir {
	case db.LinkOut, db.LinkIn, db.LinkBoth:
	default:
		writeError(w, http.StatusBadRequest, "invalid_arg",
			"dir must be one of: out, in, both")
		return
	}
	out, err := groupLinksView(g, dir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// groupLinksView is a group's links in the given direction, local and to
// peers, as GET /v1/groups/{name}/links lists them.
func groupLinksView(g *db.AgentGroup, dir db.LinkDirection) ([]linkJSON, error) {
	links, err := db.ListAgentGroupLinks(g.ID, dir)
	if err != nil {
		return nil, err
	}
	names := loadGroupNames()
	out := make([]linkJSON, 0, len(links))
	for _, l := range links {
		out = append(out, toLinkJSON(l, names))
	}
	return append(out, remoteLinkJSON(g.ID, string(dir), names)...), nil
}

// linkAddBody is the POST payload. `to` accepts a group name or id-as-
// number. mode defaults to members->members if unset. bidir creates
// the reverse edge in the same call (failures on the reverse don't
// roll back the forward edge — the caller can retry).
type linkAddBody struct {
	ToPeer    string `json:"to_peer,omitempty"`
	ToGroupID string `json:"to_group_id,omitempty"`
	To        string `json:"to"`
	Mode      string `json:"mode,omitempty"`
	Bidir     bool   `json:"bidir,omitempty"`
	// MemberVisibility (cross-node links only; default true) lets the
	// linked groups' members see each other's member lists, this node's half
	// of it: see federation_link_visibility.go.
	MemberVisibility *bool `json:"member_visibility,omitempty"`
	// Messaging (cross-node links only; default true): this node's half of
	// messaging across the link. Off, the link authorizes no message in its
	// direction; explicit grants such as message.direct still apply.
	Messaging *bool `json:"messaging,omitempty"`
}

func handleGroupLinksAdd(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	var shown *db.AgentGroup // the TO group that the popup named
	r = withApprovalFacts(r, func(body []byte) string {
		var in linkAddBody
		if !decodeLikeHandler(body, &in) || in.ToPeer != "" {
			return ""
		}
		to, err := resolveGroupSelector(in.To)
		if err != nil {
			return ""
		}
		shown = to
		facts := groupLinkFacts(g.Name, to.Name, in.Mode, true)
		if in.Bidir {
			facts += " The other way too: " + groupLinkFacts(to.Name, g.Name, in.Mode, true)
		}
		return facts
	})
	caller, ok := requireGroupLinkAuthority(w, r, g, PermGroupsLinkAdd)
	if !ok {
		return
	}
	if !requireGroupActive(w, g) {
		return
	}
	var body linkAddBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	if body.ToPeer != "" {
		handleRemoteGroupLinkAdd(w, r, g, body)
		return
	}
	toGroup, err := resolveGroupSelector(body.To)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	mayTo, approved := linkAllowedFor(r, toGroup), operatorApprovedLink(r)
	if approved && (shown == nil || shown.ID != toGroup.ID) {
		writeError(w, http.StatusConflict, "changed", fmt.Sprintf("%s is not the group that the operator was shown; ask again", toGroup.Name))
		return
	}
	if mayTo && !approved && !spendLinkUse(w, r, toGroup) {
		return
	}
	out, fail := addGroupLink(g, toGroup, body, auditedCaller(caller, PermGroupsLinkAdd), mayTo, approved)
	if fail != nil {
		writeSpawnFailure(w, fail)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// operatorApprovedLink says, after the gate has let the request through, whether the operator
// approved it in the popup.
func operatorApprovedLink(r *http.Request) bool {
	p := peerFromContext(r.Context())
	return classify(p) == classAgent && hasHumanApprovalContinuation(r, PermGroupsLinkAdd, p.ConvID)
}

// groupLinkFacts tells the operator, in the popup that asks them, what the link does: that it
// opens chat channels is in no request.
func groupLinkFacts(from, to, mode string, channels bool) string {
	who := "All agents of " + from
	if strings.TrimSpace(mode) == db.LinkModeOwnersToMembers {
		who = "The owners of " + from
	}
	facts := who + " may message the members of " + to
	if channels {
		facts += ", and read and post in the open chat channels of " + to
		if !chatEnabled() {
			facts += " once the chat is on"
		}
	}
	return facts + "."
}

// spendLinkUse takes one use of a sudo grant with a limited number of them, when that is what
// linkAllowedFor found for the group and the request gets something by it.
func spendLinkUse(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) bool {
	p := peerFromContext(r.Context())
	if peerActionFromRequest(r) != nil || peerGrantFromRequest(r) != nil || classify(p) != classAgent {
		return true
	}
	return spendSudoUse(w, r, p.ConvID, PermGroupsLinkAdd, ActionContext{Group: g.Name, structuralGroup: g.Name})
}

// linkAllowedFor checks groups.link.add against one group on the agent
// socket, without writing a response. For TO it decides on the reverse edge
// of a bidir add, and on whether a link opens TO's chat channels: a refusal
// drops only that. The human operator may do
// anything; an agent needs the slug for TO; a peer action is
// asked the same question; anything else is refused.
func linkAllowedFor(r *http.Request, g *db.AgentGroup) bool {
	ctx := ActionContext{Group: g.Name, structuralGroup: g.Name}
	if a := peerActionFromRequest(r); a != nil {
		return a.allows(PermGroupsLinkAdd, "", ctx)
	}
	if peerGrantFromRequest(r) != nil {
		return false
	}
	p := peerFromContext(r.Context())
	switch classify(p) {
	case classHuman:
		return true
	case classAgent:
		allowed, _, err := permissionAllowsAction(r, p.ConvID, PermGroupsLinkAdd, ctx)
		return err == nil && allowed
	default:
		return false
	}
}

// groupLinkModeFailure refuses a mode db.ValidLinkMode does not know.
func groupLinkModeFailure(mode string) *spawnFailure {
	if db.ValidLinkMode(mode) {
		return nil
	}
	return &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_arg",
		Msg: fmt.Sprintf("unknown mode %q (supported: %s, %s)",
			mode, db.LinkModeMembersToMembers, db.LinkModeOwnersToMembers)}
}

// addGroupLink is the link-create policy shared by the socket
// (handleGroupLinksAdd) and the dashboard (dashboardAddLink): both groups
// must be active, the mode defaults to members->members, and bidir adds the
// reverse edge without rolling back the forward one when that fails. The
// caller has already authorised the request and resolved the TO group, and
// writes the failure in its own wire format.
//
// mayTo says whether the caller may also create TO → FROM. The
// request was authorised against FROM only, so an agent without groups.link.add
// on TO gets the forward edge and a reverse_error rather than an edge out of a
// group it cannot link from, unless the operator approved the request, which
// told them of both. In the same way the forward edge opens TO's chat channels
// only with mayTo, or when the operator approved it, and else carries
// messages only. The reverse edge opens FROM's, which the caller may.
func addGroupLink(from, to *db.AgentGroup, body linkAddBody, grantedBy string, mayTo, approved bool) (map[string]any, *spawnFailure) {
	if from.IsArchived() || to.IsArchived() {
		return nil, &spawnFailure{Status: http.StatusConflict, Kind: "archived", Msg: errGroupArchived.Error()}
	}
	mode := strings.TrimSpace(body.Mode)
	if mode == "" {
		mode = db.LinkModeMembersToMembers
	}
	if fail := groupLinkModeFailure(mode); fail != nil {
		return nil, fail
	}
	id, err := db.InsertAgentGroupLink(from.ID, to.ID, mode, grantedBy, mayTo || approved)
	if err != nil {
		if errors.Is(err, db.ErrLinkExists) {
			return nil, &spawnFailure{Status: http.StatusConflict, Kind: "exists", Msg: err.Error()}
		}
		return nil, &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_arg", Msg: err.Error()}
	}
	out := map[string]any{"id": id, "from": from.Name, "to": to.Name, "mode": mode}
	addLinkChannels(out, id, to.Name, mayTo || approved)
	if body.Bidir && !mayTo && !approved {
		out["reverse_error"] = fmt.Sprintf("permission denied: the reverse link %s → %s needs %s for group %s", to.Name, from.Name, PermGroupsLinkAdd, to.Name)
	} else if body.Bidir {
		revID, err := db.InsertAgentGroupLink(to.ID, from.ID, mode, grantedBy, true)
		switch {
		case err == nil:
			out["reverse_id"] = revID
		case errors.Is(err, db.ErrLinkExists):
			out["reverse_id"] = "already-exists"
		default:
			out["reverse_error"] = err.Error()
		}
	}
	return out, nil
}

// addLinkChannels says in the answer, while the chat is on, whether the link opens the chat
// channels of its TO group, and if not, how somebody can have it do so.
func addLinkChannels(out map[string]any, id int64, to string, channels bool) {
	if !chatEnabled() {
		return
	}
	out["channels"] = channels
	if !channels {
		out["channels_note"] = fmt.Sprintf("it carries messages only: opening the chat channels of %s takes %s for that group. The operator, or an agent that has it for %s, can open them: tclaude agent groups link set %s %d --channels on",
			to, PermGroupsLinkAdd, to, core.ChatShellArg(to), id)
	}
}

// linkChannelsShown is the link's Channels for a list, nil while the chat is off.
func linkChannelsShown(l *db.AgentGroupLink) *bool {
	if !chatEnabled() {
		return nil
	}
	return &l.Channels
}

// loadScopedGroupLink parses a link id from the URL and loads the link,
// refusing one that does not touch g (FROM or TO): an id is namespaced
// under the group the request is scoped to. Shared by the socket and
// dashboard update/remove handlers.
func loadScopedGroupLink(g *db.AgentGroup, idStr string) (*db.AgentGroupLink, *spawnFailure) {
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return nil, &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_arg", Msg: "link id must be integer"}
	}
	link, err := db.GetAgentGroupLinkByID(id)
	if err != nil {
		return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
	}
	if link == nil {
		return nil, &spawnFailure{Status: http.StatusNotFound, Kind: "not_found", Msg: fmt.Sprintf("no link %d", id)}
	}
	if link.FromGroupID != g.ID && link.ToGroupID != g.ID {
		return nil, &spawnFailure{Status: http.StatusNotFound, Kind: "not_found",
			Msg: fmt.Sprintf("link %d does not touch group %q", id, g.Name)}
	}
	return link, nil
}

// linkChange is the PATCH body of a local link: one of them.
type linkChange struct {
	Mode     string `json:"mode"`
	Channels *bool  `json:"channels"`
}

func readLinkChange(r *http.Request) (body linkChange, fail *spawnFailure) {
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return body, &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_arg", Msg: err.Error()}
	}
	if body.Channels != nil && strings.TrimSpace(body.Mode) != "" {
		return body, &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_arg", Msg: "change mode or channels, one at a time"}
	}
	return body, nil
}

// setGroupLinkChannels has the link open the chat channels of its TO group, or carry messages
// only. Shared by the socket and dashboard PATCH handlers, after the caller has authorised it.
func setGroupLinkChannels(link *db.AgentGroupLink, on bool) (map[string]any, *spawnFailure) {
	if err := db.ChangeAgentGroupLink(link, link.Mode, on); err != nil {
		return nil, linkChangeFailure(link, err)
	}
	return map[string]any{"id": link.ID, "channels": on, "changed": on != link.Channels}, nil
}

// linkChangeFailure says why ChangeAgentGroupLink did not change the link.
func linkChangeFailure(link *db.AgentGroupLink, err error) *spawnFailure {
	switch {
	case errors.Is(err, db.ErrLinkExists):
		return &spawnFailure{Status: http.StatusConflict, Kind: "exists", Msg: "another link with the same from/to/mode already exists"}
	case errors.Is(err, db.ErrLinkChanged):
		return &spawnFailure{Status: http.StatusConflict, Kind: "changed", Msg: fmt.Sprintf("link %d was changed or removed in the meantime; look at it and try again", link.ID)}
	}
	return &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
}

// updateGroupLinkMode changes link's mode. mayTo says whether the caller has a say in the TO
// group: without it, a link that is widened to all members carries messages only. A
// mode equal to the current one reports changed=false without touching the
// row. Shared by the socket and dashboard PATCH handlers, after the caller
// has authorised the change.
func updateGroupLinkMode(link *db.AgentGroupLink, mode string, mayTo bool) (map[string]any, *spawnFailure) {
	mode = strings.TrimSpace(mode)
	if fail := groupLinkModeFailure(mode); fail != nil {
		return nil, fail
	}
	if mode == link.Mode {
		return map[string]any{"id": link.ID, "mode": mode, "changed": false}, nil
	}
	closes := !mayTo && mode == db.LinkModeMembersToMembers
	if err := db.ChangeAgentGroupLink(link, mode, link.Channels && !closes); err != nil {
		return nil, linkChangeFailure(link, err)
	}
	out := map[string]any{"id": link.ID, "mode": mode, "changed": true}
	if closes && link.Channels {
		addLinkChannels(out, link.ID, loadGroupNames()[link.ToGroupID], false)
	}
	return out, nil
}

// removeGroupLink deletes link. Shared by the socket and dashboard DELETE
// handlers, after the caller has authorised the removal.
func removeGroupLink(link *db.AgentGroupLink) *spawnFailure {
	n, err := db.DeleteAgentGroupLink(link.ID)
	if err != nil {
		return &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
	}
	if n == 0 {
		return &spawnFailure{Status: http.StatusNotFound, Kind: "not_found", Msg: fmt.Sprintf("no link %d", link.ID)}
	}
	return nil
}

// handleGroupLinksUpdate changes the mode of an existing link, or whether it
// opens chat channels. From/to
// are immutable here — re-pointing an edge is logically delete + new,
// which the regular endpoints already cover. Auth reuses
// PermGroupsLinkAdd (editing terms is a recreate-shaped action); closing
// the channels takes no more than removing the link. 409 on collision with
// another existing row.
func handleGroupLinksUpdate(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, idStr string) {
	if strings.HasPrefix(idStr, "xlink_") {
		handleRemoteGroupLinkUpdate(w, r, g, idStr)
		return
	}
	link, fail := loadScopedGroupLink(g, idStr)
	if fail != nil {
		writeSpawnFailure(w, fail)
		return
	}
	// Read before the gates, which show it to the operator when they ask.
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	body, fail := readLinkChange(r)
	if fail != nil {
		writeSpawnFailure(w, fail)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	to, err := db.GetAgentGroupByID(link.ToGroupID)
	if err != nil || to == nil {
		writeError(w, http.StatusInternalServerError, "io", "the link's groups could not be read")
		return
	}
	names := loadGroupNames()
	r = withApprovalFacts(r, func([]byte) string {
		if body.Channels != nil && !*body.Channels {
			return "The link from " + names[link.FromGroupID] + " to " + to.Name + " closes the chat channels of " + to.Name + ", and carries messages only."
		}
		if body.Channels != nil {
			return groupLinkFacts(names[link.FromGroupID], to.Name, link.Mode, *body.Channels)
		}
		return groupLinkFacts(names[link.FromGroupID], to.Name, body.Mode, link.Channels)
	})
	mayTo := linkAllowedFor(r, to)
	var out map[string]any
	if body.Channels != nil {
		// Opening is for who has a say in TO, whichever side g is on. Closing takes
		// nothing from anybody else, so either side can: who may cut the group's links, too.
		if *body.Channels {
			if _, ok := requireGroupLinkAuthority(w, r, to, PermGroupsLinkAdd); !ok {
				return
			}
		} else if !mayTo && (link.FromGroupID != g.ID || !linkAllowedFor(r, g)) {
			if _, ok := requireGroupLinkAuthority(w, r, g, PermGroupsLinkRemove); !ok {
				return
			}
		}
		out, fail = setGroupLinkChannels(link, *body.Channels)
	} else {
		if _, ok := requireScopedLinkAuthority(w, r, g, link, PermGroupsLinkAdd); !ok {
			return
		}
		approved := operatorApprovedLink(r)
		if mayTo && !approved && link.Channels && strings.TrimSpace(body.Mode) == db.LinkModeMembersToMembers && link.Mode != db.LinkModeMembersToMembers &&
			!spendLinkUse(w, r, to) {
			return
		}
		out, fail = updateGroupLinkMode(link, body.Mode, mayTo || approved)
	}
	if fail != nil {
		writeSpawnFailure(w, fail)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func handleGroupLinksRemove(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, idStr string) {
	if strings.HasPrefix(idStr, "xlink_") {
		handleRemoteGroupLinkRemove(w, r, g, idStr)
		return
	}
	link, fail := loadScopedGroupLink(g, idStr)
	if fail != nil {
		writeSpawnFailure(w, fail)
		return
	}
	// Auth: owner-bypass-only-when-g-is-FROM. Owners of the TO side
	// must hold groups.link.remove — they can't unilaterally cut their
	// inbound channels.
	if _, ok := requireScopedLinkAuthority(w, r, g, link, PermGroupsLinkRemove); !ok {
		return
	}
	if fail := removeGroupLink(link); fail != nil {
		writeSpawnFailure(w, fail)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// requireGroupLinkAuthority gates link-create (POST) where g is the
// FROM side of the link by construction. Caller passes if:
//   - they are human (no claude ancestor), OR
//   - they hold the requested slug, possibly via the X-Tclaude-Ask-Human
//     popup escape hatch. Owning g gives groups.link.remove, and not
//     groups.link.add: an owner asks the operator for a link.
//
// See requireScopedLinkAuthority for the DELETE path, which has to look at
// the link's direction.
func requireGroupLinkAuthority(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, perm string) (string, bool) {
	return requireGroupPermission(w, r, perm, g)
}

// requireScopedLinkAuthority is the PATCH/DELETE variant: the link is
// already fetched, so we know whether g is the FROM or TO side. The
// owner-of-g bypass ONLY applies when g is the FROM side of the
// supplied link. Owners of the TO side must hold the slug — they can't
// unilaterally manage links that point INTO their group. The ActionContext
// names the group for explicit scoped grants, but names it as an ownership
// subject only on the FROM side.
func requireScopedLinkAuthority(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, link *db.AgentGroupLink, perm string) (string, bool) {
	ctx := ActionContext{Group: g.Name}
	if link != nil && link.FromGroupID == g.ID {
		ctx.structuralGroup = g.Name
	}
	return requirePermission(w, r, perm, ctx)
}

// resolveGroupSelector resolves `s` to an AgentGroup. Accepts a group
// name (exact match) or a numeric id. We avoid prefix matching here
// — group names are short and meant to be exact-typed; ambiguity in
// a permission-mutating endpoint would be surprising.
func resolveGroupSelector(s string) (*db.AgentGroup, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("group selector is empty")
	}
	if id, err := strconv.ParseInt(s, 10, 64); err == nil {
		g, err := db.GetAgentGroupByID(id)
		if err != nil {
			return nil, err
		}
		if g == nil {
			return nil, fmt.Errorf("no group with id %d", id)
		}
		return g, nil
	}
	g, err := db.GetAgentGroupByName(s)
	if err != nil {
		return nil, err
	}
	if g == nil {
		return nil, fmt.Errorf("no group named %q", s)
	}
	return g, nil
}
