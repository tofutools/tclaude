package agentd

import (
	"net/http"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// handOutPlan judges what one request gives by several items, before the first is written: a
// file with roles and profiles, a config bundle. The first run over the items collects what the
// caller may not give by itself, so that the operator is asked once for all of it (ask). The
// second run lets through what was approved then, and nothing else. A nil plan asks for nothing.
type handOutPlan struct {
	refusal  *spawnFailure // the first of them
	says     []string
	approved []string
	dry      bool // for a popup that says what the request would give; nothing is written
}

// open says whether something was collected that needs the operator.
func (p *handOutPlan) open() bool { return p != nil && p.refusal != nil }

// stops says whether the run ends before the first write.
func (p *handOutPlan) stops() bool { return p.open() || p != nil && p.dry }

// collect is what to answer an item's refusal with: nil when it was approved, or is collected.
func (p *handOutPlan) collect(refusal *spawnFailure, says string) *spawnFailure {
	switch {
	case refusal == nil || p != nil && slices.Contains(p.approved, says):
		return nil
	case p != nil && len(p.approved) > 0 && refusal.Status == http.StatusForbidden:
		return &spawnFailure{http.StatusConflict, "changed",
			"what this gives was changed after it was approved, ask again: " + refusal.Msg}
	case p == nil || p.approved != nil || refusal.Status != http.StatusForbidden:
		return refusal
	}
	if p.refusal == nil {
		p.refusal = refusal
	}
	if !slices.Contains(p.says, says) {
		p.says = append(p.says, says)
	}
	return nil
}

// role is collect for a role, with the refusal of roleConferralFailure.
func (p *handOutPlan) role(refusal *spawnFailure, before, after *db.Role) *spawnFailure {
	if refusal == nil {
		return nil
	}
	return p.collect(refusal, sayRole(before, after))
}

// profile is collect for a spawn profile, with the refusal of profileEditFailure. reach is whom
// it gives its rights. Relaunch rows are not the operator's to give by a popup.
func (p *handOutPlan) profile(refusal *spawnFailure, caller string, before, after *db.SpawnProfile, reach string) *spawnFailure {
	if refusal == nil || p == nil || profileRelaunchRowsFailure(caller, before, after, "") != nil {
		return refusal
	}
	says, err := sayProfile(before, after, reach)
	if err != nil {
		return &spawnFailure{http.StatusInternalServerError, "io", err.Error()}
	}
	return p.collect(refusal, says)
}

// left is what a warning says of an item that is left out for refusal.
func (p *handOutPlan) left(refusal *spawnFailure, askable bool) string {
	if p == nil && askable && refusal.Status == http.StatusForbidden {
		return refusal.Msg + " (an import with --ask-human asks the human for it)"
	}
	return refusal.Msg
}

// ask has the operator approve what was collected. It answers the request when they don't.
func (p *handOutPlan) ask(w http.ResponseWriter, r *http.Request, caller string) bool {
	before := r.Context()
	if !askToHandOut(w, r, caller, PermPermissionsGrant, p.refusal, strings.Join(p.says, "\n")) {
		return false
	}
	// The approval is for what was collected, by approved. As a mark on the request it would
	// pass any later gate for the permission as well.
	*r = *r.WithContext(before)
	p.refusal, p.approved, p.says = nil, p.says, nil
	return true
}

// settle ends the collecting: whatever was not approved is refused from here on.
func (p *handOutPlan) settle() {
	if p.approved == nil {
		p.approved = []string{}
	}
}

// runHandOutPlan runs what a request does with a plan, and once more when the operator has
// approved what the first run collected; run writes nothing while the plan is open. answered
// says that the request has its answer.
func runHandOutPlan(w http.ResponseWriter, r *http.Request, caller string, run func(*handOutPlan) *spawnFailure) (fail *spawnFailure, answered bool) {
	plan := &handOutPlan{}
	fail = run(plan)
	if !plan.open() || fail != nil && fail != plan.refusal {
		return fail, false // also when it could not go on after a yes
	}
	if !plan.ask(w, r, caller) {
		return nil, true
	}
	return run(plan), false
}

// withRoleGrants is a profile that is not stored yet, with the grants of the roles that it
// names as its own, where its own say nothing: to judge it as it will be. role finds a role that
// may not be stored either.
func withRoleGrants(p *db.SpawnProfile, refs []string, role func(name string) (*db.Role, error)) (*db.SpawnProfile, error) {
	is := *p
	is.RoleRef, is.RoleRefs = "", nil
	is.PermissionOverrides = map[string]db.PermissionOverride{}
	for _, ref := range refs {
		found, err := role(ref)
		if err != nil {
			return nil, err
		}
		if found == nil {
			continue
		}
		for _, grant := range found.Permissions {
			is.PermissionOverrides[grant.Slug] = db.PermissionOverride{Effect: db.PermEffectGrant, Scope: grant.Scope}
		}
	}
	for slug, override := range p.PermissionOverrides {
		is.PermissionOverrides[slug] = override
	}
	return &is, nil
}

// profileRefs are the roles that a profile names.
func profileRefs(p spawnProfileJSON) []string {
	if len(p.RoleRefs) == 0 && p.RoleRef != "" {
		return []string{p.RoleRef}
	}
	return cleanRoleRefs(p.RoleRefs)
}
