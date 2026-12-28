package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// The popup for a grant, a new owner or member, and a change of what a group gives starts with
// which rights, and who gets them. That is read from the request the way its handler reads it:
// into the same type, with the same decoder, and through the same clean-up. A request that a
// reader could take for something else than the handler does, by a field that the handler
// doesn't know or one that is there twice, gets no popup.

// ownerBody, memberBody and moveBody are the bodies of a new owner, a new member and a move.
type ownerBody struct {
	Conv string `json:"conv"`
}
type memberBody struct {
	Conv  string `json:"conv"`
	Role  string `json:"role,omitempty"`
	Descr string `json:"descr,omitempty"`
}
type moveBody struct {
	To              string `json:"to"`
	KeepSandbox     bool   `json:"keep_sandbox,omitempty"`
	KeepEnvironment bool   `json:"keep_environment,omitempty"`
	KeepPermissions bool   `json:"keep_permissions,omitempty"`
}

// rightsSummary collects what a popup says first.
type rightsSummary struct {
	shown *shownRights
	named string // the group or member in the path; for a grant, what is done
	from  string // the group that a member is moved out of
	lines []string
}

// rightsRoute is how the body of a request that can give rights is read, and said.
type rightsRoute struct {
	summary rightsSummary
	say     func(s *rightsSummary, raw []byte) error
	most    int    // how large its body can be, 0 for maxApprovalRestoreBody
	noBody  string // what the handler takes a request without a body for, "" when it refuses one
}

// routeOf reads the body into a T, as the handler does, and has say put it in words.
func routeOf[T any](named string, say func(*rightsSummary, *T) error) *rightsRoute {
	return &rightsRoute{summary: rightsSummary{named: named}, say: func(s *rightsSummary, raw []byte) error {
		var body T
		if err := decodeClearly(raw, &body); err != nil {
			return err
		}
		return say(s, &body)
	}}
}

// fileOf is routeOf for a file that is imported. One from another version can have fields that
// this one doesn't know: they do nothing here, and the handler takes such a file too.
// Its items are counted before it is decoded, as an empty one takes a few bytes here and many
// hundred in memory.
func fileOf[T any](named string, say func(*rightsSummary, *T) error) *rightsRoute {
	return &rightsRoute{summary: rightsSummary{named: named}, say: func(s *rightsSummary, raw []byte) error {
		key, err := repeatedKey(raw)
		if err != nil {
			return errUnclearRequest{clipRunes(err.Error(), 200)}
		}
		if key != "" {
			return errUnclearRequest{"it has the field " + quoted(key) + " twice"}
		}
		if moreItemsThan(raw, maxFileItems) {
			return errUnclearRequest{"it has too many items"}
		}
		var body T
		if err := json.Unmarshal(raw, &body); err != nil {
			return errUnclearRequest{clipRunes(err.Error(), 200)}
		}
		return say(s, &body)
	}}
}

const maxFileItems = 50_000

// moreItemsThan says whether raw has more than most JSON tokens.
func moreItemsThan(raw []byte, most int) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	for n := 0; ; n++ {
		if _, err := dec.Token(); err != nil {
			return false // the end, or what decoding refuses
		}
		if n >= most {
			return true
		}
	}
}

