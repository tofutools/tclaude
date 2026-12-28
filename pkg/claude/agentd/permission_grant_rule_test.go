package agentd

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// resolveBeforeRules and resolveEffectiveBeforeRules are the resolver from before
// db.GrantRule, word for word. They stay here as the measure of what a grant
// without a rule answers.
func resolveBeforeRules(src permSources, slug string, defaultAllowed bool) permVerdict {
	if !src.resolvable {
		return permVerdict{Resolution: core.PermUndecided, Source: permSourceNone}
	}
	if src.externalSteward {
		if externalStewardRefuses(slug) {
			return permVerdict{Resolution: permDeny, Source: permSourceNone}
		}
		defaultAllowed = false
	}
	if grants := src.sudo[slug]; len(grants) > 0 {
		grant := grants[max(0, slices.IndexFunc(grants, func(g sudoPermSource) bool { return g.Limited }))]
		below := resolveBeforeRules(src.withoutSudo(grant.ID), slug, defaultAllowed)
		return permVerdict{Resolution: permAllow, Source: permSourceSudo, SudoGrantID: grant.ID,
			ScopeJSON: []string{grant.ScopeJSON}, SudoUntil: grant.Until, Below: &below}
	}
	if override, ok := src.override[slug]; ok {
		if override.Effect == db.PermEffectDeny {
			return permVerdict{Resolution: permDeny, Source: permSourceOverride}
		}
		return permVerdict{Resolution: permAllow, Source: permSourceOverride, ScopeJSON: []string{override.ScopeJSON}}
	}
	if scopes := src.group[slug]; len(scopes) != 0 {
		return permVerdict{Resolution: permAllow, Source: permSourceGroup, ScopeJSON: scopes}
	}
	if defaultAllowed {
		return permVerdict{Resolution: permAllow, Source: permSourceDefault}
	}
	return permVerdict{Resolution: core.PermUndecided, Source: permSourceNone}
}

func resolveEffectiveBeforeRules(src permSources, slug string, defaultAllowed, umbrellaDefaultAllowed bool) permVerdict {
	exact := resolveBeforeRules(src, slug, defaultAllowed)
	overSudo := func(v permVerdict) permVerdict {
		below := resolveEffectiveBeforeRules(src.withoutSudo(v.SudoGrantID), slug, defaultAllowed, umbrellaDefaultAllowed)
		v.Below = &below
		return v
	}
	if exact.Source == permSourceSudo {
		return overSudo(exact)
	}
	umbrella := permissionUmbrellaFor(slug)
	if exact.Resolution == permDeny || umbrella == "" {
		return exact
	}
	admin := resolveEffectiveBeforeRules(src, umbrella, umbrellaDefaultAllowed, false)
	if admin.Source == permSourceSudo && contextFreeResolution(exact) != permAllow {
		return overSudo(admin)
	}
	if exact.Resolution == core.PermUndecided && admin.Resolution == permAllow {
		return admin
	}
	if exact.Resolution == permAllow && contextFreeResolution(exact) == core.PermUndecided &&
		admin.Resolution == permAllow && contextFreeResolution(admin) == permAllow {
		return admin
	}
	return exact
}

const (
	ruleScopeA    = `{"group":["a"]}`
	ruleScopeB    = `{"group":["b"]}`
	ruleScopePeer = `{"peer":["p1"]}`
	ruleScopeBad  = `{"not-a-dimension":["x"]}`
)

// ruleCase is one combination of all that speaks for or against a permission.
// Group grants are scopes, and each has the rule beside it.
type ruleCase struct {
	own           *overridePermSource
	groups        []string
	groupRules    []db.GrantRule
	byDefault     bool
	sudo          []string
	umbrella      *overridePermSource
	umbrellaGroup []string
}

func (c ruleCase) String() string {
	return fmt.Sprintf("own=%+v groups=%q rules=%q default=%v sudo=%q umbrella=%+v umbrella group=%q",
		c.own, c.groups, c.groupRules, c.byDefault, c.sudo, c.umbrella, c.umbrellaGroup)
}

