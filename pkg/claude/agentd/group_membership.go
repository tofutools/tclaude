package agentd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Group membership and ownership policy shared by the daemon socket
// (handleGroupMembers* / handleGroupOwners* in group_member_handlers.go) and
// the dashboard (dashboardAddMember and friends in dashboard_edit.go). Each
// surface runs its own auth and its own pre-checks first, then calls one of
// these, and writes the returned failure in its own wire format: JSON
// {error, code} on the socket, plain text on the dashboard.

// groupActiveFailure refuses a write to an archived group: a sealed group
// rejects every mutation (see requireGroupActive).
func groupActiveFailure(g *db.AgentGroup) *spawnFailure {
	if g == nil || !g.IsArchived() {
		return nil
	}
	return &spawnFailure{Status: http.StatusConflict, Kind: "archived", Msg: errGroupArchived.Error()}
}

// resolveGroupMemberConv resolves a title / prefix / conv-id selector the
// way the CLI does. An unknown selector is not found.
func resolveGroupMemberConv(selector string) (string, *spawnFailure) {
	res, _, err := agentwire.ResolveSelector(selector)
	if err != nil {
		return "", &spawnFailure{Status: http.StatusNotFound, Kind: "not_found", Msg: err.Error()}
	}
	return res.ConvID, nil
}

// decodeGroupConvBody decodes a {conv, ...} body into dst and returns the
// trimmed conv selector, refusing an empty one.
func decodeGroupConvBody(r *http.Request, dst any, conv *string) *spawnFailure {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		return &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_arg", Msg: err.Error()}
	}
	*conv = strings.TrimSpace(*conv)
	if *conv == "" {
		return &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_arg", Msg: "conv is required"}
	}
	return nil
}

// addGroupMember decodes {conv, role?, descr?}, resolves conv and adds it to
// g. It returns the member's conv-id. may, when there is one, says whether that agent may be
// added, and writes the answer when not.
func addGroupMember(r *http.Request, g *db.AgentGroup, may func(convID string) bool) (string, *spawnFailure) {
	var body memberBody
	if fail := decodeGroupConvBody(r, &body, &body.Conv); fail != nil {
		return "", fail
	}
	convID, fail := resolveGroupMemberConv(body.Conv)
	if fail != nil {
		return "", fail
	}
	if fail := otherTargetFailure(r, &resolvedTarget{Key: convID, AgentID: peerAgentID(convID)}); fail != nil {
		return "", fail
	}
	if may != nil && !may(convID) {
		return "", core.ErrSpawnResponseWritten
	}
	if err := db.AddAgentGroupMember(&db.AgentGroupMember{
		GroupID: g.ID,
		ConvID:  convID,
		Role:    body.Role,
		Descr:   storedMemberDescr(g, body.Descr),
	}); err != nil {
		return "", &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
	}
	return convID, nil
}

// updateGroupMember patches role/descr on an existing member. Only fields
// present in the body are touched; a body with neither is refused. It
// returns the member's conv-id.
func updateGroupMember(r *http.Request, g *db.AgentGroup, selector string) (string, *spawnFailure) {
	var body struct {
		Role  *string `json:"role,omitempty"`
		Descr *string `json:"descr,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return "", &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_arg", Msg: err.Error()}
	}
	if body.Role == nil && body.Descr == nil {
		return "", &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_arg", Msg: "at least one of role/descr is required"}
	}
	convID, fail := resolveGroupMemberConv(selector)
	if fail != nil {
		return "", fail
	}
	if body.Descr != nil {
		*body.Descr = storedMemberDescr(g, *body.Descr)
	}
	n, err := db.UpdateAgentGroupMember(g.ID, convID, body.Role, body.Descr)
	if err != nil {
		return "", &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
	}
	if n == 0 {
		return "", &spawnFailure{Status: http.StatusNotFound, Kind: "not_found", Msg: "no such member in group"}
	}
	return convID, nil
}

// removeGroupMember resolves selector and removes it from g.
func removeGroupMember(g *db.AgentGroup, selector string) *spawnFailure {
	convID, fail := resolveGroupMemberConv(selector)
	if fail != nil {
		return fail
	}
	if err := db.RemoveAgentGroupMember(g.ID, convID); err != nil {
		return &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
	}
	return nil
}

// decodeGroupOwner decodes {conv} and resolves it.
func decodeGroupOwner(r *http.Request) (string, *spawnFailure) {
	var body ownerBody
	if fail := decodeGroupConvBody(r, &body, &body.Conv); fail != nil {
		return "", fail
	}
	return resolveGroupMemberConv(body.Conv)
}

// addGroupOwner grants convID ownership of g, recording grantedBy.
func addGroupOwner(g *db.AgentGroup, convID, grantedBy string) *spawnFailure {
	if err := db.AddAgentGroupOwner(g.ID, convID, grantedBy); err != nil {
		return &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
	}
	return nil
}

// removeGroupOwner resolves selector and revokes its ownership of g. A conv
// that was not an owner is not found.
func removeGroupOwner(g *db.AgentGroup, selector string) *spawnFailure {
	convID, fail := resolveGroupMemberConv(selector)
	if fail != nil {
		return fail
	}
	n, err := db.RemoveAgentGroupOwner(g.ID, convID)
	if err != nil {
		return &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
	}
	if n == 0 {
		return &spawnFailure{Status: http.StatusNotFound, Kind: "not_found",
			Msg: fmt.Sprintf("conv %s is not an owner of %q", convID, g.Name)}
	}
	return nil
}