// rightsRouteOf is the route of a request that gives rights by its JSON body, nil for any
// other request. It goes by what the mux matched, so that no way of writing the path gets
// round it.
func rightsRouteOf(r *http.Request) *rightsRoute {
	group := r.PathValue("name")
	switch r.Pattern {
	case "/v1/permissions/grant":
		return routeOf("Permission", (*rightsSummary).grant)
	case "/v1/permissions/deny":
		return routeOf("Denies the permission", (*rightsSummary).deny)
	case "/v1/permissions/revoke":
		return routeOf("", (*rightsSummary).revoke)
	case "PATCH /v1/groups/{name}":
		return routeOf(group, (*rightsSummary).group)
	case "POST /v1/groups/{name}/owners":
		return routeOf(group, (*rightsSummary).owner)
	case "POST /v1/groups/{name}/members":
		return routeOf(group, (*rightsSummary).member)
	case "POST /v1/groups/{name}/members/{conv}/move":
		route := routeOf(r.PathValue("conv"), (*rightsSummary).move)
		route.summary.from = group
		return route
	case "POST /v1/groups/{name}/spawn":
		route := routeOf(group, func(s *rightsSummary, body *agentwire.SpawnRequest) error { return s.spawn(r, body) })
		route.noBody = "{}"
		return route
	case "POST /v1/scribe":
		return routeOf("", (*rightsSummary).scribe)
	case "/v1/roles", "/v1/roles/{name}":
		if r.Method == http.MethodPost || r.Method == http.MethodPatch {
			return routeOf(r.PathValue("name"), (*rightsSummary).role)
		}
	case "/v1/spawn-profiles", "/v1/spawn-profiles/{name}":
		if r.Method == http.MethodPost || r.Method == http.MethodPatch {
			return routeOf(r.PathValue("name"), (*rightsSummary).profile)
		}
	case "POST /v1/spawn-profiles/import":
		return fileOf("", func(s *rightsSummary, body *profileImportRequest) error {
			err := s.planned(r, func(caller string, plan *handOutPlan) *spawnFailure {
				_, fail := importProfiles(caller, profileImportRequestEnvelope(*body), body.Decisions, plan)
				return fail
			})
			var names []string
			for _, p := range body.Profiles {
				names = append(names, "profiles/"+p.Name)
			}
			s.has(names)
			return err
		})
	case "POST /v1/templates/import":
		return fileOf("", func(s *rightsSummary, body *templateExportEnvelope) error { return s.template(r, *body) })
	case "POST /v1/starters/{name}/install":
		route := routeOf(group, func(s *rightsSummary, _ *struct{}) error {
			starter, err := getStarter(s.named)
			if err != nil || starter == nil {
				return errUnclearRequest{"there is no starter " + quoted(s.named)}
			}
			return s.template(r, starter.Envelope)
		})
		route.noBody = "{}"
		return route
	case "POST /v1/config-bundle/import":
		route := fileOf("", func(s *rightsSummary, body *configBundleRequest) error { return s.bundle(r, *body) })
		route.most = maxBundleRequest
		return route
	case "POST /v1/library/rename":
		return routeOf("", (*rightsSummary).rename)
	}
	return nil
}

// facts says which rights the request gives and who gets them, "" for none.
func (route *rightsRoute) facts(r *http.Request, raw []byte) (string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		if raw = []byte(route.noBody); len(raw) == 0 {
			return "", nil
		}
	}
	s := route.summary
	s.shown = &shownRights{}
	*r = *r.WithContext(context.WithValue(r.Context(), shownRightsKey{}, s.shown))
	if err := route.say(&s, raw); err != nil {
		return "", err
	}
	s.shown.named = len(s.lines) > 0
	return strings.Join(s.lines, "\n"), nil
}

// errUnclearRequest is a request that its popup could not show as what it does.
type errUnclearRequest struct{ why string }

func (e errUnclearRequest) Error() string {
	return "the operator cannot be asked about this request as it is: " + e.why
}

// plainSpawnRequest is agentwire.SpawnRequest without its own way of being decoded, which takes
// fields that nobody knows.
type plainSpawnRequest agentwire.SpawnRequest

// decodeClearly decodes raw as the handlers do, but refuses what a reader could take for
// something else: a field that is there twice or that the handler doesn't know, and more
// after the end.
func decodeClearly(raw []byte, body any) error {
	key, err := repeatedKey(raw)
	if err != nil {
		return errUnclearRequest{clipRunes(err.Error(), 200)}
	}
	if key != "" {
		return errUnclearRequest{"it has the field " + quoted(key) + " twice"}
	}
	strict := []any{body}
	if _, ok := body.(*agentwire.SpawnRequest); ok {
		strict = append(strict, &plainSpawnRequest{})
	}
	for _, into := range strict {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(into); err != nil {
			return errUnclearRequest{clipRunes(err.Error(), 200)}
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return errUnclearRequest{"there is more after the end of its JSON"}
		}
	}
	return nil
}

