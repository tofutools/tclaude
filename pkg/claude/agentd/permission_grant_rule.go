package agentd

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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

// openedGrants is what counts of slug with the sources after and did not with
// before, sudo left out, and beyond next, which is judged as the grant that it is.
// Grants for this node and those for a peer hold back only their own kind, so
// each kind is compared by itself.
func openedGrants(cfg *config.Config, before, after permSources, slug string, next []string) []conferredGrant {
	var out []conferredGrant
	compare := func(before, after permSources, standing func(*config.Config, permSources, string) []conferredGrant) {
		known := standing(cfg, before, slug)
		for _, scope := range next {
			known = append(known, conferredGrant{Slug: slug, Scope: scope})
		}
		for _, grant := range addedGrants(known, standing(cfg, after, slug)) {
			if !slices.Contains(out, grant) {
				out = append(out, grant)
			}
		}
	}
	if slug == PermRoutesPublish || slug == PermRoutesConsume {
		// In a group, of all the groups' grants its own count alone.
		groups := map[int64]bool{0: true}
		for _, row := range slices.Concat(before.groupRows[slug], after.groupRows[slug]) {
			groups[row.GroupID] = true
		}
		for _, id := range slices.Sorted(maps.Keys(groups)) {
			compare(localPermissionSources(before.boundToGroup(slug, id)), localPermissionSources(after.boundToGroup(slug, id)), standingGrants)
		}
	} else {
		compare(localPermissionSources(before), localPermissionSources(after), standingGrants)
	}
	if slices.Contains(permissionScopeDimsForSlug(slug), ScopeDimPeer) {
		compare(peerPermissionSources(before), peerPermissionSources(after), standingPeerGrants)
	}
	return out
}

// boundToGroup is src with the grants of one group alone for slug.
func (src permSources) boundToGroup(slug string, group int64) permSources {
	src.group, src.groupAdds = maps.Clone(src.group), maps.Clone(src.groupAdds)
	delete(src.group, slug)
	delete(src.groupAdds, slug)
	for _, row := range src.groupRows[slug] {
		if row.GroupID == group {
			src.addGroupGrant(slug, row.ScopeJSON, row.Rule)
		}
	}
	return src
}

// peerPermissionSources is what of src can count on some peer: the grants for
// peers, and those without a scope, which reach the peers with unrestricted trust.
// An own one without a scope holds nothing back there that it does not give.
func peerPermissionSources(src permSources) permSources {
	forPeers := func(raw string) bool {
		scope, err := permissionScopeForEval(raw)
		return err == nil && len(scope[ScopeDimPeer]) != 0
	}
	own := map[string]overridePermSource{}
	for slug, override := range src.override {
		if override.Effect == db.PermEffectDeny || forPeers(override.ScopeJSON) {
			own[slug] = override
		}
	}
	reaches := func(raw string) (string, bool) { return raw, raw == "" || forPeers(raw) }
	src.override = own
	src.group, src.groupAdds = scopesWhere(src.group, reaches), scopesWhere(src.groupAdds, reaches)
	return src
}

// heldBackGrants is what convID gets of slug when its own grant is replaced by
// next, or taken away for nil, beyond next itself: what its groups, the defaults
// and an umbrella give and its own entry holds back now. Under a deny that is also
// what it has by owning groups and by being in them.
func heldBackGrants(convID, slug string, next *db.PermissionOverride) ([]conferredGrant, error) {
	rows, err := agentPermissionOverrides(convID)
	if err != nil {
		return nil, err
	}
	own, ok := rows[slug]
	if !ok {
		return nil, nil
	}
	cfg, err := config.LoadShared()
	if err != nil {
		return nil, fmt.Errorf("read the default permissions: %w", err)
	}
	before, err := loadPermSourcesWithReadPolicy(convID, true)
	if err != nil {
		return nil, err
	}
	after := before
	after.override = maps.Clone(before.override)
	delete(after.override, slug)
	var given []string
	if next != nil {
		after.override[slug] = overridePermSource{Effect: next.Effect, ScopeJSON: next.Scope, Rule: next.Rule}
		given = []string{next.Scope}
	}
	out := openedGrants(cfg, before, after, slug, given)
	if next != nil && next.Effect == db.PermEffectDeny {
		return out, nil
	}
	// A deny holds back what ownership and membership give, and so does a number,
	// as far as its grant reaches.
	limit := PermissionScope{}
	if own.Effect != db.PermEffectDeny {
		limit, err = permissionScopeForEval(own.Scope)
		if err != nil || len(limit[ScopeDimMax]) == 0 {
			return out, nil
		}
	}
	structural, err := structuralGrants(convID, slug)
	if err != nil {
		return nil, err
	}
	if own.Effect != db.PermEffectDeny {
		reach := withoutNumber(limit)
		structural = slices.DeleteFunc(structural, func(grant conferredGrant) bool {
			scope, err := permissionScopeForEval(grant.Scope)
			if err != nil || !permissionScopeCovers(reach, scope) {
				return err == nil
			}
			gives := cfg.ChatMaxChannelsPerAgent()
			if numbers := scope[ScopeDimMax]; len(numbers) > 0 {
				gives = permissionScopeCount(numbers[0])
			}
			return permissionScopeCount(limit[ScopeDimMax][0]) >= gives
		})
	}
	known := slices.Clone(out)
	for _, raw := range given {
		known = append(known, conferredGrant{Slug: slug, Scope: raw})
		// Its own number holds against what ownership and membership give.
		if scope, err := permissionScopeForEval(raw); err == nil && len(scope[ScopeDimMax]) > 0 {
			known = append(known, conferredGrant{Slug: slug, Scope: scopeJSONOf(withoutNumber(scope))})
		}
	}
	return append(out, addedGrants(known, structural)...), nil
}