func (c ruleCase) sources(slug, umbrella string) permSources {
	src := permSources{resolvable: true, sudo: map[string][]sudoPermSource{}, override: map[string]overridePermSource{}}
	if c.own != nil {
		src.override[slug] = *c.own
	}
	for i, scope := range c.groups {
		src.addGroupGrant(slug, scope, c.groupRules[i])
	}
	for i, scope := range c.sudo {
		src.sudo[slug] = append(src.sudo[slug], sudoPermSource{ID: int64(i + 1), Slug: slug, ScopeJSON: scope})
	}
	if c.umbrella != nil {
		src.override[umbrella] = *c.umbrella
	}
	for _, scope := range c.umbrellaGroup {
		src.addGroupGrant(umbrella, scope, db.GrantRuleUnset)
	}
	return src
}

var ruleActions = []ActionContext{{}, {Group: "a"}, {Group: "b"}, {Group: "c"}}

// eachRuleCase runs all combinations. rules are those that own grants with a scope
// and group grants with a scope take.
func eachRuleCase(rules []db.GrantRule, umbrellas bool, visit func(ruleCase)) {
	grant := func(scope string, rule db.GrantRule) *overridePermSource {
		return &overridePermSource{Effect: db.PermEffectGrant, ScopeJSON: scope, Rule: rule}
	}
	deny := &overridePermSource{Effect: db.PermEffectDeny}
	owns := []*overridePermSource{nil, deny, grant("", db.GrantRuleUnset)}
	for _, rule := range rules {
		for _, scope := range []string{ruleScopeA, ruleScopeB, ruleScopePeer, ruleScopeBad} {
			owns = append(owns, grant(scope, rule))
		}
	}
	type groupSet struct {
		scopes []string
		rules  []db.GrantRule
	}
	groups := []groupSet{{}, {[]string{""}, []db.GrantRule{db.GrantRuleUnset}}}
	for _, one := range rules {
		for _, scope := range []string{ruleScopeA, ruleScopePeer, ruleScopeBad} {
			groups = append(groups, groupSet{[]string{scope}, []db.GrantRule{one}})
		}
		for _, two := range rules {
			groups = append(groups, groupSet{[]string{ruleScopeA, ruleScopeB}, []db.GrantRule{one, two}})
		}
		groups = append(groups, groupSet{[]string{ruleScopeB, ""}, []db.GrantRule{one, db.GrantRuleUnset}})
	}
	umbrellaOwn, umbrellaGroups := []*overridePermSource{nil}, [][]string{nil}
	if umbrellas {
		umbrellaOwn = append(umbrellaOwn, deny, grant("", db.GrantRuleUnset), grant(ruleScopeB, db.GrantRuleUnset))
		umbrellaGroups = append(umbrellaGroups, []string{""}, []string{ruleScopeB})
	}
	for _, own := range owns {
		for _, group := range groups {
			for _, byDefault := range []bool{false, true} {
				for _, sudo := range [][]string{nil, {""}, {ruleScopeA}, {ruleScopeA, ruleScopeB}} {
					for _, umbrella := range umbrellaOwn {
						for _, umbrellaGroup := range umbrellaGroups {
							visit(ruleCase{own, group.scopes, group.rules, byDefault, sudo, umbrella, umbrellaGroup})
						}
					}
				}
			}
		}
	}
}

func scopeAllows(raw string, actx ActionContext) bool {
	return evalPermissionTier(permVerdict{Resolution: permAllow, ScopeJSON: []string{raw}}, "", actx).Satisfied
}

func verdictAllows(v permVerdict, actx ActionContext) bool {
	return evalPermissionScope(v, "", actx).Satisfied
}