// add adds one line, and one alone, whatever is in it.
func (s *rightsSummary) add(format string, args ...any) {
	s.lines = append(s.lines, onOneLine(fmt.Sprintf(format, args...)))
}

func onOneLine(s string) string {
	return strings.Map(func(c rune) rune {
		if !unicode.IsPrint(c) {
			return ' '
		}
		return c
	}, s)
}

// list says a list of names, with their number when it is long.
func (s *rightsSummary) list(what string, names []string) {
	switch n := len(names); {
	case n > 20:
		s.add("%s (%d): %s", what, n, strings.Join(names, ", "))
	case n > 0:
		s.add("%s: %s", what, strings.Join(names, ", "))
	}
}

// maxShownScope is the longest scope that a popup shows: a longer one would hide what is
// below it.
const maxShownScope = 1000

// limit says what a permission is limited to.
func (s *rightsSummary) limit(slug string, scope PermissionScope) error {
	says := sayScope(scope)
	if len(says) > maxShownScope {
		return errUnclearRequest{"the scope of " + slug + " is too long to be shown"}
	}
	s.add("%s is limited to: %s", slug, says)
	return nil
}

// sayScope names each value of a scope in quotes: one can be any text, that of another limit
// too.
func sayScope(scope PermissionScope) string {
	var dims []string
	for _, dim := range slices.Sorted(maps.Keys(scope)) {
		values := make([]string, len(scope[dim]))
		for i, value := range scope[dim] {
			values[i] = strconv.Quote(value)
		}
		dims = append(dims, string(dim)+" "+strings.Join(values, " or "))
	}
	return strings.Join(dims, ", and ")
}

// ownRow is what an agent's own list says of slug, with no effect for nothing.
func ownRow(target *resolvedTarget, slug string) (db.PermissionOverride, error) {
	if target.Sentinel {
		return db.PermissionOverride{}, nil
	}
	rows, err := db.ListAgentPermissionOverrideRowsForConv(target.Key)
	for _, row := range rows {
		if row.Slug == slug {
			return row.Override(), err
		}
	}
	return db.PermissionOverride{}, err
}

// revoke says what taking the agent's own entry away does: of a deny, or of a grant with a
// limit, that can give it more.
func (s *rightsSummary) revoke(body *permissionsMutateReq) error {
	slug := strings.TrimSpace(body.Slug)
	agent := s.target(body.Target, true)
	target, err := resolveTarget(body.Target)
	if err != nil || target.Sentinel {
		s.add("Takes away the permission: %s", quoted(slug))
		s.add("Agent: %s", agent)
		return nil
	}
	if retired, err := agentIsRetired(target); err != nil || retired {
		return errUnclearRequest{retiredKeepsDenies}
	}
	own, err := ownRow(target, slug)
	if err != nil {
		return errUnclearRequest{"what the agent has cannot be read"}
	}
	effect, raw := own.Effect, own.Scope
	s.shown.row = &own
	switch {
	case effect == db.PermEffectDeny:
		s.add("Lifts the deny of the permission: %s", quoted(slug))
		s.add("Agent: %s", agent)
		return s.letsThrough(target, slug, noMore)
	case effect == "":
		s.add("Changes nothing: the agent has no grant or deny of its own of %s", quoted(slug))
		s.add("Agent: %s", agent)
	case own.Rule.HoldsBack(raw):
		// Its own grant took the place of what it has from elsewhere.
		s.add("Lifts the limit on the permission: %s", quoted(slug))
		s.add("Agent: %s", agent)
		if err := s.letsThrough(target, slug, noMore); err != nil {
			return err
		}
		scope, err := permissionScopeForEval(raw)
		if err != nil {
			return errUnclearRequest{"the limit that the agent has cannot be read"}
		}
		return s.limit("Its own grant, which goes,", scope)
	default:
		s.add("Takes away the agent's own grant of the permission: %s", quoted(slug))
		s.add("Agent: %s", agent)
		if err := s.letsThrough(target, slug, "What its groups, ownership or the default list give stays"); err != nil {
			return err
		}
		if raw != "" {
			scope, err := permissionScopeForEval(raw)
			if err != nil {
				return errUnclearRequest{"the limit that the agent has cannot be read"}
			}
			return s.limit("Its own grant, which goes,", scope)
		}
	}
	return nil
}

