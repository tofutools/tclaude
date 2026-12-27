package agentd

import (
	"bytes"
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
)

// The popup for a request that gives rights starts with which rights, and who gets them. That
// is read from the request the way its handler reads it: into the same type, with the same
// decoder. A request that a reader could take for something else than the handler does, by a
// field that the handler doesn't know or one that is there twice, gets no popup.

// ownerBody and memberBody are the bodies of a new owner and a new member (group_membership.go).
type ownerBody struct {
	Conv string `json:"conv"`
}
type memberBody struct {
	Conv  string `json:"conv"`
	Role  string `json:"role,omitempty"`
	Descr string `json:"descr,omitempty"`
}

// rightsBodyFor is what the handler of a request that can give rights decodes its body into,
// nil for any other request. group is the group in its path.
func rightsBodyFor(method, path string) (body any, group string) {
	rest, ok := strings.CutPrefix(path, "/v1/")
	if !ok || method == http.MethodGet || method == http.MethodDelete {
		return nil, ""
	}
	parts := strings.Split(rest, "/")
	at := func(i int) string {
		if i < len(parts) {
			return parts[i]
		}
		return ""
	}
	switch parts[0] {
	case "permissions":
		switch at(1) {
		case "grant", "deny", "revoke":
			return &permissionsMutateReq{}, ""
		}
	case "groups":
		if len(parts) == 2 && method == http.MethodPatch {
			return &groupUpdateBody{}, at(1)
		}
		if len(parts) == 3 && method == http.MethodPost {
			switch at(2) {
			case "owners":
				return &ownerBody{}, at(1)
			case "members":
				return &memberBody{}, at(1)
			case "spawn":
				return &agent.SpawnRequest{}, at(1)
			}
		}
	case "scribe":
		return &scribeSummonRequest{}, ""
	case "roles":
		if len(parts) <= 2 {
			return &roleJSON{}, ""
		}
	case "spawn-profiles":
		switch {
		case len(parts) == 2 && at(1) == "import":
			return &profileImportRequest{}, ""
		case len(parts) == 2 && at(1) == "from-agent":
			return nil, ""
		case len(parts) <= 2:
			return &spawnProfileJSON{}, ""
		}
	case "templates":
		switch {
		case len(parts) == 2 && at(1) == "import":
			return &templateExportEnvelope{}, ""
		case len(parts) == 2 && at(1) == "from-group":
			return nil, ""
		case len(parts) <= 2:
			return &templateJSON{}, ""
		}
	}
	return nil, ""
}

// errUnclearRequest is a request that its popup could not show as what it does.
type errUnclearRequest struct{ why string }

func (e errUnclearRequest) Error() string {
	return "the operator cannot be asked about this request as it is: " + e.why
}

// rightsFacts says which rights a request gives and who gets them, "" for none. body is a
// fresh value from rightsBodyFor. It keeps on r which agent it named (approvedOtherTarget).
func rightsFacts(r *http.Request, body any, group string, raw []byte) (string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", nil
	}
	if key := repeatedKey(raw); key != "" {
		return "", errUnclearRequest{"it has the field " + strconv.Quote(clipRunes(key, 80)) + " twice"}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(body); err != nil {
		return "", errUnclearRequest{clipRunes(err.Error(), 200)}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return "", errUnclearRequest{"there is more after the end of its JSON"}
	}
	// Back to plain values: escapes and spaces are gone, and a scope reads as it is stored.
	var canonical bytes.Buffer
	enc := json.NewEncoder(&canonical)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		return "", err
	}
	var in map[string]any
	if err := json.Unmarshal(canonical.Bytes(), &in); err != nil {
		return "", err
	}

	var lines []string
	if slug, _ := in["slug"].(string); slug != "" {
		what := "Permission: "
		switch {
		case strings.HasSuffix(r.URL.Path, "/deny"):
			what = "Denies the permission: "
		case strings.HasSuffix(r.URL.Path, "/revoke"):
			what = "Takes away the permission: "
		}
		lines = append(lines, what+strconv.Quote(clipRunes(strings.TrimSpace(slug), 100)))
		delete(in, "slug")
	}
	switch v := body.(type) {
	case *permissionsMutateReq:
		lines = append(lines, "Agent: "+shownTarget(r, v.Target, true))
		delete(in, "target")
	case *ownerBody:
		lines = append(lines, "Owner of the group: "+strconv.Quote(group), "Agent: "+shownTarget(r, v.Conv, false))
	case *memberBody:
		lines = append(lines, "Member of the group: "+strconv.Quote(group)+", with what its members have", "Agent: "+shownTarget(r, v.Conv, false))
	case *groupUpdateBody:
		if v.Permissions != nil {
			lines = append(lines, "For every member of the group "+strconv.Quote(group)+", now and later")
		}
		if v.OwnerScopes != nil {
			lines = append(lines, "For every owner of the group "+strconv.Quote(group)+", now and later")
		}
	}
	return strings.Join(append(lines, rightsLines("", in)...), "\n"), nil
}

