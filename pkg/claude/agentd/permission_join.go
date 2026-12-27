package agentd

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// What an agent gives by a membership, a clone, or the owners of a group that it makes. The
// rule is that of permission_hand_out.go: it gives others what it has itself.

// groupGrants is what every member of g has by it.
func groupGrants(g *db.AgentGroup) ([]conferredGrant, error) {
	rows, err := db.ListAgentGroupPermissionRows(g.ID)
	if err != nil {
		return nil, err
	}
	out := make([]conferredGrant, 0, len(rows))
	for _, row := range rows {
		out = append(out, conferredGrant{Slug: row.Slug, Scope: row.ScopeJSON})
	}
	return out, nil
}

// sayJoin is what an agent gets as a member of g.
func sayJoin(g *db.AgentGroup, grants []conferredGrant) string {
	return "By the group " + g.Name + ", as long as it is a member:\n" + sayGrants(grants)
}

// mayJoin lets an agent put itself into g when it has already what g gives its members, or the
// operator approves. Whoever else may add members decides who is one: what members have was
// decided with the group's grants. A linked node acts under its own grants, not as the agent.
func mayJoin(w http.ResponseWriter, r *http.Request, caller, convID string, g *db.AgentGroup) bool {
	if caller == "" || peerActionFromRequest(r) != nil || peerGrantFromRequest(r) != nil || !targetIsCaller(caller, &resolvedTarget{Key: convID, AgentID: peerAgentID(convID)}) {
		return true
	}
	member, err := db.FindMemberInGroup(g.ID, convID)
	if err == nil && member != nil {
		return true
	}
	var grants []conferredGrant
	if err == nil {
		grants, err = groupGrants(g)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return false
	}
	refusal := checkGrantAttenuation(caller, grantConferee{agentID: peerAgentID(convID)}, grants)
	if refusal == nil {
		return true
	}
	if !askToHandOut(w, r, caller, PermPermissionsGrant, &spawnFailure{http.StatusForbidden, "scope_not_attenuated",
		"the group gives its members more than you have: " + refusal.Error()}, sayJoin(g, grants)) {
		return false
	}
	// The popup can have been open for minutes.
	now, err := db.GetAgentGroupByID(g.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return false
	}
	is, err := []conferredGrant(nil), error(nil)
	if now != nil {
		is, err = groupGrants(now)
	}
	if now == nil || err != nil || sayJoin(now, is) != sayJoin(g, grants) {
		writeError(w, http.StatusConflict, "changed", "the group was changed before this was approved; nothing was done, ask again")
		return false
	}
	return requireGroupActive(w, now)
}

// checkNewGroupOwners says whether caller can make somebody an owner of a group that it makes
// by the same request, called name, with ownerScopes. Whoever creates a group owns it, so who
// may create one can share that.
func checkNewGroupOwners(r *http.Request, caller, name, ownerScopes string) error {
	if checkGrantAttenuation(caller, grantConferee{}, []conferredGrant{{Slug: PermGroupsCreate}}) == nil {
		return checkCoOwnership(caller)
	}
	may, err := spawnerGrantCoversGroup(r, caller, PermGroupsOwnersManage, name)
	if err != nil {
		return err
	}
	if !may {
		return notHeldError(PermGroupsOwnersManage)
	}
	return checkOwnership(caller, birthConferee, &db.AgentGroup{Name: name, OwnerScopesJSON: ownerScopes})
}

// clonedRights is what a clone of an agent gets that is the agent's own.
type clonedRights struct {
	who   string
	perms []db.AgentPermission
	owns  []*db.AgentGroup
	joins []string // the groups that it is a member of, for the popup
}

func (c clonedRights) grants() []conferredGrant {
	var out []conferredGrant
	for _, perm := range c.perms {
		if perm.Effect == db.PermEffectGrant {
			out = append(out, conferredGrant{Slug: perm.Slug, Scope: perm.ScopeJSON})
		}
	}
	return out
}

func (c clonedRights) check(caller string) error {
	if err := checkGrantAttenuation(caller, grantConferee{}, c.grants()); err != nil {
		return err
	}
	for _, g := range c.owns {
		if err := checkOwnership(caller, grantConferee{}, g); err != nil {
			return err
		}
	}
	return nil
}

