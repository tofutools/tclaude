package agentd

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// An agent gives others only the rights that it has itself, no wider
// (checkGrantAttenuation). This file has the ways of giving one that are not a grant by
// name: making somebody an owner, widening what owners have, the list that every agent has.

// ownershipGrants is what an owner of g can come to have by that, with ownerScopes as the
// group's owner scopes. With g == "" it is ownership of whichever group.
func ownershipGrants(g, ownerScopes string) ([]conferredGrant, error) {
	scopes, err := ownerScopesForEval(ownerScopes)
	if err != nil {
		return nil, fmt.Errorf("the group's owner scopes cannot be read: %w", err)
	}
	var out []conferredGrant
	for _, slug := range OwnerImpliedSlugs() {
		scope := scopes[slug]
		if g != "" && containsScopeDim(permissionScopeDimsForSlug(slug), ScopeDimGroup) {
			// Also when the scopes name another group, which gives nothing now: the
			// group can get that name.
			scope = clonePermissionScope(scope)
			scope[ScopeDimGroup] = []string{g}
		}
		raw := ""
		if len(scope) > 0 {
			b, err := json.Marshal(scope)
			if err != nil {
				return nil, err
			}
			raw = string(b)
		}
		out = append(out, conferredGrant{Slug: slug, Scope: raw})
	}
	return out, nil
}

// checkOwnership says whether granter has all that an owner of g has. nil g is whichever
// group.
func checkOwnership(granter string, conferee grantConferee, g *db.AgentGroup) error {
	if granter == "" {
		return nil
	}
	name, scopes := "", ""
	if g != nil {
		name, scopes = g.Name, g.OwnerScopesJSON
		owns, err := db.IsAgentGroupOwner(g.ID, granter)
		if err != nil {
			return err
		}
		if owns {
			return checkCoOwnership(granter)
		}
	}
	grants, err := ownershipGrants(name, scopes)
	if err != nil {
		return err
	}
	if err := checkGrantAttenuation(granter, conferee, grants); err != nil {
		return fmt.Errorf("an owner of the group gets more than you have: %w", err)
	}
	return nil
}

// checkCoOwnership is checkOwnership for an owner of the same group, who has what an owner
// has but for what it is denied itself.
func checkCoOwnership(granter string) error {
	src := loadPermSources(granter)
	cfg, _ := config.LoadShared()
	for _, slug := range OwnerImpliedSlugs() {
		v := resolveEffectivePermissionVerdictFrom(src, slug,
			cfg.HasDefaultPermission(slug), cfg.HasDefaultPermission(permissionUmbrellaFor(slug)))
		if v.standing().Resolution == permDeny {
			return fmt.Errorf("an owner of the group gets more than you have: permission %q, which you are denied", slug)
		}
	}
	return nil
}

// checkOwnerScopes says whether granter has what ownerScopes gives the owners of g that they
// do not have now.
func checkOwnerScopes(granter string, g *db.AgentGroup, ownerScopes string) ([]conferredGrant, error) {
	if granter == "" {
		return nil, nil
	}
	is, err := ownershipGrants(g.Name, ownerScopes)
	if err != nil {
		return nil, err
	}
	was, err := ownershipGrants(g.Name, g.OwnerScopesJSON)
	if err != nil {
		// What cannot be read gives nothing.
		was = nil
	}
	scopes, err := ownerScopesForEval(g.OwnerScopesJSON)
	now := scopesOfOtherNames(g.Name, scopes)
	will, _ := ownerScopesForEval(ownerScopes)
	was = slices.DeleteFunc(was, func(grant conferredGrant) bool {
		// One that names another group gives owners nothing now. Left as it is, it is no
		// addition; anything else in its place is.
		return err == nil && now[grant.Slug] && !reflect.DeepEqual(scopes[grant.Slug], will[grant.Slug])
	})
	added := addedGrants(was, is)
	return added, checkGrantAttenuation(granter, grantConferee{}, added)
}

