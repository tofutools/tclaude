package agentd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// The popup for a request that gives rights starts with which rights, and who gets them. That
// is read from the request the way its handler reads it: into the same type, with the same
// decoder, and through the same clean-up. A request that a reader could take for something else than the handler does, by a
// field that the handler doesn't know or one that is there twice, gets no popup.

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
	r     *http.Request
	named string // the group, role, profile, template or member in the path
	from  string // the group that a member is moved out of
	lines []string
}

// rightsRoute is how the body of a request that can give rights is read, and said.
type rightsRoute struct {
	summary rightsSummary
	say     func(s *rightsSummary, raw []byte) error
}

// routeOf reads the body into a T, as the handler does, and has say put it in words.
func routeOf[T any](r *http.Request, named string, say func(*rightsSummary, *T) error) *rightsRoute {
	return &rightsRoute{summary: rightsSummary{r: r, named: named}, say: func(s *rightsSummary, raw []byte) error {
		var body T
		if err := decodeClearly(raw, &body); err != nil {
			return err
		}
		return say(s, &body)
	}}
}

// rightsRouteOf is the route of a request that can give rights by its JSON body, nil for any
// other request.
func rightsRouteOf(r *http.Request) *rightsRoute {
	rest, ok := strings.CutPrefix(r.URL.Path, "/v1/")
	if !ok || r.Method == http.MethodGet || r.Method == http.MethodDelete {
		return nil
	}
	parts := strings.Split(rest, "/")
	post, name := r.Method == http.MethodPost, ""
	if len(parts) > 1 {
		name = parts[1]
	}
	// /v1/<library> makes one, /v1/<library>/<name> changes it. The routes that have a word
	// where the name is are for POST alone.
	entry := len(parts) == 1 || len(parts) == 2 && !post
	switch {
	case parts[0] == "permissions" && post && len(parts) == 2:
		switch name {
		case "grant":
			return routeOf(r, "Permission", (*rightsSummary).grant)
		case "deny":
			return routeOf(r, "Denies the permission", (*rightsSummary).grant)
		case "revoke":
			return routeOf(r, "Takes away the permission", (*rightsSummary).grant)
		}
	case parts[0] == "groups" && len(parts) == 2 && r.Method == http.MethodPatch:
		return routeOf(r, name, (*rightsSummary).group)
	case parts[0] == "groups" && len(parts) == 3 && post:
		switch parts[2] {
		case "owners":
			return routeOf(r, name, (*rightsSummary).owner)
		case "members":
			return routeOf(r, name, (*rightsSummary).member)
		case "spawn":
			return routeOf(r, name, (*rightsSummary).spawn)
		}
	case parts[0] == "groups" && len(parts) == 5 && post && parts[2] == "members" && parts[4] == "move":
		route := routeOf(r, parts[3], (*rightsSummary).move)
		route.summary.from = name
		return route
	case parts[0] == "scribe" && len(parts) == 1:
		return routeOf(r, "", (*rightsSummary).scribe)
	case parts[0] == "roles" && entry:
		return routeOf(r, name, (*rightsSummary).role)
	case parts[0] == "spawn-profiles" && entry:
		return routeOf(r, name, (*rightsSummary).profile)
	case parts[0] == "spawn-profiles" && len(parts) == 2 && name == "import":
		return routeOf(r, "", (*rightsSummary).profileImport)
	case parts[0] == "templates" && entry:
		return routeOf(r, name, (*rightsSummary).template)
	case parts[0] == "templates" && len(parts) == 2 && name == "import":
		return routeOf(r, "", (*rightsSummary).templateImport)
	}
	return nil
}

// facts says which rights the request gives and who gets them, "" for none.
func (route *rightsRoute) facts(raw []byte) (string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", nil
	}
	s := route.summary
	if err := route.say(&s, raw); err != nil {
		return "", err
	}
	return strings.Join(s.lines, "\n"), nil
}

// errUnclearRequest is a request that its popup could not show as what it does.
type errUnclearRequest struct{ why string }

func (e errUnclearRequest) Error() string {
	return "the operator cannot be asked about this request as it is: " + e.why
}

// plainSpawnRequest is agent.SpawnRequest without its own way of being decoded, which takes
// fields that nobody knows.
type plainSpawnRequest agent.SpawnRequest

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
	if _, ok := body.(*agent.SpawnRequest); ok {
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
	s.lines = append(s.lines, strings.Map(func(c rune) rune {
		if !unicode.IsPrint(c) {
			return ' '
		}
		return c
	}, fmt.Sprintf(format, args...)))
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

func (s *rightsSummary) quotedList(what string, names []string) {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = quoted(name)
	}
	s.list(what, out)
}

func sayGrantWithScope(slug, scope string) string {
	if scope == "" {
		return slug
	}
	return slug + " limited to " + scope
}