// ruleSlugs also turns the log off: the gate warns of each scope that it cannot read.
func ruleSlugs(t *testing.T) (slug, umbrella string) {
	t.Helper()
	log := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(log) })
	slug = PermGroupsMembersSpawn
	umbrella = permissionUmbrellaFor(slug)
	require.NotEmpty(t, umbrella)
	return slug, umbrella
}

// A grant without a rule, one with "instead" and one with a rule that this build
// does not know answer as every grant did before there were rules: the same yes or
// no, the same context-free answer and the same deny, for each action.
func TestGrantRule_WithoutAddsAllIsAsBefore(t *testing.T) {
	setupTestDB(t)
	slug, umbrella := ruleSlugs(t)
	n := 0
	eachRuleCase([]db.GrantRule{db.GrantRuleUnset, db.GrantInstead, "from-later"}, true, func(c ruleCase) {
		src := c.sources(slug, umbrella)
		for _, view := range []permSources{src, localPermissionSources(src)} {
			is := resolveEffectivePermissionVerdictFrom(view, slug, c.byDefault, false)
			was := resolveEffectiveBeforeRules(view, slug, c.byDefault, false)
			if is.Resolution != was.Resolution || contextFreeResolution(is) != contextFreeResolution(was) || len(is.tiers()) != len(was.tiers()) {
				t.Fatalf("%s: is %+v, was %+v", c, is, was)
			}
			for _, actx := range ruleActions {
				if verdictAllows(is, actx) != verdictAllows(was, actx) || is.denies("", actx) != was.denies("", actx) {
					t.Fatalf("%s, action %+v: is %+v, was %+v", c, actx, is, was)
				}
			}
			n++
		}
		remoteIs := resolveRemotePermissionVerdictFrom(src, slug)
		remoteWas := resolveRemoteBeforeRules(src, slug)
		actx := ActionContext{RemotePeer: "p1"}
		if remoteIs.Resolution != remoteWas.Resolution || verdictAllows(remoteIs, actx) != verdictAllows(remoteWas, actx) {
			t.Fatalf("%s, on a peer: is %+v, was %+v", c, remoteIs, remoteWas)
		}
	})
	require.Greater(t, n, 10000)
}

func resolveRemoteBeforeRules(src permSources, slug string) permVerdict {
	hasPeer := func(raw string) bool {
		scope, err := permissionScopeForEval(raw)
		return err == nil && len(scope[ScopeDimPeer]) != 0
	}
	remote := permSources{resolvable: true, override: map[string]overridePermSource{}, group: map[string][]string{}}
	remote.sudo = sudoWhere(src.sudo, func(grant sudoPermSource) bool { return grant.Slug == slug && hasPeer(grant.ScopeJSON) })
	if override, ok := src.override[slug]; ok && (override.Effect == db.PermEffectDeny || hasPeer(override.ScopeJSON)) {
		remote.override[slug] = override
	}
	for _, raw := range src.group[slug] {
		if hasPeer(raw) {
			remote.group[slug] = append(remote.group[slug], raw)
		}
	}
	return resolveBeforeRules(remote, slug, false)
}

// The rule in words: sudo gives its scope. Under it an own deny takes away all.
// Else an action is allowed when the own grant covers it, or, unless that one holds
// back, one of the groups' does, or, unless one of those holds back, the default.
func TestGrantRule_TheSumOverAllCombinations(t *testing.T) {
	setupTestDB(t)
	slug, umbrella := ruleSlugs(t)
	want := func(c ruleCase, actx ActionContext) bool {
		covers := func(scopes []string) bool {
			return slices.ContainsFunc(scopes, func(raw string) bool { return scopeAllows(raw, actx) })
		}
		if covers(c.sudo) {
			return true
		}
		if c.own != nil {
			if c.own.Effect == db.PermEffectDeny {
				return false
			}
			if scopeAllows(c.own.ScopeJSON, actx) {
				return true
			}
			if c.own.Rule != db.GrantAdds {
				return false
			}
		}
		if covers(c.groups) {
			return true
		}
		for i, scope := range c.groups {
			if scope != "" && c.groupRules[i] != db.GrantAdds {
				return false
			}
		}
		return c.byDefault
	}
	eachRuleCase([]db.GrantRule{db.GrantRuleUnset, db.GrantAdds, db.GrantInstead}, false, func(c ruleCase) {
		v := resolveEffectivePermissionVerdictFrom(c.sources(slug, umbrella), slug, c.byDefault, false)
		for _, actx := range ruleActions {
			if got := verdictAllows(v, actx); got != want(c, actx) {
				t.Fatalf("%s, action %+v: %v from %+v", c, actx, got, v)
			}
		}
	})
}