// scopesOfOtherNames are the slugs that owner scopes keep from the owners of g by naming
// another group.
func scopesOfOtherNames(g string, scopes ownerScopeMap) map[string]bool {
	out := map[string]bool{}
	for slug, scope := range scopes {
		if _, ok := ownerDerivedGroupScope(g, scope); !ok {
			out[slug] = true
		}
	}
	return out
}

// sayGrants lists grants for the operator, one to a line.
func sayGrants(grants []conferredGrant) string {
	lines := make([]string, 0, len(grants))
	for _, grant := range grants {
		scope, err := permissionScopeForEval(grant.Scope)
		if err != nil {
			lines = append(lines, "  - "+grant.Slug+" with the scope "+grant.Scope)
			continue
		}
		lines = append(lines, "  - "+grant.Slug+", "+renderConferredScope(scope))
	}
	return strings.Join(lines, "\n")
}

// sayGrant is one grant to one target as the operator is asked for it.
func sayGrant(slug string, scope PermissionScope, target *resolvedTarget) string {
	who := "agent " + sayAgent(target.AgentID, target.ConvTitle)
	if target.Sentinel {
		who = "every agent, by the default list"
	}
	return fmt.Sprintf("%s, %s, for %s", slug, renderConferredScope(scope), who)
}

// withGrantFacts puts what a grant gives, and to whom, on the gate's popup. shown is what it
// said, and "" when there was none.
func withGrantFacts(r *http.Request) (withFacts *http.Request, shown *string) {
	shown = new(string)
	return withApprovalFacts(r, func(raw []byte) string {
		var body permissionsMutateReq
		if !decodeLikeHandler(raw, &body) {
			return ""
		}
		scope, _, err := parsePermissionScope(body.Scope)
		if err != nil {
			return ""
		}
		target, err := resolveTarget(body.Target)
		if err != nil {
			return ""
		}
		*shown = sayGrant(strings.TrimSpace(body.Slug), scope, target)
		return *shown
	}), shown
}

// sayOwner is one new owner as the operator is asked for it.
func sayOwner(g *db.AgentGroup, convID string) string {
	return fmt.Sprintf("Ownership of the group %s for agent %s", g.Name, sayAgent(peerAgentID(convID), convDisplayTitle(convID)))
}

// sayAgent names an agent to the operator: its id, and its title on one line. A title can be
// anything, the first words of a conversation too, so it is quoted and cut.
func sayAgent(id, title string) string {
	return id + " " + strconv.Quote(clipRunes(title, 80))
}

func clipRunes(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most-1]) + "…"
	}
	return s
}

// withOwnerFacts is withGrantFacts for a new owner of g.
func withOwnerFacts(r *http.Request, g *db.AgentGroup) (withFacts *http.Request, shown *string) {
	shown = new(string)
	return withApprovalFacts(r, func(raw []byte) string {
		var body struct {
			Conv string `json:"conv"`
		}
		if !decodeLikeHandler(raw, &body) {
			return ""
		}
		convID, fail := resolveGroupMemberConv(strings.TrimSpace(body.Conv))
		if fail != nil {
			return ""
		}
		*shown = sayOwner(g, convID)
		return *shown
	}), shown
}

// addedGrants leaves out of is what was already gives: an edit is judged by what it adds.
func addedGrants(was, is []conferredGrant) []conferredGrant {
	var out []conferredGrant
	for _, grant := range is {
		scope, err := permissionScopeForEval(grant.Scope)
		had := false
		for _, old := range was {
			if old.Slug != grant.Slug || had {
				continue
			}
			if old.Scope == grant.Scope {
				had = true
				continue
			}
			oldScope, oldErr := permissionScopeForEval(old.Scope)
			had = err == nil && oldErr == nil && permissionScopeCovers(oldScope, scope)
		}
		if !had {
			out = append(out, grant)
		}
	}
	return out
}