// grants says a list of permissions as it is stored: without what the handlers leave out.
func (s *rightsSummary) grants(where string, in []db.PermissionGrant) error {
	grants, fail := normalizeBlueprintGrants(in)
	if fail != nil {
		return errUnclearRequest{clipRunes(fail.Msg, 200)}
	}
	names := make([]string, 0, len(grants))
	for _, grant := range grants {
		names = append(names, sayGrantWithScope(grant.Slug, grant.Scope))
	}
	s.list(where+"Permissions", names)
	return nil
}

// overrides says an agent's permissions at birth as they are stored, what it gets first.
func (s *rightsSummary) overrides(where string, in map[string]db.PermissionOverride) error {
	overrides, refusal := normalizeSpawnPermissionOverrides(in)
	if refusal != "" {
		return errUnclearRequest{clipRunes(refusal, 200)}
	}
	var gets, denied []string
	for _, slug := range db.SortedOverrideSlugs(overrides) {
		if overrides[slug].Effect == db.PermEffectGrant {
			gets = append(gets, sayGrantWithScope(slug, overrides[slug].Scope))
		} else {
			denied = append(denied, slug)
		}
	}
	s.list(where+"Permissions", gets)
	s.list(where+"Denied", denied)
	return nil
}

func (s *rightsSummary) grant(body *permissionsMutateReq) error {
	s.add("%s: %s", s.named, quoted(body.Slug))
	s.add("Agent: %s", shownTarget(s.r, body.Target, true))
	scope, _, err := parsePermissionScope(body.Scope)
	if err != nil {
		return errUnclearRequest{clipRunes(err.Error(), 200)}
	}
	if len(scope) > 0 {
		s.add("Limited to: %s", permissionScopeDisplay(scope))
	}
	return nil
}

func (s *rightsSummary) owner(body *ownerBody) error {
	s.add("Owner of the group: %s", quoted(s.named))
	s.add("Agent: %s", shownTarget(s.r, body.Conv, false))
	return nil
}

func (s *rightsSummary) member(body *memberBody) error {
	s.add("Member of the group: %s, with what its members have", quoted(s.named))
	s.add("Agent: %s", shownTarget(s.r, body.Conv, false))
	return nil
}

func (s *rightsSummary) move(body *moveBody) error {
	s.add("Member of the group: %s, with what its members have", quoted(body.To))
	s.add("Agent: %s", shownTarget(s.r, s.named, false))
	s.add("Out of the group: %s", quoted(s.from))
	return nil
}

func (s *rightsSummary) group(body *groupUpdateBody) error {
	if body.Permissions != nil {
		s.add("For every member of the group %s, now and later, in place of what they have by it", quoted(s.named))
		if len(*body.Permissions) == 0 {
			s.add("Permissions: none")
		}
		if err := s.grants("", *body.Permissions); err != nil {
			return err
		}
	}
	if body.OwnerScopes != nil {
		scopes, _, err := parseOwnerScopes(*body.OwnerScopes)
		if err != nil {
			return errUnclearRequest{clipRunes(err.Error(), 200)}
		}
		s.ownerScopes("For every owner of the group "+quoted(s.named)+", now and later: ", scopes)
	}
	if body.DefaultProfile != nil && strings.TrimSpace(*body.DefaultProfile) != "" {
		s.add("Default spawn profile, for every new agent in the group %s: %s", quoted(s.named), quoted(*body.DefaultProfile))
	}
	return nil
}

func (s *rightsSummary) ownerScopes(who string, scopes map[string]PermissionScope) {
	if len(scopes) == 0 {
		s.add("%sall that owners have, with no limit", who)
		return
	}
	limits := make([]string, 0, len(scopes))
	for slug, scope := range scopes {
		limits = append(limits, slug+" limited to "+permissionScopeDisplay(scope))
	}
	sort.Strings(limits)
	s.list(who+"all that owners have, but", limits)
}

func (s *rightsSummary) spawn(body *agent.SpawnRequest) error {
	s.add("A new agent in the group %s", quoted(s.named))
	return s.launch("", body.IsOwner, body.Profile, append([]string{body.RoleRef}, body.RoleRefs...), body.PermissionOverrides)
}

// launch says what an agent gets at birth.
func (s *rightsSummary) launch(where string, owner bool, profile string, roles []string, overrides map[string]db.PermissionOverride) error {
	if owner {
		s.add("%sIt becomes an owner of its group", where)
	}
	if err := s.overrides(where, overrides); err != nil {
		return err
	}
	if strings.TrimSpace(profile) != "" {
		s.add("%sWith what the spawn profile gives: %s", where, quoted(profile))
	}
	s.quotedList(where+"With what the roles give", cleanRoleRefs(roles))
	return nil
}