// Whatever else there is, a grant that adds never takes anything away, and never
// gives what no source covers. A deny of the permission itself stays over all but
// sudo.
func TestGrantRule_AddingNeverTakesAwayNorInvents(t *testing.T) {
	setupTestDB(t)
	slug, umbrella := ruleSlugs(t)
	eachRuleCase([]db.GrantRule{db.GrantAdds}, true, func(c ruleCase) {
		answer := func(c ruleCase, actx ActionContext) bool {
			return verdictAllows(resolveEffectivePermissionVerdictFrom(c.sources(slug, umbrella), slug, c.byDefault, false), actx)
		}
		without := c
		if c.own != nil && c.own.Effect == db.PermEffectGrant {
			without.own = nil
		}
		holding := c
		if c.own != nil {
			own := *c.own
			own.Rule = db.GrantRuleUnset
			holding.own = &own
		}
		holding.groupRules = make([]db.GrantRule, len(c.groups))
		for _, actx := range ruleActions {
			got := answer(c, actx)
			if !got && (answer(without, actx) || answer(holding, actx)) {
				t.Fatalf("%s, action %+v: the grant took it away", c, actx)
			}
			scopes := append(append([]string{}, c.sudo...), c.groups...)
			if c.byDefault {
				scopes = append(scopes, "")
			}
			if c.own != nil && c.own.Effect == db.PermEffectGrant {
				scopes = append(scopes, c.own.ScopeJSON)
			}
			if c.umbrella != nil && c.umbrella.Effect == db.PermEffectGrant {
				scopes = append(scopes, c.umbrella.ScopeJSON)
			} else if c.umbrella == nil {
				scopes = append(scopes, c.umbrellaGroup...)
			}
			if got && !slices.ContainsFunc(scopes, func(raw string) bool { return scopeAllows(raw, actx) }) {
				t.Fatalf("%s, action %+v: nobody gave it", c, actx)
			}
			if got && c.own != nil && c.own.Effect == db.PermEffectDeny &&
				!slices.ContainsFunc(c.sudo, func(raw string) bool { return scopeAllows(raw, actx) }) {
				t.Fatalf("%s, action %+v: allowed under a deny", c, actx)
			}
		}
	})
}

// An unrestricted peer binds unscoped grants to itself: the rule holds there too.
func TestGrantRule_OnAPeer(t *testing.T) {
	src := func(rule db.GrantRule) permSources {
		out := permSources{resolvable: true, override: map[string]overridePermSource{
			PermAgentStop: {Effect: db.PermEffectGrant, ScopeJSON: ruleScopePeer, Rule: rule}}}
		out.addGroupGrant(PermAgentStop, `{"peer":["p2"]}`, db.GrantAdds)
		return out
	}
	other := ActionContext{RemotePeer: "p2"}
	assert.True(t, verdictAllows(resolveRemotePermissionVerdictFrom(src(db.GrantAdds), PermAgentStop), other))
	assert.False(t, verdictAllows(resolveRemotePermissionVerdictFrom(src(db.GrantInstead), PermAgentStop), other))
	assert.False(t, verdictAllows(resolveRemotePermissionVerdictFrom(src(db.GrantRuleUnset), PermAgentStop), other))
}