func withoutNumber(scope PermissionScope) PermissionScope {
	scope = clonePermissionScope(scope)
	delete(scope, ScopeDimMax)
	return scope
}

// structuralGrants is what convID has of slug by owning groups and by being in them.
func structuralGrants(convID, slug string) ([]conferredGrant, error) {
	var out []conferredGrant
	add := func(scope PermissionScope, member bool) {
		raw := scopeJSONOf(scope)
		if !slices.ContainsFunc(out, func(grant conferredGrant) bool { return grant.Scope == raw }) {
			out = append(out, conferredGrant{Slug: slug, Scope: raw, Member: member})
		}
	}
	if entry, owns := ownerImpliedTierFor(convID)[slug]; owns {
		if entry.Degraded {
			return nil, errors.New("what the agent has by owning groups cannot be read")
		}
		if entry.Unrestricted {
			add(nil, false)
		}
		for _, scope := range entry.Scopes {
			add(scope, false)
		}
	}
	if !IsMemberImpliedSlug(slug) {
		return out, nil
	}
	groups, err := db.ListGroupsForConv(convID)
	if err != nil {
		return nil, fmt.Errorf("read the agent's groups: %w", err)
	}
	for _, g := range groups {
		if !g.IsArchived() {
			add(PermissionScope{ScopeDimGroup: {g.Name}}, true)
		}
	}
	return out, nil
}

func scopeJSONOf(scope PermissionScope) string {
	if len(scope) == 0 {
		return ""
	}
	raw, _ := json.Marshal(scope) // a map of lists of strings
	return string(raw)
}

// groupHeldBackGrants is heldBackGrants for the grants of a group, nil for one
// that is not there: what each member, now and later, gets of the defaults, or of
// an umbrella, when rows become next.
func groupHeldBackGrants(g *db.AgentGroup, rows []db.AgentGroupPermission, next []db.PermissionGrant) ([]conferredGrant, error) {
	cfg, err := config.LoadShared()
	if err != nil {
		return nil, fmt.Errorf("read the default permissions: %w", err)
	}
	given := map[string][]string{}
	var nextRows []db.AgentGroupPermission
	for _, grant := range next {
		given[grant.Slug] = append(given[grant.Slug], grant.Scope)
		row := db.AgentGroupPermission{Slug: grant.Slug, ScopeJSON: grant.Scope, Rule: grant.Rule}
		if g != nil {
			row.GroupID = g.ID
		}
		nextRows = append(nextRows, row)
	}
	var out []conferredGrant
	compare := func(src permSources) {
		before, after := src.withGroupRows(g, rows), src.withGroupRows(g, nextRows)
		for _, row := range rows {
			for _, grant := range openedGrants(cfg, before, after, row.Slug, given[row.Slug]) {
				if !slices.Contains(out, grant) {
					out = append(out, grant)
				}
			}
		}
	}
	compare(permSources{resolvable: true})
	if g == nil || !slices.ContainsFunc(rows, func(row db.AgentGroupPermission) bool { return row.Rule.HoldsBack(row.ScopeJSON) }) {
		return out, nil
	}
	// A member can have an umbrella of its own, or by another group.
	members, err := db.ListAgentGroupMembers(g.ID)
	if err != nil {
		return nil, err
	}
	for _, member := range members {
		src, err := loadPermSourcesWithReadPolicy(member.ConvID, true)
		if err != nil {
			return nil, err
		}
		compare(src)
	}
	return out, nil
}

