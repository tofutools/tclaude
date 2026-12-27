package agentd

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// permissionSourcesBodyMax bounds a draft of the permission editor.
const permissionSourcesBodyMax = 256 << 10

// handleDashboardPermissionSources answers what an agent may do and where each
// permission comes from, for the permission editor. The body is that of POST
// /api/permissions, with only the rows that the draft changes: the answer is how
// it is after such a save, and nothing is written. Without overrides it is how it
// is now.
func handleDashboardPermissionSources(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	var body struct {
		Conv      string                     `json:"conv"`
		Overrides map[string]string          `json:"overrides"`
		Scopes    map[string]json.RawMessage `json:"scopes"`
		Rules     map[string]string          `json:"rules"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, permissionSourcesBodyMax)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	target, err := resolveAgentTarget(body.Conv)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	state, err := snapshotPermissions()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	src, err := loadPermSourcesWithReadPolicy(target.Key, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if !src.resolvable {
		writeError(w, http.StatusConflict, "not_active", "this agent is retired, so it may do nothing")
		return
	}
	for slug, effect := range body.Overrides {
		stored := src.override[slug]
		switch effect {
		case "default":
			delete(src.override, slug)
		case db.PermEffectDeny:
			src.override[slug] = overridePermSource{Effect: effect}
		case db.PermEffectGrant:
			scope := ""
			if stored.Effect == db.PermEffectGrant {
				scope = stored.ScopeJSON
			}
			if given, ok := body.Scopes[slug]; ok {
				if scope, err = canonicalPermissionScopeForSlug(slug, string(given)); err != nil {
					writeError(w, http.StatusBadRequest, "invalid_scope", slug+": "+err.Error())
					return
				}
			}
			rule, err := parseGrantRule(body.Rules[slug])
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_rule", slug+": "+err.Error())
				return
			}
			before := db.PermissionOverride{Effect: stored.Effect, Scope: stored.ScopeJSON, Rule: stored.Rule}
			src.override[slug] = overridePermSource{Effect: effect, ScopeJSON: scope, Rule: ruleAfter(before, scope, rule)}
		default:
			writeError(w, http.StatusBadRequest, "invalid_effect", slug+": want grant, deny or default")
			return
		}
	}
	groups := []string{}
	if rows, err := db.ListGroupsForConv(target.Key); err == nil {
		for _, g := range rows {
			if !g.IsArchived() {
				groups = append(groups, g.Name)
			}
		}
	}
	sort.Strings(groups)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"sources":      permissionSourcesFrom(state, src, target.Key, ownerImpliedSlugsFor(target.Key)),
		"groups":       groups,
		"owned_groups": append([]string{}, ownedGroupNamesFor(target.Key)...),
	})
}

// heldBackRow is a grant with a scope from before grants added up that keeps
// something from counting: an agent's own, or a group's.
type heldBackRow struct {
	Conv    string          `json:"conv,omitempty"`
	AgentID string          `json:"agent_id,omitempty"`
	Title   string          `json:"title,omitempty"`
	Group   string          `json:"group,omitempty"`
	Slug    string          `json:"slug"`
	Scope   PermissionScope `json:"scope"`
	// HoldsBack names what does not count for it: `group webshop`, `the defaults`.
	HoldsBack []string `json:"holds_back"`
}

// handleDashboardPermissionsHeldBack lists the grants that hold something back
// since the update, for Access. One that somebody chose to hold back is not in it,
// nor one that nothing stands behind.
func handleDashboardPermissionsHeldBack(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	state, err := snapshotPermissions()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	defaults := defaultSlugSet(state)
	rows := []heldBackRow{}
	for conv, scopes := range state.Scopes {
		var src permSources
		loaded := false
		for slug, scope := range scopes {
			if state.Rules[conv][slug] != db.GrantRuleUnset {
				continue
			}
			if !loaded {
				src, loaded = loadPermSources(conv), true
			}
			if held := otherSources(permissionSourcesOf(src, slug, defaults, conv, nil), true); len(held) > 0 {
				rows = append(rows, heldBackRow{Conv: conv, AgentID: state.AgentIDs[conv], Title: state.Titles[conv], Slug: slug, Scope: scope, HoldsBack: held})
			}
		}
	}
	for name, scopes := range state.GroupScopes {
		g, err := db.GetAgentGroupByName(name)
		if err != nil || g == nil {
			continue
		}
		grants, err := db.ListAgentGroupPermissionRows(g.ID)
		if err != nil {
			continue
		}
		// What each member has of this group and the defaults alone.
		src := permSources{resolvable: true}.withGroupRows(g, grants)
		src.groupRows = map[string][]db.AgentGroupPermission{}
		for _, grant := range grants {
			grant.GroupName = name
			src.groupRows[grant.Slug] = append(src.groupRows[grant.Slug], grant)
		}
		for slug, scope := range scopes {
			if state.GroupRules[name][slug] != db.GrantRuleUnset {
				continue
			}
			if held := otherSources(permissionSourcesOf(src, slug, defaults, "", nil), true); len(held) > 0 {
				rows = append(rows, heldBackRow{Group: name, Slug: slug, Scope: scope, HoldsBack: held})
			}
		}
	}
	key := func(row heldBackRow) string {
		return strings.Join([]string{row.Group, strings.ToLower(row.Title), row.Conv, row.Slug}, "\x00")
	}
	sort.Slice(rows, func(i, j int) bool { return key(rows[i]) < key(rows[j]) })
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"rows": rows})
}