// What the listing says that counts is what the gate counts.
func TestGrantRule_TheListOfSourcesAgreesWithTheGate(t *testing.T) {
	setupTestDB(t)
	slug, umbrella := ruleSlugs(t)
	defaults := map[bool]map[string]bool{false: {}, true: {slug: true}}
	eachRuleCase([]db.GrantRule{db.GrantRuleUnset, db.GrantAdds}, true, func(c ruleCase) {
		src := c.sources(slug, umbrella)
		src.groupRows = map[string][]db.AgentGroupPermission{}
		for i, scope := range c.groups {
			src.groupRows[slug] = append(src.groupRows[slug], db.AgentGroupPermission{GroupName: "g", Slug: slug, ScopeJSON: scope, Rule: c.groupRules[i]})
		}
		for _, scope := range c.umbrellaGroup {
			src.groupRows[umbrella] = append(src.groupRows[umbrella], db.AgentGroupPermission{GroupName: "g", Slug: umbrella, ScopeJSON: scope})
		}
		sources := permissionSourcesOf(src, slug, defaults[c.byDefault], "", nil)
		v := resolveEffectivePermissionVerdictFrom(localPermissionSources(src), slug, c.byDefault, false)
		for _, actx := range ruleActions {
			listed := slices.ContainsFunc(sources, func(s permissionSource) bool {
				return s.Effect == db.PermEffectGrant && !s.HeldBack && !s.Unreadable &&
					(len(s.Scope) == 0 || permissionScopeSatisfied("", s.Scope, actx))
			})
			if listed != verdictAllows(v, actx) {
				t.Fatalf("%s, action %+v: listed %v, sources %+v, verdict %+v", c, actx, listed, sources, v)
			}
		}
	})
}

// ChatOwnLimitForTest is how many channels in no group the agent may have made.
func ChatOwnLimitForTest(conv string) (int, error) {
	cfg, err := config.Load()
	if err != nil {
		return 0, err
	}
	n, _, err := chatOwnLimit(httptest.NewRequest(http.MethodGet, "/", nil), chatCaller{kind: chatAgentHere, Conv: conv}, nil, cfg)
	if err != nil {
		return 0, err
	}
	return *n, nil
}

