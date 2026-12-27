package agentd

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// An agent's own grant with a scope either adds to what its groups and the
// defaults give, or holds the agent to that scope instead (db.GrantRule). To take
// away a grant that holds back, or to make it add, gives the agent what was held
// back. So it is judged like a grant of exactly that.

// ruleBeside is the rule to store beside a scope that came from a file, a
// profile or another machine: none without a scope, and GrantRuleUnset, which
// holds back, for a value that this build does not know.
func ruleBeside(scope string, rule db.GrantRule) db.GrantRule {
	if scope == "" || scope == "{}" || scope == "null" {
		return db.GrantRuleUnset
	}
	return rule.Known()
}

// parseGrantRule reads a rule that a caller names.
func parseGrantRule(raw string) (db.GrantRule, error) {
	rule := db.GrantRule(strings.TrimSpace(raw))
	if rule.Known() != rule {
		return "", fmt.Errorf("unknown rule %q (want %q or %q)", raw, db.GrantAdds, db.GrantInstead)
	}
	return rule, nil
}

// ruleAfter is the rule of a grant with scope that is written over stored: the
// one that is given, else that of a grant with a scope that is there, else none.
func ruleAfter(stored db.PermissionOverride, scope string, given db.GrantRule) db.GrantRule {
	if given == db.GrantRuleUnset && stored.Effect == db.PermEffectGrant && stored.Scope != "" {
		given = stored.Rule
	}
	return ruleBeside(scope, given)
}

// A grant for this node and one for a peer hold back only their own kind, so a
// row that is replaced by one of the other kind holds nothing any more.

// holdsAt reports whether row keeps what is below it from counting, for local
// actions or for those on a peer. scope is that of an own grant or a group's.
func holdsAt(row *db.PermissionOverride, peer bool) bool {
	if row == nil {
		return false
	}
	if row.Effect == db.PermEffectDeny {
		return true
	}
	if !row.Rule.HoldsBack(row.Scope) {
		return false
	}
	scope, err := permissionScopeForEval(row.Scope)
	return peer == (err == nil && len(scope[ScopeDimPeer]) != 0)
}

// letsThrough reports whether next, nil for none, lets something count that old
// holds back, for local actions or for those on a peer. A next without a scope
// gives all of it by itself for this node.
func letsThrough(slug string, old, next *db.PermissionOverride, peer bool) bool {
	if peer && !slices.Contains(permissionScopeDimsForSlug(slug), ScopeDimPeer) {
		return false
	}
	if !holdsAt(old, peer) || holdsAt(next, peer) {
		return false
	}
	return peer || next == nil || next.Scope != ""
}

// openedGrants is what src gives of slug beside an own grant, and old holds back
// while next does not.
func openedGrants(src permSources, slug string, old, next *db.PermissionOverride) []conferredGrant {
	var out []conferredGrant
	add := func(src permSources) {
		for _, grant := range standingGrantsWithout(src, slug) {
			if !slices.Contains(out, grant) && (grant.Scope != "" || next == nil || next.Scope != "") {
				out = append(out, grant)
			}
		}
	}
	if letsThrough(slug, old, next, false) {
		// An umbrella can give all of it already.
		if local := localPermissionSources(src); !slices.Contains(standingGrants(local, slug), conferredGrant{Slug: slug}) {
			add(local)
		}
	}
	if letsThrough(slug, old, next, true) {
		// Grants without a scope reach the peers with unrestricted trust.
		reaches := func(raw string) (string, bool) {
			scope, err := permissionScopeForEval(raw)
			return raw, err == nil && (len(scope) == 0 || len(scope[ScopeDimPeer]) != 0)
		}
		remote := src
		remote.group, remote.groupAdds = scopesWhere(src.group, reaches), scopesWhere(src.groupAdds, reaches)
		add(remote)
	}
	return out
}

// heldBackGrants is what convID gets of slug when its own grant is replaced by
// next, or taken away for nil, beyond next itself: what its groups, the defaults
// and an umbrella give and its own grant holds back now. A deny counts when a
// grant takes its place.
func heldBackGrants(convID, slug string, next *db.PermissionOverride) ([]conferredGrant, error) {
	rows, err := agentPermissionOverrides(convID)
	if err != nil {
		return nil, err
	}
	own, ok := rows[slug]
	if !ok || own.Effect == db.PermEffectDeny && next == nil {
		return nil, nil
	}
	if !letsThrough(slug, &own, next, false) && !letsThrough(slug, &own, next, true) {
		return nil, nil
	}
	src, err := loadPermSourcesWithReadPolicy(convID, true)
	if err != nil {
		return nil, err
	}
	return openedGrants(src, slug, &own, next), nil
}