const retiredKeepsDenies = "the agent is retired and keeps what it is denied: reinstate it first"

func agentIsRetired(target *resolvedTarget) (bool, error) {
	if target.Sentinel {
		return false, nil
	}
	state, err := db.AgentState(target.Key)
	return state == db.AgentStateRetired, err
}

const noMore = "Its groups, ownership and the default list give it no more of this permission by that"

// letsThrough says what the agent gets when its own entry goes, or none.
func (s *rightsSummary) letsThrough(target *resolvedTarget, slug, none string) error {
	opens, err := heldBackGrants(target.Key, slug, nil)
	if err != nil {
		return errUnclearRequest{"what the agent has cannot be read"}
	}
	if len(opens) == 0 {
		s.add("%s", none)
		return nil
	}
	s.shown.opens = sayGrants(opens)
	s.add("It gets by that, from its groups, ownership or the default list:")
	for _, line := range strings.Split(s.shown.opens, "\n") {
		s.add("%s", line)
	}
	return nil
}

// shownRights is what the operator was shown and the handler then holds to. Its pointer goes
// into the request's context empty, and is filled in as the popup is written: what comes from
// the body stays out of the context itself.
type shownRights struct {
	named  bool                   // the popup said what the request gives
	asked  bool                   // the popup named an agent
	target string                 // who, by resolvedTarget.identity; "" when the name stood for nobody
	row    *db.PermissionOverride // what the agent had of its own when the operator was asked about a grant or a revoke
	limits map[string]string      // what a group's grants were limited to
	opens  string                 // what comes to count with it, as sayGrants has it
	birth  string                 // what new agents, or a new member, get, as sayBirth and sayJoin have it
}

type shownRightsKey struct{}

func shownRightsOf(r *http.Request) *shownRights {
	if shown, _ := r.Context().Value(shownRightsKey{}).(*shownRights); shown != nil {
		return shown
	}
	return &shownRights{}
}

// approvedOtherRow refuses a grant or a revoke when what it replaces is no longer what the operator was
// shown.
func approvedOtherRow(w http.ResponseWriter, r *http.Request, target *resolvedTarget, slug string) bool {
	shown := shownRightsOf(r).row
	if shown == nil {
		return false
	}
	own, err := ownRow(target, slug)
	if err == nil && *shown == own {
		return false
	}
	refuseChanged(w)
	return true
}

func refuseChanged(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "changed", "what the agent has was changed after this was approved; nothing was changed now, ask again")
}

// changedMeanwhile refuses to put next in place of own, or for nil to take own
// away, when the wait for the operator's answer was long enough for something to
// change: the agent's own entry, or what comes to count by it.
func changedMeanwhile(w http.ResponseWriter, target *resolvedTarget, slug string, own db.PermissionOverride, next *db.PermissionOverride, opens []conferredGrant) bool {
	if target.Sentinel {
		return false
	}
	now, err := ownRow(target, slug)
	var opensNow []conferredGrant
	if err == nil {
		opensNow, err = heldBackGrants(target.Key, slug, next)
	}
	if err == nil && now == own && (len(opensNow) == 0 || sayGrants(opensNow) == sayGrants(opens)) {
		return false
	}
	refuseChanged(w)
	return true
}

// deny says what is denied. It lets nothing through.
func (s *rightsSummary) deny(body *permissionsMutateReq) error {
	s.add("%s: %s", s.named, quoted(body.Slug))
	s.add("Agent: %s", s.target(body.Target, true))
	if target, err := resolveTarget(body.Target); err == nil && !target.Sentinel {
		own, err := ownRow(target, strings.TrimSpace(body.Slug))
		if err != nil {
			return errUnclearRequest{"what the agent has cannot be read"}
		}
		for _, note := range denyNotes(own) {
			s.add("%s", note)
		}
	}
	return nil
}