// When an own grant is replaced or taken away, what is judged beside it is what the agent may
// do afterwards and could not before: nothing is left out, and nothing is named that brings
// nothing. For each pair of own entries, beside all that groups, the defaults and an umbrella
// give, on this node, on a peer and on one with unrestricted trust. To take a deny away is not
// part of it.
func TestGrantRule_WhatAChangeLetsThroughIsTheDifference(t *testing.T) {
	setupTestDB(t)
	slug, umbrella := ruleSlugs(t)
	const free = "p-free"
	require.NoError(t, db.TrustFederationPeer(db.FederationPeer{InstanceID: free, PubKey: []byte("k"), Label: free, TrustLevel: db.FederationTrustUnrestricted}))
	require.True(t, db.FederationPeerUnrestricted(free))
	actions := append(slices.Clone(ruleActions), ActionContext{RemotePeer: "p1"}, ActionContext{RemotePeer: "p2"}, ActionContext{RemotePeer: free})
	allowed := func(src permSources, byDefault bool, actx ActionContext) bool {
		if actx.RemotePeer != "" {
			return verdictAllows(resolveRemotePermissionVerdictForActionFrom(nil, src, slug, actx), actx)
		}
		return verdictAllows(resolveEffectivePermissionVerdictFrom(localPermissionSources(src), slug, byDefault, false), actx)
	}
	covers := func(raw string, actx ActionContext) bool {
		if raw == "" {
			return actx.RemotePeer == "" || actx.RemotePeer == free
		}
		return scopeAllows(raw, actx)
	}
	var owns []*overridePermSource
	var beside []ruleCase
	eachRuleCase([]db.GrantRule{db.GrantRuleUnset, db.GrantAdds}, true, func(c ruleCase) {
		if len(c.sudo) > 0 {
			return
		}
		if len(c.groups) == 0 && !c.byDefault && c.umbrella == nil && c.umbrellaGroup == nil {
			owns = append(owns, c.own)
		}
		if c.own == nil {
			beside = append(beside, c)
		}
	})
	owns = append(owns, &overridePermSource{Effect: db.PermEffectGrant, ScopeJSON: `{"peer":["p2"]}`, Rule: db.GrantAdds},
		&overridePermSource{Effect: db.PermEffectGrant, ScopeJSON: `{"group":["a","b"]}`},
		&overridePermSource{Effect: db.PermEffectGrant, ScopeJSON: `{"group":["a","b"]}`, Rule: db.GrantAdds})
	pairs, opening := 0, 0
	for _, byDefault := range []bool{false, true} {
		cfg := &config.Config{Agent: &config.AgentConfig{DefaultPermissions: []string{}}}
		if byDefault {
			cfg.Agent.DefaultPermissions = []string{slug}
		}
		require.NoError(t, config.Save(cfg))
		for _, c := range beside {
			if c.byDefault != byDefault {
				continue
			}
			may := make([][]bool, len(owns))
			sources := make([]permSources, len(owns))
			for i, own := range owns {
				c.own = own
				sources[i] = c.sources(slug, umbrella)
				for _, actx := range actions {
					may[i] = append(may[i], allowed(sources[i], byDefault, actx))
				}
			}
			for i, before := range owns {
				for j, after := range owns {
					if before == nil || after != nil && after.Effect == db.PermEffectDeny {
						continue
					}
					var next []string
					if after != nil {
						next = []string{after.ScopeJSON}
					}
					opens := openedGrants(cfg, sources[i], sources[j], slug, next)
					pairs++
					useful := map[conferredGrant]bool{}
					for k, actx := range actions {
						if !may[j][k] || may[i][k] {
							continue
						}
						judged := after != nil && covers(after.ScopeJSON, actx)
						for _, grant := range opens {
							if covers(grant.Scope, actx) {
								judged, useful[grant] = true, true
							}
						}
						if !judged {
							c.own = before
							t.Fatalf("%s, then own=%+v: %+v is allowed now, and only %+v judged", c, after, actx, opens)
						}
					}
					if len(opens) > 0 {
						opening++
					}
					for _, grant := range opens {
						if _, err := permissionScopeForEval(grant.Scope); err == nil && !useful[grant] {
							c.own = before
							t.Fatalf("%s, then own=%+v: %+v is judged and brings nothing", c, after, grant)
						}
					}
				}
			}
		}
	}
	require.Greater(t, pairs, 10000)
	require.Greater(t, opening, 1000)
	require.Greater(t, pairs-opening, 1000)
}