func (s *rightsSummary) scribe(body *scribeSummonRequest) error {
	s.add("A new agent, or the one that was made for the same before: %s", quoted(body.Name))
	s.quotedList("Permissions, with no limit", dedupeNonEmpty(body.Slugs))
	if body.Exclusive {
		s.add("And no others")
	}
	s.quotedList("Denied", dedupeNonEmpty(body.DenySlugs))
	return nil
}

// nameChange says what an entry was called, when the request gives it another name.
func (s *rightsSummary) nameChange(name string) string {
	if s.named == "" || strings.TrimSpace(name) == "" || strings.TrimSpace(name) == s.named {
		return ""
	}
	return ", until now " + quoted(s.named)
}

func (s *rightsSummary) role(body *roleJSON) error {
	return s.roleNamed(cmp.Or(strings.TrimSpace(body.Name), s.named), s.nameChange(body.Name), body)
}

func (s *rightsSummary) roleNamed(name, note string, body *roleJSON) error {
	s.add("Every agent that is spawned with the role %s%s", quoted(name), note)
	return s.grants("", body.Permissions)
}

func (s *rightsSummary) profile(body *spawnProfileJSON) error {
	return s.profileNamed(cmp.Or(strings.TrimSpace(body.Name), s.named), s.nameChange(body.Name), body)
}

func (s *rightsSummary) profileNamed(name, note string, body *spawnProfileJSON) error {
	s.add("Every agent that is spawned with the spawn profile %s%s", quoted(name), note)
	if err := s.launch("", isTrue(body.IsOwner), "", append([]string{body.RoleRef}, body.RoleRefs...), body.PermissionOverrides); err != nil {
		return err
	}
	s.quotedList("Also called", dedupeNonEmpty(body.Aliases))
	return nil
}

func (s *rightsSummary) profileImport(body *profileImportRequest) error {
	for i := range body.Profiles {
		profile := &body.Profiles[i]
		name, note := profile.Name, ""
		for _, d := range body.Decisions {
			if !strings.EqualFold(strings.TrimSpace(d.Name), strings.TrimSpace(profile.Name)) {
				continue
			}
			if strings.TrimSpace(d.As) != "" {
				name, note = d.As, ", in the file "+quoted(profile.Name)
			}
			if d.Action != "" {
				note += ", to " + quoted(d.Action)
			}
			if d.Include != nil && !*d.Include {
				note += ", left out"
			}
		}
		if err := s.profileNamed(name, note, profile); err != nil {
			return err
		}
	}
	return nil
}

func (s *rightsSummary) template(body *templateJSON) error {
	return s.templateNamed(cmp.Or(strings.TrimSpace(body.Name), s.named), s.nameChange(body.Name), body)
}

func (s *rightsSummary) templateNamed(name, note string, body *templateJSON) error {
	s.add("Every group that is made from the template %s%s", quoted(name), note)
	if len(body.OwnerScopes) > 0 {
		s.ownerScopes("For its owners: ", body.OwnerScopes)
	}
	for i := range body.Agents {
		a := &body.Agents[i]
		where := "Its agent " + quoted(a.Name) + ": "
		if err := s.launch(where, a.IsOwner, a.SpawnProfile, []string{a.RoleRef}, nil); err != nil {
			return err
		}
		if err := s.grants(where, a.Permissions); err != nil {
			return err
		}
		if p := a.ProfileInline; p != nil {
			if err := s.launch(where, isTrue(p.IsOwner), "", append([]string{p.RoleRef}, p.RoleRefs...), p.PermissionOverrides); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *rightsSummary) templateImport(body *templateExportEnvelope) error {
	name, note, q := body.Template.Name, "", s.r.URL.Query()
	if as := strings.TrimSpace(q.Get("as")); as != "" {
		name, note = as, ", in the file "+quoted(body.Template.Name)
	}
	if q.Get("update") == "true" {
		note += ", in place of the one that is there"
	}
	if err := s.templateNamed(name, note, &body.Template); err != nil {
		return err
	}
	for i := range body.Roles {
		if err := s.roleNamed(body.Roles[i].Name, "", &body.Roles[i]); err != nil {
			return err
		}
	}
	for i := range body.Profiles {
		if err := s.profileNamed(body.Profiles[i].Name, "", &body.Profiles[i]); err != nil {
			return err
		}
	}
	return nil
}

// shownTarget names the agent that selector stands for now, and keeps it on r.
func shownTarget(r *http.Request, selector string, orDefault bool) string {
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
	*r = *r.WithContext(context.WithValue(r.Context(), shownTargetKey{}, id))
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

type shownTargetKey struct{}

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
	shown, asked := r.Context().Value(shownTargetKey{}).(string)
	if !asked || shown == target.identity() {
		return nil
	}
	return &spawnFailure{http.StatusConflict, "changed",
		"the name in this request stands for another agent than when it was approved; nothing was changed, ask again with the agent's id"}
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
