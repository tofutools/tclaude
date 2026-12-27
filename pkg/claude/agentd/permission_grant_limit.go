package agentd

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// grantLimitNote says that the number of a grant that adds limits nothing, since
// the agent has as much or more of slug from its groups or the defaults. It is ""
// when the number counts, and for a grant that holds back.
func grantLimitNote(target *resolvedTarget, slug string, grant db.PermissionOverride) string {
	scope, err := permissionScopeForEval(grant.Scope)
	if err != nil || target.Sentinel || len(scope[ScopeDimMax]) == 0 || grant.Rule.HoldsBack(grant.Scope) {
		return ""
	}
	number := permissionScopeCount(scope[ScopeDimMax][0])
	elsewhere := func(scope PermissionScope) PermissionScope {
		rest := clonePermissionScope(scope)
		delete(rest, ScopeDimMax)
		return rest
	}
	state, err := snapshotPermissions()
	if err != nil {
		return ""
	}
	defaults := map[string]bool{}
	for _, name := range state.Defaults {
		defaults[name] = true
	}
	src := loadPermSources(target.Key)
	src.sudo = nil
	overrides := map[string]overridePermSource{}
	for key, override := range src.override {
		if key != slug {
			overrides[key] = override
		}
	}
	src.override = overrides

	most, unlimited := 0, false
	var names, groups []string // who gives the most, and the groups that it is for, if not for all of the grant
	for _, source := range permissionSourcesOf(src, slug, defaults, target.Key, nil) {
		name := ""
		switch permSource(source.Source) {
		case permSourceGroup:
			name = "the group " + source.Group
		case permSourceDefault:
			name = "the defaults"
		case permSourceOverride:
			name = "its own grant of " + source.Slug
		}
		if name == "" || source.HeldBack || source.Unreadable || source.Effect != db.PermEffectGrant {
			continue
		}
		var only []string
		if !permissionScopeCovers(elsewhere(source.Scope), elsewhere(scope)) {
			// A grant for some of the groups alone, beside one for more.
			if only = source.Scope[ScopeDimGroup]; len(only) == 0 || len(elsewhere(source.Scope)) != 1 {
				continue
			}
			if own := scope[ScopeDimGroup]; len(own) > 0 {
				only = slices.DeleteFunc(slices.Clone(only), func(group string) bool { return !slices.Contains(own, group) })
				if len(only) == 0 {
					continue
				}
			}
		}
		count, none := 0, len(source.Scope[ScopeDimMax]) == 0
		if !none {
			count = permissionScopeCount(source.Scope[ScopeDimMax][0])
		} else if slug == PermChatChannelsCreateUngrouped {
			// Here a grant without a number has the config's.
			cfg, _ := config.LoadShared()
			count, none = cfg.ChatMaxChannelsPerAgent(), false
		}
		if !none && count < number || unlimited && !none || !unlimited && !none && count < most {
			continue
		}
		if none != unlimited || count != most {
			names, groups = nil, nil
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
		if groups = append(groups, only...); len(only) == 0 {
			groups = append(groups, "")
		}
		most, unlimited = count, none
	}
	if len(names) == 0 {
		return ""
	}
	who, much, where := target.ConvTitle, fmt.Sprint(most), ""
	if who == "" {
		who = "The agent"
	}
	if unlimited {
		much = "any number"
	}
	if !slices.Contains(groups, "") {
		slices.Sort(groups)
		where = " in " + joinAnd(slices.Compact(groups))
	}
	return fmt.Sprintf("%s may already make %s%s through %s, so this limits nothing%s.", who, much, where, joinAnd(names),
		map[bool]string{true: " there"}[where != ""])
}

// limitHoldHint is how to make the number of a grant count, on the command line.
func limitHoldHint(target *resolvedTarget, scope PermissionScope) string {
	who := target.ConvTitle
	if who == "" {
		who = "the agent"
	}
	return fmt.Sprintf(" To hold %s to %s: --instead", who, scope[ScopeDimMax][0])
}

// handleDashboardPermissionLimit answers what the permission editor says beside a
// number that is typed for an agent (grantLimitNote): GET with conv, slug, scope
// and the rule that the save would send.
func handleDashboardPermissionLimit(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	q := r.URL.Query()
	slug := q.Get("slug")
	scope, err := canonicalPermissionScopeForSlug(slug, q.Get("scope"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}
	rule, err := parseGrantRule(q.Get("rule"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_rule", err.Error())
		return
	}
	target, err := resolveTarget(strings.TrimSpace(q.Get("conv")))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	stored, err := ownRow(target, slug)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	grant := db.PermissionOverride{Effect: db.PermEffectGrant, Scope: scope, Rule: ruleAfter(stored, scope, rule)}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"says": grantLimitNote(target, slug, grant)})
}