// denyNotes says what a deny takes the place of: a grant with a scope is gone then.
func denyNotes(replaced db.PermissionOverride) []string {
	if replaced.Effect != db.PermEffectGrant || replaced.Scope == "" {
		return nil
	}
	limit := "with a scope that this build cannot read"
	if scope, err := permissionScopeForEval(replaced.Scope); err == nil {
		limit = sayLimit(scope)
	}
	return []string{"It takes the place of the agent's own grant, " + limit + ". To take the deny back does not bring that grant back."}
}

func (s *rightsSummary) grant(body *permissionsMutateReq) error {
	s.add("%s: %s", s.named, quoted(body.Slug))
	s.add("Agent: %s", s.target(body.Target, true))
	scope, _, err := parsePermissionScope(body.Scope)
	if err != nil {
		return errUnclearRequest{clipRunes(err.Error(), 200)}
	}
	if len(scope) > 0 {
		if err := s.limit("It", scope); err != nil {
			return err
		}
	}
	return s.grantRule(body)
}

// grantRule says whether a grant with a scope adds to the rest that the agent has.
func (s *rightsSummary) grantRule(body *permissionsMutateReq) error {
	rule, err := parseGrantRule(body.Rule)
	if err != nil {
		return errUnclearRequest{clipRunes(err.Error(), 200)}
	}
	target, err := resolveTarget(body.Target)
	if err != nil || target.Sentinel {
		return nil // the handler says so
	}
	slug := strings.TrimSpace(body.Slug)
	own, err := ownRow(target, slug)
	if err != nil {
		return errUnclearRequest{"what the agent has cannot be read"}
	}
	s.shown.row = &own
	scope, _, err := parsePermissionScope(body.Scope)
	if err != nil {
		return errUnclearRequest{clipRunes(err.Error(), 200)}
	}
	raw, err := normalizePeerScopeForSlug(slug, scope)
	if err != nil {
		return nil // the handler says so
	}
	next := db.PermissionOverride{Effect: db.PermEffectGrant, Scope: raw, Rule: ruleAfter(own, raw, rule)}
	if next.Rule.HoldsBack(next.Scope) {
		s.add("It counts instead of what its groups or the default list give")
	} else if next.Scope != "" {
		s.add("It adds to what its groups or the default list give")
	}
	opens, err := heldBackGrants(target.Key, slug, &next)
	if err != nil {
		return errUnclearRequest{"what the agent has cannot be read"}
	}
	if len(opens) > 0 {
		s.shown.opens = sayGrants(opens)
		s.add("With it the agent gets what its own entry holds back now:")
		for _, line := range strings.Split(sayGrants(opens), "\n") {
			s.add("%s", line)
		}
	}
	return nil
}

func (s *rightsSummary) owner(body *ownerBody) error {
	s.add("Owner of the group: %s", quoted(s.named))
	s.add("Agent: %s", s.target(body.Conv, false))
	return nil
}

func (s *rightsSummary) member(body *memberBody) error {
	s.add("Member of the group: %s, with what its members have", quoted(s.named))
	s.add("Agent: %s", s.target(body.Conv, false))
	return s.joins(s.named)
}

// joins says what the members of a group have by it, now.
func (s *rightsSummary) joins(group string) error {
	g, err := db.GetAgentGroupByName(group)
	if err == nil && g == nil {
		return nil // the handler says so
	}
	var grants []conferredGrant
	if err == nil {
		grants, err = groupGrants(g)
	}
	if err != nil {
		return errUnclearRequest{"what the group gives cannot be read"}
	}
	if len(grants) > 0 {
		s.add("Its members have now:")
		for _, line := range strings.Split(sayGrants(grants), "\n") {
			s.add("%s", line)
		}
	}
	s.shown.birth = sayJoin(g, grants)
	return nil
}

func (s *rightsSummary) move(body *moveBody) error {
	s.add("Member of the group: %s, with what its members have", quoted(body.To))
	s.add("Agent: %s", s.target(s.named, false))
	s.add("Out of the group: %s", quoted(s.from))
	if body.KeepSandbox {
		s.add("It keeps the sandbox profile that it has from there")
	}
	if body.KeepEnvironment {
		s.add("It keeps the environment that it has from there")
	}
	return s.joins(body.To)
}