// checkDefaultPermissions says whether caller has what slugs adds to the list that every
// agent has.
func checkDefaultPermissions(caller string, slugs []string) error {
	if caller == "" {
		return nil
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	var added []conferredGrant
	for _, slug := range slugs {
		if !cfg.HasDefaultPermission(slug) {
			added = append(added, conferredGrant{Slug: slug})
		}
	}
	return checkGrantAttenuation(caller, grantConferee{}, added)
}

// deniedUnder is a right that granter is denied and that umbrella would give, "" for none.
func deniedUnder(src permSources, cfg *config.Config, umbrella string) string {
	for _, slug := range knownSlugs() {
		for up := permissionUmbrellaFor(slug); up != ""; up = permissionUmbrellaFor(up) {
			if up != umbrella {
				continue
			}
			v := resolveEffectivePermissionVerdictFrom(src, slug,
				cfg.HasDefaultPermission(slug), cfg.HasDefaultPermission(permissionUmbrellaFor(slug)))
			if v.standing().Resolution == permDeny {
				return slug
			}
			break
		}
	}
	return ""
}

// notHeldError is the refusal to hand out a right that the granter does not have.
func notHeldError(slug string) error {
	return fmt.Errorf("permission %q: you may only give others what you have yourself, and you do not have this one; "+
		"ask the operator for it with `tclaude agent sudo request %s`, or to give it themselves", slug, slug)
}

// mayHandOut lets a request through that gives others rights, when the caller has them
// (refusal is nil) or the operator approves. says is what the operator is shown: who gets
// what. shown is what the popup of an earlier gate said, "" for none: when it was the same,
// and approved, that is the approval.
func mayHandOut(w http.ResponseWriter, r *http.Request, caller, perm, shown string, refusal error, says string) bool {
	if caller == "" || refusal == nil || shown == says && operatorApprovedRequest(r, caller) {
		return true
	}
	return askToHandOut(w, r, caller, perm, &spawnFailure{http.StatusForbidden, "scope_not_attenuated", refusal.Error()}, says)
}

// askToHandOut asks the operator for what caller may not give by itself, when the request says
// to, and answers with the refusal otherwise. The approval is for says: a retry of the same
// request with its write proof is not asked again as long as it gives the same.
func askToHandOut(w http.ResponseWriter, r *http.Request, caller, perm string, refusal *spawnFailure, says string) bool {
	if refuseExternalStewardCeiling(w, peerFromContext(r.Context()), perm) {
		return false
	}
	approval := caller + "\n" + says
	if hasWriteProofApprovalContinuation(r, caller, perm, approval) {
		return true
	}
	timeout := parseAskHumanHeader(r)
	if timeout <= 0 || popupBaseURL == "" {
		writeError(w, refusal.Status, refusal.Kind,
			refusal.Msg+" (or call again with "+askHumanHint+" to ask the human for this one via popup)")
		return false
	}
	slot, ok := admitApproval(w, caller)
	if !ok {
		return false
	}
	defer approvals.release(slot)
	req := newAgentApprovalRequest(r, perm, caller, convDisplayTitle(caller), timeout)
	req.bodyPreview, req.bodyLabel = says+"\n\nThe agent that asks may not give this by itself: "+refusal.Msg, "What it gives"
	req.targetGroup, req.targetConvID, req.targetConvTitle = extractApprovalTargets(r, "")
	if !requestHumanApproval(req, popupBaseURL) {
		writeError(w, http.StatusForbidden, "permission",
			fmt.Sprintf("human declined or timed out after %s on: %s", timeout, strings.TrimSpace(says)))
		return false
	}
	markWriteProofHumanApproval(r, perm, approval)
	markHumanApprovalContinuation(r, perm, caller)
	return true
}

// sayBirth is what a new agent gets, as the operator is asked for it: a line for who, and one
// for each right.
func sayBirth(who string, owner bool, overrides map[string]db.PermissionOverride) string {
	lines := []string{who}
	if owner {
		lines = append(lines, "  - owner of its group, for good")
	}
	var denied []string
	for _, slug := range db.SortedOverrideSlugs(overrides) {
		if overrides[slug].Effect != db.PermEffectGrant {
			denied = append(denied, "  - denied: "+slug)
			continue
		}
		lines = append(lines, sayGrants([]conferredGrant{{Slug: slug, Scope: overrides[slug].Scope}}))
	}
	return strings.Join(append(lines, denied...), "\n")
}

// sayDeploy is sayBirth for each agent of a template's roster, false when one's rights cannot be
// told. One whose profile is gone is not spawned (checkTemplateDeployAttenuation).
func sayDeploy(roster []db.GroupTemplateAgent, group string, reinforce bool) (string, bool) {
	out := []string{"New agents in the group " + group}
	for _, a := range roster {
		roles, fail := resolveTemplateAgentRoles(a)
		if fail != nil {
			return "", false
		}
		owner, given, fail := resolveTemplateAgentAccess(a, roles)
		if fail != nil {
			continue
		}
		overrides := make(map[string]db.PermissionOverride, len(given))
		for _, ov := range given {
			overrides[ov.Slug] = ov.Override
		}
		// Agents added to a group that is there do not become its owners.
		out = append(out, sayBirth(strconv.Quote(clipRunes(a.Name, 80)), owner && !reinforce, overrides))
	}
	return strings.Join(out, "\n"), true
}

// mayGiveByProfile answers the refusal of a profile's rights (profileConferralFailure), nil for
// none: the operator can be asked for them, but not for the relaunch rows that it can also
// refuse. reach says whom the profile gives them to.
func mayGiveByProfile(w http.ResponseWriter, r *http.Request, caller string, refusal *spawnFailure, before, after *db.SpawnProfile, reach string) bool {
	if refusal == nil {
		return true
	}
	if refusal.Status != http.StatusForbidden || peerGrantFromRequest(r) != nil ||
		profileRelaunchRowsFailure(caller, before, after, "") != nil {
		writeSpawnFailure(w, refusal)
		return false
	}
	given, err := profileRoleGrants(after)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return false
	}
	maps.Copy(given, after.PermissionOverrides)
	says := sayBirth(reach+", by the spawn profile "+strconv.Quote(clipRunes(after.Name, 80)), isTrue(after.IsOwner), given)
	return askToHandOut(w, r, caller, PermPermissionsGrant, refusal, says)
}