func (c clonedRights) String() string {
	overrides := make(map[string]db.PermissionOverride, len(c.perms))
	for _, perm := range c.perms {
		overrides[perm.Slug] = db.PermissionOverride{Effect: perm.Effect, Scope: perm.ScopeJSON}
	}
	says := sayBirth(c.who, false, overrides)
	if len(c.owns) > 0 && len(overrides) == 0 {
		says = c.who
	}
	for _, g := range c.owns {
		says += "\n  - owner of the group " + g.Name + ", for good"
	}
	if len(c.joins) > 0 {
		says += "\n  - member of " + strings.Join(c.joins, ", ") + ", with what members have there"
	}
	return says
}

// clonedGroup is what cloning a group gives: each member's clone what is the member's own, the
// members what the group gives them, and the owners the new group.
type clonedGroup struct {
	name    string // of the new group
	src     *db.AgentGroup
	grants  []conferredGrant
	owners  []string // conversations that own the new group
	members []clonedRights
}

func (c clonedGroup) check(r *http.Request, caller string) error {
	if err := checkGrantAttenuation(caller, grantConferee{}, c.grants); err != nil {
		return err
	}
	if len(c.owners) > 0 {
		owns, err := db.IsAgentGroupOwner(c.src.ID, caller)
		if err != nil {
			return err
		}
		if owns {
			// The owners of a group own its copy, and caller is one of them.
			err = checkCoOwnership(caller)
		} else {
			err = checkNewGroupOwners(r, caller, c.name, c.src.OwnerScopesJSON)
		}
		if err != nil {
			return err
		}
	}
	for _, m := range c.members {
		if err := m.check(caller); err != nil {
			return fmt.Errorf("%s: %w", m.who, err)
		}
	}
	return nil
}

func (c clonedGroup) String() string {
	lines := []string{"A new group " + c.name + ", a clone of " + c.src.Name}
	if len(c.grants) > 0 {
		lines = append(lines, "For every member of it, now and later:", sayGrants(c.grants))
	}
	for _, conv := range c.owners {
		lines = append(lines, "Owner of it: agent "+sayAgent(peerAgentID(conv), convDisplayTitle(conv)))
	}
	for _, m := range c.members {
		lines = append(lines, m.String())
	}
	return strings.Join(lines, "\n")
}

// mayCloneGroup lets an agent clone a group when it has what that gives, or the operator
// approves. perms is what each member's clone gets then; nil for the operator, who is not
// held to it.
func mayCloneGroup(w http.ResponseWriter, r *http.Request, caller, name string, src *db.AgentGroup,
	members []*db.AgentGroupMember, owners []*db.AgentGroupOwner) (perms map[string][]db.AgentPermission, ok bool) {
	if caller == "" {
		return nil, true
	}
	read := func() (clonedGroup, error) {
		c := clonedGroup{name: name, src: src}
		var err error
		if c.grants, err = groupGrants(src); err != nil {
			return c, err
		}
		for _, o := range owners {
			c.owners = append(c.owners, o.ConvID)
		}
		perms = map[string][]db.AgentPermission{}
		for _, m := range members {
			rights, err := cloneOf(m.ConvID, nil)
			if err != nil {
				return c, err
			}
			perms[m.ConvID] = rights.perms
			if !targetIsCaller(caller, &resolvedTarget{Key: m.ConvID, AgentID: peerAgentID(m.ConvID)}) && len(rights.grants()) > 0 {
				c.members = append(c.members, rights)
			}
		}
		return c, nil
	}
	c, err := read()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return nil, false
	}
	refusal := c.check(r, caller)
	if refusal == nil {
		return perms, true
	}
	if !askToHandOut(w, r, caller, PermPermissionsGrant,
		&spawnFailure{http.StatusForbidden, "scope_not_attenuated", refusal.Error()}, c.String()) {
		return nil, false
	}
	// The popup can have been open for minutes.
	now, err := read()
	if err != nil || now.String() != c.String() {
		writeError(w, http.StatusConflict, "changed", "what the group gives was changed before this was approved; nothing was cloned, ask again")
		return nil, false
	}
	return perms, true
}

// cloneOf is what a clone of convID gets that is the agent's own. owns are the groups that it
// comes to own as well.
func cloneOf(convID string, owns []*db.AgentGroup) (clonedRights, error) {
	c := clonedRights{who: "A clone of agent " + sayAgent(peerAgentID(convID), convDisplayTitle(convID))}
	perms, err := db.ListAgentPermissionOverrideRowsForConv(convID)
	if err != nil {
		return c, err
	}
	c.perms, c.owns = perms, owns
	return c, nil
}
