package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// rightsInBody are the fields by which a request gives rights, read as the handlers read them.
type rightsInBody struct {
	Slug                json.RawMessage `json:"slug"`
	Slugs               json.RawMessage `json:"slugs"`
	Scope               json.RawMessage `json:"scope"`
	Target              json.RawMessage `json:"target"`
	Conv                json.RawMessage `json:"conv"`
	IsOwner             json.RawMessage `json:"is_owner"`
	Permissions         json.RawMessage `json:"permissions"`
	PermissionOverrides json.RawMessage `json:"permission_overrides"`
	OwnerScopes         json.RawMessage `json:"owner_scopes"`
	RoleRef             json.RawMessage `json:"role_ref"`
	RoleRefs            json.RawMessage `json:"role_refs"`
	Profile             json.RawMessage `json:"profile"`
}

// routeGivesRights says whether a request to path can give an agent rights by its JSON body.
func routeGivesRights(path string) bool {
	switch {
	case strings.HasPrefix(path, "/v1/permissions/"), path == "/v1/scribe",
		path == "/v1/roles", strings.HasPrefix(path, "/v1/roles/"),
		path == "/v1/spawn-profiles", strings.HasPrefix(path, "/v1/spawn-profiles/"):
		return true
	case strings.HasPrefix(path, "/v1/groups/"):
		_, verb, _ := strings.Cut(strings.TrimPrefix(path, "/v1/groups/"), "/")
		return verb == "" || verb == "owners" || verb == "spawn"
	}
	return false
}

// rightsFacts puts the rights that a request gives, and the agent that gets them, first in
// its popup, so that nothing else in the request can hide them. It keeps on r which agent
// that is (approvedOtherTarget).
func rightsFacts(r *http.Request, body []byte) string {
	var in rightsInBody
	if !decodeLikeHandler(body, &in) {
		return ""
	}
	var lines []string
	say := func(what string, raw json.RawMessage) {
		var out bytes.Buffer
		if len(raw) == 0 || string(raw) == "null" || json.Compact(&out, raw) != nil {
			return
		}
		if n := lenOfJSON(raw); n > 20 {
			what += fmt.Sprintf(" (%d)", n)
		}
		lines = append(lines, what+": "+out.String())
	}
	say("Permission", in.Slug)
	for i, selector := range []json.RawMessage{in.Target, in.Conv} {
		var name string
		if len(selector) == 0 || json.Unmarshal(selector, &name) != nil || strings.TrimSpace(name) == "" {
			continue
		}
		id := ""
		target, err := resolveTarget(name)
		if i == 1 {
			// The default list is no owner.
			target, err = resolveAgentTarget(name)
		}
		switch {
		case err != nil:
			lines = append(lines, "Agent: "+strconv.Quote(clipRunes(name, 80))+", which names no agent now")
		case target.Sentinel:
			id = targetSentinelDefault
			lines = append(lines, "Agent: every agent, by the default list")
		default:
			id = target.identity()
			lines = append(lines, "Agent: "+sayAgent(id, target.ConvTitle))
		}
		*r = *r.WithContext(context.WithValue(r.Context(), shownTargetKey{}, id))
	}
	say("Scope", in.Scope)
	say("Makes a group owner", in.IsOwner)
	// What can be long comes after who gets it.
	say("Permissions", in.Slugs)
	say("Permissions", in.Permissions)
	say("Permissions", in.PermissionOverrides)
	say("What the group's owners have, limited to", in.OwnerScopes)
	say("Role", in.RoleRef)
	say("Roles", in.RoleRefs)
	say("Spawn profile", in.Profile)
	return strings.Join(lines, "\n")
}

// lenOfJSON is how many entries a list or an object has, 0 for anything else.
func lenOfJSON(raw json.RawMessage) int {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		return len(list)
	}
	var object map[string]json.RawMessage
	_ = json.Unmarshal(raw, &object)
	return len(object)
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
	shown, asked := r.Context().Value(shownTargetKey{}).(string)
	if !asked || shown == target.identity() {
		return false
	}
	writeError(w, http.StatusConflict, "changed",
		"the name in this request stands for another agent than when it was approved; nothing was changed, ask again with the agent's id")
	return true
}