// groupHeldBackGrants is heldBackGrants for the grants of a group: what each
// member gets of the defaults, or of an umbrella that the group has, when rows
// become next.
func groupHeldBackGrants(rows []db.AgentGroupPermission, next []db.PermissionGrant) []conferredGrant {
	after := map[string]*db.PermissionOverride{}
	src := permSources{resolvable: true}
	for _, grant := range next {
		row := grant.Override()
		after[grant.Slug] = &row
		src.addGroupGrant(grant.Slug, grant.Scope, grant.Rule)
	}
	var out []conferredGrant
	all := func(raw string) (string, bool) { return raw, true }
	for _, row := range rows {
		without := src
		without.group, without.groupAdds = scopesWhere(src.group, all), scopesWhere(src.groupAdds, all)
		delete(without.group, row.Slug)
		delete(without.groupAdds, row.Slug)
		old := db.PermissionOverride{Effect: db.PermEffectGrant, Scope: row.ScopeJSON, Rule: row.Rule}
		out = append(out, openedGrants(without, row.Slug, &old, after[row.Slug])...)
	}
	return out
}

// checkHeldBack is checkGrantAttenuation for heldBackGrants.
func checkHeldBack(granter string, conferee grantConferee, opens []conferredGrant) error {
	if err := checkGrantAttenuation(granter, conferee, opens); err != nil {
		return fmt.Errorf("this lets through what a grant holds back now, which counts as giving it: %w", err)
	}
	return nil
}

// sayHeldBack adds to says what heldBackGrants found.
func sayHeldBack(says string, opens []conferredGrant) string {
	if len(opens) == 0 {
		return says
	}
	return says + "\nIt gets with that what its grant holds back now:\n" + sayGrants(opens)
}

// standingGrantsWithout is what src gives of slug without the agent's own grant.
func standingGrantsWithout(src permSources, slug string) []conferredGrant {
	overrides := make(map[string]overridePermSource, len(src.override))
	for key, override := range src.override {
		if key != slug {
			overrides[key] = override
		}
	}
	src.override = overrides
	return standingGrants(src, slug)
}

// standingGrants is what src gives of slug, sudo left out.
func standingGrants(src permSources, slug string) []conferredGrant {
	src.sudo = nil
	cfg, _ := config.LoadShared()
	v := resolveEffectivePermissionVerdictFrom(src, slug,
		cfg.HasDefaultPermission(slug), cfg.HasDefaultPermission(permissionUmbrellaFor(slug)))
	var out []conferredGrant
	for _, tier := range v.tiers() {
		if tier.Resolution != permAllow {
			continue
		}
		if len(tier.ScopeJSON) == 0 {
			out = append(out, conferredGrant{Slug: slug})
		}
		for _, scope := range tier.ScopeJSON {
			out = append(out, conferredGrant{Slug: slug, Scope: scope})
		}
	}
	return out
}

// grantRuleNotes says what an own grant with a scope does beside the rest that
// the agent has of slug, nil when there is nothing else.
func grantRuleNotes(convID, slug string, grant db.PermissionOverride) []string {
	if grant.Scope == "" {
		return nil
	}
	state, err := snapshotPermissions()
	if err != nil {
		return nil
	}
	defaults := map[string]bool{}
	for _, name := range state.Defaults {
		defaults[name] = true
	}
	holds := grant.Rule.HoldsBack(grant.Scope)
	names := otherSources(permissionSourcesOf(loadPermSources(convID), slug, defaults, convID, nil), holds)
	switch {
	case len(names) == 0:
		return nil
	case holds:
		return []string{fmt.Sprintf("It counts instead of what %s %s.", joinAnd(names), giveVerb(names))}
	}
	return []string{fmt.Sprintf("It adds to what %s %s. Use --instead to hold the agent to this scope.", joinAnd(names), giveVerb(names))}
}

func joinAnd(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func giveVerb(names []string) string {
	if len(names) == 1 && names[0] != "the defaults" {
		return "gives"
	}
	return "give"
}

// reapplyHeldBackFailure judges what the grants that a re-apply takes away or lets
// add hold back now, as revoking them would be.
func reapplyHeldBackFailure(caller, agentID string, parts reapplyGrantParts, plan *db.BirthPermissionReapply, handOut *handOutPlan, who string) *spawnFailure {
	if caller == "" {
		return nil
	}
	convID, err := db.CurrentConvForAgent(agentID)
	if err != nil {
		return &spawnFailure{http.StatusInternalServerError, "io", "read the agent: " + err.Error()}
	}
	var opens []conferredGrant
	for _, change := range plan.Changes {
		if _, written := parts.rows[change.Slug]; !written {
			continue // the re-apply leaves a row that is not the profile's alone
		}
		more, err := heldBackGrants(convID, change.Slug, change.Want)
		if err != nil {
			return &spawnFailure{http.StatusInternalServerError, "io", err.Error()}
		}
		opens = append(opens, more...)
	}
	if err := checkHeldBack(caller, grantConferee{agentID: agentID}, opens); err != nil {
		return handOut.collect(&spawnFailure{http.StatusForbidden, "scope_not_attenuated", err.Error()}, sayHeldBack(who, opens))
	}
	return nil
}
