package agentd

import (
	"slices"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// permissionSource is one place that gives an agent a permission, or denies it.
type permissionSource struct {
	// Source is a permSource: "sudo", "override" (its own), "group", "default",
	// "owner", "member" or "link".
	Source string `json:"source"`
	// Slug is the umbrella permission that it gives, when that is not the slug
	// itself.
	Slug string `json:"slug,omitempty"`
	// Group is the group whose grant it is.
	Group  string          `json:"group,omitempty"`
	Effect string          `json:"effect"` // "grant" or "deny"
	Scope  PermissionScope `json:"scope,omitempty"`
	// Unreadable marks a scope that this build cannot read. It gives nothing.
	Unreadable bool `json:"unreadable,omitempty"`
	// Rule is the stored db.GrantRule beside a scope, and HoldsBack what it
	// means: the grant takes the place of what is below it.
	Rule      db.GrantRule `json:"rule,omitempty"`
	HoldsBack bool         `json:"holds_back,omitempty"`
	// HeldBack marks a source that does not count, because of a deny or a grant
	// that holds back.
	HeldBack bool `json:"held_back,omitempty"`
	// Until is the end of a sudo grant.
	Until string `json:"until,omitempty"`
}

// permissionSourcesFor lists for each slug all that speaks for or against it,
// highest first. What counts is read off the gate's resolver.
func permissionSourcesFor(state permissionsState, convID string, ownerImplied ownerImpliedTier) map[string][]permissionSource {
	return permissionSourcesFrom(state, loadPermSources(convID), convID, ownerImplied)
}

func permissionSourcesFrom(state permissionsState, src permSources, convID string, ownerImplied ownerImpliedTier) map[string][]permissionSource {
	defaults := defaultSlugSet(state)
	out := map[string][]permissionSource{}
	for _, slug := range candidatePermissionSlugs(state, convID, ownerImplied, src) {
		if sources := permissionSourcesOf(src, slug, defaults, convID, ownerImplied); len(sources) > 0 {
			out[slug] = sources
		}
	}
	return out
}

func defaultSlugSet(state permissionsState) map[string]bool {
	defaults := map[string]bool{}
	for _, slug := range state.Defaults {
		defaults[slug] = true
	}
	return defaults
}

func permissionSourcesOf(src permSources, slug string, defaults map[string]bool, convID string, ownerImplied ownerImpliedTier) []permissionSource {
	type tier struct {
		source permSource
		slug   string
		peer   bool
	}
	counts := map[tier]bool{}
	count := func(v permVerdict, peer bool) {
		for _, t := range v.tiers() {
			if t.Resolution == permAllow {
				counts[tier{t.Source, t.Slug, peer}] = true
			}
		}
	}
	// Grants for a peer and those for this node hold only their own kind back.
	local := localPermissionSources(src)
	standing := local
	standing.sudo = nil
	verdict := resolveEffectivePermissionVerdictFrom(local, slug, defaults[slug], defaults[permissionUmbrellaFor(slug)])
	count(verdict, false)
	// An umbrella without a scope answers for the slug's own grants too.
	count(resolvePermissionVerdictFrom(standing, slug, defaults[slug]), false)
	denied := verdict.standing().Resolution == permDeny
	// Below a grant without a scope nothing more is needed, but nothing is held back.
	if own := standing.override[slug]; own.Effect == db.PermEffectGrant && own.ScopeJSON == "" {
		under := standing
		under.override = nil
		count(resolvePermissionVerdictFrom(under, slug, defaults[slug]), false)
	}
	if slices.Contains(standing.group[slug], "") && counts[tier{permSourceGroup, slug, false}] && defaults[slug] {
		counts[tier{permSourceDefault, slug, false}] = true
	}
	if exact := resolvePermissionVerdictFrom(standing, slug, defaults[slug]); contextFreeResolution(exact) == permAllow {
		if up := permissionUmbrellaFor(slug); up != "" {
			count(resolveEffectivePermissionVerdictFrom(standing, up, defaults[up], false), false)
		}
	}

	var out []permissionSource
	add := func(kind permSource, of, raw string, row permissionSource) {
		scope, err := permissionScopeForEval(raw)
		row.Source, row.Unreadable = string(kind), err != nil
		if len(scope) > 0 {
			row.Scope = scope
		}
		if of != slug {
			row.Slug = of
		}
		if row.Effect == "" {
			row.Effect = db.PermEffectGrant
			row.HeldBack = row.HeldBack || kind != permSourceSudo && !counts[tier{kind, of, len(scope[ScopeDimPeer]) != 0}]
		}
		out = append(out, row)
	}
	umbrella := permissionUmbrellaFor(slug)
	for of, seen := slug, map[string]bool{}; of != "" && !seen[of]; of = permissionUmbrellaFor(of) {
		seen[of] = true
		if !denied {
			count(resolveRemotePermissionVerdictFrom(src, of), true)
		}
		for _, grant := range src.sudo[of] {
			add(permSourceSudo, of, grant.ScopeJSON, permissionSource{Until: rfc3339(grant.Until)})
		}
		if own, ok := src.override[of]; ok {
			row := permissionSource{}
			if own.Effect == db.PermEffectDeny {
				row.Effect = own.Effect
			} else {
				row.Rule = own.Rule
				row.HoldsBack = own.Rule.HoldsBack(own.ScopeJSON) || src.externalSteward && own.ScopeJSON != ""
			}
			add(permSourceOverride, of, own.ScopeJSON, row)
		}
		for _, grant := range src.groupRows[of] {
			add(permSourceGroup, of, grant.ScopeJSON, permissionSource{Group: grant.GroupName,
				Rule: grant.Rule, HoldsBack: grant.Rule.HoldsBack(grant.ScopeJSON)})
		}
		if defaults[of] && (of == slug || of == umbrella) {
			add(permSourceDefault, of, "", permissionSource{})
		}
	}
	// What the agent is, not what it is granted: only a deny takes it away.
	structural := func(kind permSource, scope PermissionScope) {
		out = append(out, permissionSource{Source: string(kind), Effect: db.PermEffectGrant, Scope: scope, HeldBack: denied})
	}
	if entry, ok := ownerImplied[slug]; ok && entry.confers() {
		if entry.Unrestricted {
			structural(permSourceOwner, nil)
		} else {
			for _, scope := range entry.Scopes {
				structural(permSourceOwner, scope)
			}
		}
	}
	if memberImpliedForAgent(convID, slug) {
		structural(permSourceMember, nil)
	}
	if slug == PermAgentsStatusRead {
		var peers []string
		for _, link := range linkDerivedStatusReads(convID) {
			peers = append(peers, link.Peer+"/"+link.RemoteGroupName)
		}
		if slices.Sort(peers); len(peers) > 0 {
			structural(permSourceLink, PermissionScope{ScopeDimPeer: peers})
		}
	}
	return out
}

// otherSources names what counts beside the agent's own grant, or for held what
// it holds back: `group "webshop"`, "the defaults".
func otherSources(sources []permissionSource, held bool) []string {
	var out []string
	for _, source := range sources {
		name := ""
		switch permSource(source.Source) {
		case permSourceGroup:
			name = "group " + source.Group
		case permSourceDefault:
			name = "the defaults"
		}
		if name != "" && source.HeldBack == held && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}