// The same for the rows of a group, that of the permission and that of its umbrella, which one
// save changes: what a member may do then and could not before is judged as an added grant, or
// as what a row held back.
func TestGrantRule_WhatAGroupsChangeLetsThroughIsJudged(t *testing.T) {
	setupTestDB(t)
	slug, umbrella := ruleSlugs(t)
	const free = "p-free"
	require.NoError(t, db.TrustFederationPeer(db.FederationPeer{InstanceID: free, PubKey: []byte("k"), Label: free, TrustLevel: db.FederationTrustUnrestricted}))
	actions := append(slices.Clone(ruleActions), ActionContext{RemotePeer: "p1"}, ActionContext{RemotePeer: "p2"}, ActionContext{RemotePeer: free})
	covers := func(raw string, actx ActionContext) bool {
		if raw == "" {
			return actx.RemotePeer == "" || actx.RemotePeer == free
		}
		return scopeAllows(raw, actx)
	}
	var sets [][]db.PermissionGrant
	var own []*db.PermissionGrant
	for _, scope := range []string{"", ruleScopeA, ruleScopeB, `{"group":["a","b"]}`, ruleScopePeer, `{"peer":["p2"]}`} {
		own = append(own, &db.PermissionGrant{Slug: slug, Scope: scope})
		if scope != "" {
			own = append(own, &db.PermissionGrant{Slug: slug, Scope: scope, Rule: db.GrantAdds})
		}
	}
	for _, row := range append(own, nil) {
		for _, above := range []*db.PermissionGrant{nil, {Slug: umbrella}, {Slug: umbrella, Scope: ruleScopeB}} {
			var set []db.PermissionGrant
			for _, grant := range []*db.PermissionGrant{row, above} {
				if grant != nil {
					set = append(set, *grant)
				}
			}
			sets = append(sets, set)
		}
	}
	pairs := 0
	for _, byDefault := range []bool{false, true} {
		cfg := &config.Config{Agent: &config.AgentConfig{DefaultPermissions: []string{}}}
		if byDefault {
			cfg.Agent.DefaultPermissions = []string{slug}
		}
		require.NoError(t, config.Save(cfg))
		allowed := func(set []db.PermissionGrant, actx ActionContext) bool {
			src := permSources{resolvable: true}
			for _, grant := range set {
				src.addGroupGrant(grant.Slug, grant.Scope, grant.Rule)
			}
			if actx.RemotePeer != "" {
				return verdictAllows(resolveRemotePermissionVerdictForActionFrom(nil, src, slug, actx), actx)
			}
			return verdictAllows(resolveEffectivePermissionVerdictFrom(localPermissionSources(src), slug, byDefault, false), actx)
		}
		for _, before := range sets {
			var rows []db.AgentGroupPermission
			var had []conferredGrant
			for _, grant := range before {
				rows = append(rows, db.AgentGroupPermission{Slug: grant.Slug, ScopeJSON: grant.Scope, Rule: grant.Rule})
				had = append(had, conferredGrant{Slug: grant.Slug, Scope: grant.Scope})
			}
			for _, after := range sets {
				var gives []conferredGrant
				for _, grant := range after {
					gives = append(gives, conferredGrant{Slug: grant.Slug, Scope: grant.Scope})
				}
				opens, err := groupHeldBackGrants(nil, rows, after)
				require.NoError(t, err)
				pairs++
				judged := append(addedGrants(had, gives), opens...)
				for _, grant := range opens {
					if grant.Slug == slug && !slices.ContainsFunc(actions, func(actx ActionContext) bool {
						return covers(grant.Scope, actx) && allowed(after, actx) && !allowed(before, actx)
					}) {
						t.Fatalf("%+v, then %+v, default %v: %+v is judged and brings nothing", before, after, byDefault, grant)
					}
				}
				for _, actx := range actions {
					if allowed(after, actx) && !allowed(before, actx) &&
						!slices.ContainsFunc(judged, func(grant conferredGrant) bool { return covers(grant.Scope, actx) }) {
						t.Fatalf("%+v, then %+v, default %v: %+v is allowed now, and only %+v judged", before, after, byDefault, actx, judged)
					}
				}
			}
		}
	}
	require.Greater(t, pairs, 2000)
}

// A grant without a scope reaches no peer with restricted trust, and gives the config's number
// of channels in no group. What goes further is added.
func TestAddedGrants_BeyondOneWithoutAScope(t *testing.T) {
	setupTestDB(t)
	added := func(slug, was, is string) bool {
		return len(addedGrants([]conferredGrant{{Slug: slug, Scope: was}}, []conferredGrant{{Slug: slug, Scope: is}})) > 0
	}
	assert.True(t, added(PermMessageDirect, "", ruleScopePeer))
	assert.False(t, added(PermMessageDirect, ruleScopePeer, ruleScopePeer))
	assert.False(t, added(PermGroupsMembersSpawn, "", ruleScopeA))
	assert.True(t, added(PermChatChannelsCreateUngrouped, "", `{"max":["20"]}`))
	assert.False(t, added(PermChatChannelsCreateUngrouped, "", `{"max":["3"]}`))
	assert.False(t, added(PermChatChannelsCreate, "", `{"max":["20"]}`))
}