// mayGiveByRole is mayGiveByProfile for a role (roleConferralFailureFor).
func mayGiveByRole(w http.ResponseWriter, r *http.Request, caller string, refusal *spawnFailure, role *db.Role) bool {
	if refusal == nil {
		return true
	}
	if refusal.Status != http.StatusForbidden || peerGrantFromRequest(r) != nil {
		writeSpawnFailure(w, refusal)
		return false
	}
	given := map[string]db.PermissionOverride{}
	for _, grant := range role.Permissions {
		given[grant.Slug] = db.PermissionOverride{Effect: db.PermEffectGrant, Scope: grant.Scope}
	}
	says := sayBirth("Every new agent with the role "+strconv.Quote(clipRunes(role.Name, 80)), false, given)
	return askToHandOut(w, r, caller, PermPermissionsGrant, refusal, says)
}

// handOutSlugs are the permissions by which one gives others permissions.
var handOutSlugs = []string{
	PermPermissionsGrant, PermGroupsOwnersManage, PermGroupsAdmin,
	PermGroupsSettingsMemberPermissions, PermGroupsSettingsOwnerScopes,
	PermGroupsMembersAdd, PermGroupsClone, PermAgentClone, PermConfigImport,
	PermRolesManage, PermProfilesManage, PermTemplatesManage, PermTemplatesUse,
}

// sudoCanBeHandedOn says whether the agent could give others something with these slugs that
// outlasts the sudo: by one of them, or, if it may grant already, each of them.
func sudoCanBeHandedOn(convID string, slugs []string) bool {
	return resolvePermission(convID, PermPermissionsGrant) == permAllow ||
		slices.ContainsFunc(slugs, func(s string) bool { return slices.Contains(handOutSlugs, s) })
}