func (s *rightsSummary) group(body *groupUpdateBody) error {
	// All that it changes in a line each, and then the limits.
	type limited struct {
		slug  string
		scope PermissionScope
	}
	var limits []limited
	if body.Permissions != nil {
		grants, fail := normalizeBlueprintGrants(*body.Permissions)
		if fail != nil {
			return errUnclearRequest{clipRunes(fail.Msg, 200)}
		}
		s.add("For every member of the group %s, now and later, in place of what they have by it", quoted(s.named))
		g, rows, err := groupGrantRows(s.named)
		if err != nil {
			return errUnclearRequest{"what the group gives now cannot be read"}
		}
		had, stored := map[string]string{}, map[string]db.PermissionOverride{}
		for _, row := range rows {
			had[row.Slug] = row.ScopeJSON
			stored[row.Slug] = db.PermissionOverride{Effect: db.PermEffectGrant, Scope: row.ScopeJSON, Rule: row.Rule}
		}
		var next []db.PermissionGrant
		var adds, holds []string
		s.shown.limits = had
		names := make([]string, 0, len(grants))
		var unlimited []string
		for _, grant := range grants {
			names = append(names, grant.Slug)
			raw := grant.Scope
			if raw == "" && had[grant.Slug] != "" {
				// A bare name keeps the limit that is there; an empty one takes it away.
				if grant.ScopeSpecified {
					unlimited = append(unlimited, grant.Slug)
				} else {
					raw = had[grant.Slug]
				}
			}
			scope, err := permissionScopeForEval(raw)
			if err != nil {
				return errUnclearRequest{clipRunes(err.Error(), 200)}
			}
			rule := ruleAfter(stored[grant.Slug], raw, grant.Rule)
			next = append(next, db.PermissionGrant{Slug: grant.Slug, Scope: raw, Rule: rule})
			if len(scope) > 0 {
				limits = append(limits, limited{grant.Slug, scope})
				if rule.HoldsBack(raw) {
					holds = append(holds, grant.Slug)
				} else {
					adds = append(adds, grant.Slug)
				}
			}
		}
		if len(names) == 0 {
			names = []string{"none"}
		}
		s.list("Permissions", names)
		s.list("Without the limit that is there now", unlimited)
		s.list("Beside what the default list gives", adds)
		s.list("Instead of what the default list gives", holds)
		opens, err := groupHeldBackGrants(g, rows, next)
		if err != nil {
			return errUnclearRequest{"what the group holds back cannot be read"}
		}
		if len(opens) > 0 {
			s.shown.opens = sayGrants(opens)
			s.add("With it they get what the group's grants hold back now:")
			for _, line := range strings.Split(s.shown.opens, "\n") {
				s.add("%s", line)
			}
		}
	}
	if body.OwnerScopes != nil {
		scopes, _, err := parseOwnerScopes(*body.OwnerScopes)
		if err != nil {
			return errUnclearRequest{clipRunes(err.Error(), 200)}
		}
		if len(scopes) == 0 {
			s.add("For every owner of the group %s, now and later: all that owners have, with no limit", quoted(s.named))
		} else {
			s.add("For every owner of the group %s, now and later: all that owners have, limited only as said below", quoted(s.named))
		}
		for _, slug := range slices.Sorted(maps.Keys(scopes)) {
			limits = append(limits, limited{"For owners, " + slug, scopes[slug]})
		}
	}
	if body.DefaultProfile != nil && strings.TrimSpace(*body.DefaultProfile) != "" {
		s.add("Default spawn profile, for every new agent in the group %s: %s", quoted(s.named), quoted(*body.DefaultProfile))
	}
	for _, l := range limits {
		if err := s.limit(l.slug, l.scope); err != nil {
			return err
		}
	}
	return nil
}

// groupGrantRows is what a group gives its members now, nil for no such group.
func groupGrantRows(group string) (*db.AgentGroup, []db.AgentGroupPermission, error) {
	g, err := db.GetAgentGroupByName(group)
	if err != nil || g == nil {
		return nil, nil, err
	}
	rows, err := db.ListAgentGroupPermissionRows(g.ID)
	return g, rows, err
}