// withGroupRows is src with rows as all that g gives.
func (src permSources) withGroupRows(g *db.AgentGroup, rows []db.AgentGroupPermission) permSources {
	all := src.groupRows
	src.group, src.groupAdds, src.groupRows = nil, nil, map[string][]db.AgentGroupPermission{}
	add := func(row db.AgentGroupPermission) {
		src.addGroupGrant(row.Slug, row.ScopeJSON, row.Rule)
		src.groupRows[row.Slug] = append(src.groupRows[row.Slug], row)
	}
	for _, others := range all {
		for _, row := range others {
			if g == nil || row.GroupID != g.ID {
				add(row)
			}
		}
	}
	for _, row := range rows {
		add(row)
	}
	return src
}

// checkHeldBack is checkGrantAttenuation for heldBackGrants.
func checkHeldBack(granter string, conferee grantConferee, opens []conferredGrant) error {
	opens, err := beyondOwnMembership(granter, opens)
	if err != nil {
		return err
	}
	if err := checkGrantAttenuation(granter, conferee, opens); err != nil {
		return fmt.Errorf("this lets through what a grant or a deny holds back now, which counts as giving it: %w", err)
	}
	return nil
}

// beyondOwnMembership leaves out of opens what the other agent has by being in a
// group that granter is in as well: granter has the same.
func beyondOwnMembership(granter string, opens []conferredGrant) ([]conferredGrant, error) {
	if granter == "" {
		return opens, nil
	}
	var out []conferredGrant
	for _, grant := range opens {
		if !grant.Member {
			out = append(out, grant)
			continue
		}
		scope, err := permissionScopeForEval(grant.Scope)
		if err != nil {
			return nil, err
		}
		member, err := memberOfAll(granter, scope[ScopeDimGroup])
		if err != nil {
			return nil, err
		}
		if !member || membershipLimited(granter, grant.Slug) {
			out = append(out, grant)
		}
	}
	return out, nil
}

func memberOfAll(convID string, names []string) (bool, error) {
	groups, err := db.ListGroupsForConv(convID)
	if err != nil {
		return false, fmt.Errorf("read your groups: %w", err)
	}
	for _, name := range names {
		if !slices.ContainsFunc(groups, func(g *db.AgentGroup) bool { return g.Name == name && !g.IsArchived() }) {
			return false, nil
		}
	}
	return true, nil
}

// membershipLimited is whether a deny, or a number in a grant, limits what convID
// has of slug by being in a group.
func membershipLimited(convID, slug string) bool {
	v := resolveEffectivePermissionVerdict(convID, slug, false, false).standing()
	if v.Resolution == permDeny {
		return true
	}
	for _, tier := range v.tiers() {
		for _, raw := range tier.ScopeJSON {
			if scope, err := permissionScopeForEval(raw); err != nil || len(scope[ScopeDimMax]) > 0 {
				return true
			}
		}
	}
	return false
}

// sayHeldBack adds to says what heldBackGrants found.
func sayHeldBack(says string, opens []conferredGrant) string {
	if len(opens) == 0 {
		return says
	}
	return says + "\nIt gets with that what is held back now:\n" + sayGrants(opens)
}

// standingGrants is what src gives of slug on this node, sudo left out.
func standingGrants(cfg *config.Config, src permSources, slug string) []conferredGrant {
	src.sudo = nil
	return grantsOf(resolveEffectivePermissionVerdictFrom(src, slug,
		cfg.HasDefaultPermission(slug), cfg.HasDefaultPermission(permissionUmbrellaFor(slug))), slug)
}

// standingPeerGrants is standingGrants for peers, where an umbrella does not count.
func standingPeerGrants(cfg *config.Config, src permSources, slug string) []conferredGrant {
	src.sudo = nil
	return grantsOf(resolvePermissionVerdictFrom(src, slug, cfg.HasDefaultPermission(slug)), slug)
}

func grantsOf(v permVerdict, slug string) []conferredGrant {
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
		return &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: "read the agent: " + err.Error()}
	}
	var opens []conferredGrant
	for _, change := range plan.Changes {
		if _, written := parts.rows[change.Slug]; !written {
			continue // the re-apply leaves a row that is not the profile's alone
		}
		more, err := heldBackGrants(convID, change.Slug, change.Want)
		if err != nil {
			return &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
		}
		opens = append(opens, more...)
	}
	if err := checkHeldBack(caller, grantConferee{agentID: agentID}, opens); err != nil {
		return handOut.collect(&spawnFailure{Status: http.StatusForbidden, Kind: "scope_not_attenuated", Msg: err.Error()}, sayHeldBack(who, opens))
	}
	return nil
}