// rightsFields are the fields by which a request gives rights, in the order they are said.
// What can be long is last.
var rightsFields = []struct{ key, says string }{
	{"scope", "Scope"},
	{"is_owner", "Makes a group owner"},
	{"profile", "With the spawn profile"},
	{"default_profile", "Default spawn profile"},
	{"spawn_profile", "With the spawn profile"},
	{"role_ref", "With the role"},
	{"role_refs", "With the roles"},
	{"slugs", "Permissions"},
	{"permissions", "Permissions"},
	{"permission_overrides", "Permissions"},
	{"owner_scopes", "What the group's owners have, limited to"},
}

// rightsLines says the rights fields of in, and of the objects in it: a template's agents, an
// import's profiles.
func rightsLines(where string, in map[string]any) []string {
	var lines []string
	known := map[string]bool{}
	for _, field := range rightsFields {
		known[field.key] = true
		v, ok := in[field.key]
		if !ok || v == nil || v == "" || v == false {
			continue
		}
		says, n := where+field.says, 0
		switch list := v.(type) {
		case []any:
			n = len(list)
		case map[string]any:
			n = len(list)
		}
		if n > 20 {
			says += fmt.Sprintf(" (%d)", n)
		}
		if m, ok := v.(map[string]any); ok && len(m) == 0 && field.key == "owner_scopes" {
			lines = append(lines, where+"What the group's owners have: all of it, with no limit")
			continue
		}
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		if enc.Encode(trimStrings(v)) != nil {
			continue
		}
		lines = append(lines, says+": "+strings.TrimSpace(out.String()))
	}
	keys := make([]string, 0, len(in))
	for key := range in {
		if !known[key] {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		switch v := in[key].(type) {
		case map[string]any:
			lines = append(lines, rightsLines(where+nameIn(key, v)+": ", v)...)
		case []any:
			for _, item := range v {
				if m, ok := item.(map[string]any); ok {
					lines = append(lines, rightsLines(where+nameIn(key, m)+": ", m)...)
				}
			}
		}
	}
	return lines
}

// trimStrings takes the space around every string in v away, as the handlers do.
func trimStrings(v any) any {
	switch v := v.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		for i := range v {
			v[i] = trimStrings(v[i])
		}
	case map[string]any:
		for key := range v {
			v[key] = trimStrings(v[key])
		}
	}
	return v
}

func nameIn(key string, m map[string]any) string {
	name, _ := m["name"].(string)
	return key + " " + strconv.Quote(clipRunes(name, 80))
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
// for none. Keys that differ in case alone are the same to the decoder.
func repeatedKey(raw []byte) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	type level struct {
		keys map[string]bool // nil in a list
		key  bool            // the next string is a key
	}
	var open []level
	for {
		tok, err := dec.Token()
		if err != nil {
			return "" // The decode into the type says what is wrong.
		}
		if len(open) > 0 && open[len(open)-1].key {
			if key, ok := tok.(string); ok {
				top := &open[len(open)-1]
				folded := foldKey(key)
				if top.keys[folded] {
					return key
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
			return ""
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