// keepShownLimits gives each grant that is a name alone, and so keeps its limit, the one that
// the operator was shown: the stored one can be gone by then.
func keepShownLimits(r *http.Request, grants []db.PermissionGrant) {
	shown := shownRightsOf(r).limits
	for i, grant := range grants {
		if grant.Scope == "" && !grant.ScopeSpecified && shown[grant.Slug] != "" {
			grants[i].Scope = shown[grant.Slug]
		}
	}
}

// target names the agent that selector stands for now, and keeps it in s.shown.
func (s *rightsSummary) target(selector string, orDefault bool) string {
	resolve := resolveAgentTarget
	if orDefault {
		resolve = resolveTarget
	}
	id, says := "", strconv.Quote(clipRunes(selector, 80))+", which names no agent now"
	if target, err := resolve(selector); err == nil {
		id = target.identity()
		says = sayAgent(id, target.ConvTitle)
		if target.Sentinel {
			says = "every agent, by the default list"
		}
	}
	s.shown.asked, s.shown.target = true, id
	return says
}

// repeatedKey is a key that is there twice in one object of the first JSON value of raw, ""
// for none. Keys that differ in case alone are the same to the decoder, and those that differ
// in the space around them to the handlers.
func repeatedKey(raw []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	type level struct {
		keys map[string]bool // nil in a list
		key  bool            // the next string is a key
	}
	var open []level
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		if len(open) > 0 && open[len(open)-1].key {
			if key, ok := tok.(string); ok {
				top := &open[len(open)-1]
				folded := foldKey(strings.TrimSpace(key))
				if top.keys[folded] {
					return key, nil
				}
				top.keys[folded], top.key = true, false
				continue
			}
		}
		if d, ok := tok.(json.Delim); ok && (d == '{' || d == '[') {
			next := level{}
			if d == '{' {
				next = level{keys: map[string]bool{}, key: true}
			}
			open = append(open, next)
			continue
		} else if ok {
			open = open[:len(open)-1]
		}
		if len(open) == 0 {
			return "", nil
		}
		if top := &open[len(open)-1]; top.keys != nil {
			top.key = true
		}
	}
}

// foldKey maps all spellings that strings.EqualFold takes for the same to one.
func foldKey(key string) string {
	return strings.Map(func(r rune) rune {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			least = min(least, f)
		}
		return least
	}, key)
}

// sayAgent names an agent to the operator: its id, and its title on one line. A title can be
// anything, the first words of a conversation too, so it is quoted and cut.
func sayAgent(id, title string) string {
	return id + " " + strconv.Quote(clipRunes(title, 80))
}

// quoted is a name from the request, on one line and not longer than a name is.
func quoted(name string) string {
	return strconv.Quote(clipRunes(strings.TrimSpace(name), 100))
}

func clipRunes(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most-1]) + "…"
	}
	return s
}

// identity is what tells the target from every other: "default" for the default list.
func (t *resolvedTarget) identity() string {
	switch {
	case t.Sentinel:
		return targetSentinelDefault
	case t.AgentID != "":
		return t.AgentID
	}
	return t.Key
}

// approvedOtherTarget refuses a request that was approved for one agent and has come to name
// another while the popup was open.
func approvedOtherTarget(w http.ResponseWriter, r *http.Request, target *resolvedTarget) bool {
	fail := otherTargetFailure(r, target)
	if fail != nil {
		writeSpawnFailure(w, fail)
	}
	return fail != nil
}

func otherTargetFailure(r *http.Request, target *resolvedTarget) *spawnFailure {
	shown := shownRightsOf(r)
	if !shown.asked || shown.target == target.identity() {
		return nil
	}
	return &spawnFailure{Status: http.StatusConflict, Kind: "changed",
		Msg: "the name in this request stands for another agent than when it was approved; nothing was changed, ask again with the agent's id"}
}

// factsLabel is the label of a popup's text that starts with what approving does.
const factsLabel = "What approving does"

// facts is what the popup says that approving does, "" when it has only the request.
func (req *approvalRequest) facts() string {
	if req.bodyLabel != factsLabel {
		return ""
	}
	stated, _, _ := strings.Cut(req.bodyPreview, "\n\nRequest:\n")
	return stated
}
