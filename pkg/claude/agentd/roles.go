package agentd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Roles — the role library (JOH-240): named, reusable bundles of defaults a
// template roster agent can reference instead of re-typing them. A role
// carries a canonical role-brief (guidance folded into a "## Role" block in the
// referencing agent's startup context) and a default permission set. Launch
// policy belongs to spawn profiles. See pkg/claude/common/db/roles.go.
//
// Wire surface (daemon Unix socket, SO_PEERCRED auth):
//
//	GET    /v1/roles          → list roles
//	POST   /v1/roles          → create a role
//	GET    /v1/roles/{name}   → fetch one role
//	PATCH  /v1/roles/{name}   → replace a role (full state)
//	DELETE /v1/roles/{name}   → delete a role
//
// Reads are open (introspection, like /v1/templates and /v1/spawn-profiles);
// mutations are gated on roles.manage (effectively human-only — a role is
// shared team config).

// roleJSON is the wire shape for a role. CreatedAt / UpdatedAt are
// response-only (ignored on input). Permissions is non-omitempty so a consumer
// can range over it safely.
type roleJSON struct {
	Name        string               `json:"name"`
	Descr       string               `json:"descr,omitempty"`
	Brief       string               `json:"brief,omitempty"`
	Permissions []db.PermissionGrant `json:"permissions"`
	CreatedAt   string               `json:"created_at,omitempty"`
	UpdatedAt   string               `json:"updated_at,omitempty"`
}

// roleToJSON projects a db.Role onto the wire shape, with a non-nil
// Permissions slice so the dashboard's JS .map() never trips on null.
func roleToJSON(rl *db.Role) roleJSON {
	perms := rl.Permissions
	if perms == nil {
		perms = []db.PermissionGrant{}
	}
	out := roleJSON{
		Name:        rl.Name,
		Descr:       rl.Descr,
		Brief:       rl.Brief,
		Permissions: perms,
	}
	if !rl.CreatedAt.IsZero() {
		out.CreatedAt = rl.CreatedAt.Format(time.RFC3339)
	}
	if !rl.UpdatedAt.IsZero() {
		out.UpdatedAt = rl.UpdatedAt.Format(time.RFC3339)
	}
	return out
}

// buildRoleFromJSON validates a wire-shape role and converts it to a db.Role.
// It returns a non-nil *spawnFailure (the generic "bad request" carrier) on the
// first validation problem so the caller can map it straight onto writeError.
//
// Validation mirrors buildProfileFromJSON + validateTemplateAgentLaunch: the
// name is a group-name-shaped handle (and may not be a reserved routing target
// like "all"); the brief is normalized like a group context (CRLF fold + length
// cap); and every permission slug must be known.
func buildRoleFromJSON(body roleJSON) (*db.Role, *spawnFailure) {
	name := strings.TrimSpace(body.Name)
	if err := validateGroupName(name); err != nil {
		return nil, &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_arg", Msg: "role name: " + err.Error()}
	}
	if db.ReservedRoleNames[strings.ToLower(name)] {
		return nil, &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_arg",
			Msg: fmt.Sprintf("role name %q is reserved (it is a routing target elsewhere) — pick another name", name)}
	}

	// The brief becomes a "## Role" block in the referencing agent's startup
	// context, so hold it to the same normalization + length bound a group
	// context gets.
	brief, err := normalizeGroupContext(body.Brief)
	if err != nil {
		return nil, &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_arg", Msg: "brief: " + err.Error()}
	}

	perms, permFail := normalizeBlueprintGrants(body.Permissions)
	if permFail != nil {
		return nil, permFail
	}

	return &db.Role{
		Name:        name,
		Descr:       strings.TrimSpace(body.Descr),
		Brief:       brief,
		Permissions: perms,
	}, nil
}

// collectRolesSnapshot builds the dashboard's role-library list for the poll
// (the palette dock, JOH-374). Returns an empty (non-nil) slice on error or
// when there are no roles, so the page's JS .map() never trips on null.
// db.ListRoles already orders by name, so the output is stable.
func collectRolesSnapshot() []roleJSON {
	out := []roleJSON{}
	roles, err := db.ListRoles()
	if err != nil {
		return out
	}
	for _, rl := range roles {
		out = append(out, roleToJSON(rl))
	}
	return out
}

// roleConferralFailure refuses an agent giving a role grants it could not
// confer itself: a role's grants reach every spawn that names it, through a
// default profile unattended workers included, so the role is held to the
// same permissions.grant plus attenuation as a profile's overrides
// (profileConferralFailure). When before is the role as it was, only grants
// the write adds or widens are judged, and all of them when it gets another name. A human (caller "") passes.
func roleConferralFailure(caller string, before, after *db.Role) *spawnFailure {
	if caller == "" || after == nil {
		return nil
	}
	if before != nil && before.Name != after.Name {
		// As for a profile's new name (profileEditFailure): templates, schedules and
		// profiles can refer to it already.
		before = nil
	}
	grants, fail := roleNewGrants(before, after)
	if fail != nil {
		return fail
	}
	if fail, _ := spawnerMayConfer(caller, grantConferee{}, []overrideContribution{
		{grants: grants, ambient: true}}); fail != nil {
		return &spawnFailure{Status: fail.Status, Kind: fail.Kind, Msg: fmt.Sprintf(
			"role %q confers permissions on every spawn that names it: %s (default profiles reach unattended workers too)",
			after.Name, fail.Msg)}
	}
	return nil
}

// roleConferralFailureFor is roleConferralFailure for a request: a linked
// node's operator (peer_library.go) writes a role's name, description and
// brief, never a grant the role would confer that it did not already: that
// takes permissions.grant, which no peer grant hands out.
func roleConferralFailureFor(r *http.Request, caller string, before, after *db.Role) *spawnFailure {
	if peerGrantFromRequest(r) == nil {
		return roleConferralFailure(caller, before, after)
	}
	grants, fail := roleNewGrants(before, after)
	if fail != nil {
		return fail
	}
	if len(grants) > 0 {
		return &spawnFailure{Status: http.StatusForbidden, Kind: "permission", Msg: fmt.Sprintf(
			"role %q would confer permissions on every spawn that names it, which takes %s", after.Name, PermPermissionsGrant)}
	}
	return nil
}

// roleNewGrants are the grants after confers that before did not: all of
// them for a new role, or for a rename onto a name profiles already
// reference.
func roleNewGrants(before, after *db.Role) (map[string]db.PermissionOverride, *spawnFailure) {
	grants := map[string]db.PermissionOverride{}
	for _, g := range after.Permissions {
		grants[g.Slug] = g.Override()
	}
	if before != nil && before.Name != after.Name {
		// A rename re-points every profile that already names the new name
		// at this role, a reference that conferred nothing while it dangled.
		// Those profiles gain all of the role's grants, so judge them all.
		named, err := db.SpawnProfilesReferencingRole(after.Name)
		if err != nil {
			return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
		}
		if len(named) > 0 {
			before = nil
		}
	}
	if before != nil {
		had := map[string]db.PermissionOverride{}
		for _, g := range before.Permissions {
			had[g.Slug] = g.Override()
		}
		grants = grantsNotIn(grants, had)
	}
	return grants, nil
}

// handleRoles dispatches the collection endpoint /v1/roles: GET lists every
// role (open, read-only), POST creates one (gated on roles.manage).
func handleRoles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		roles, err := db.ListRoles()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		out := []roleJSON{}
		for _, rl := range roles {
			out = append(out, roleToJSON(rl))
		}
		writeJSON(w, http.StatusOK, out)
	case http.MethodPost:
		caller, ok := requirePermission(w, r, PermRolesManage)
		if !ok {
			return
		}
		var body roleJSON
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
		rl, fail := buildRoleFromJSON(body)
		if fail != nil {
			writeSpawnFailure(w, fail)
			return
		}
		if !mayGiveByRole(w, r, caller, roleConferralFailureFor(r, caller, nil, rl), nil, rl) {
			return
		}
		id, err := db.CreateRole(rl)
		if errors.Is(err, db.ErrRoleNameTaken) {
			writeError(w, http.StatusConflict, "exists", err.Error())
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": rl.Name})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method", "GET or POST")
	}
}

// handleRoleByName dispatches /v1/roles/{name}: GET fetches one role (open),
// PATCH replaces it wholesale, DELETE removes it. PATCH is a full replace (the
// dashboard editor posts the complete desired state); renaming a role is a
// PATCH whose body carries the new name.
func handleRoleByName(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "missing role name")
		return
	}
	switch r.Method {
	case http.MethodGet:
		rl, err := db.GetRole(name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		if rl == nil {
			writeError(w, http.StatusNotFound, "not_found", "no such role")
			return
		}
		writeJSON(w, http.StatusOK, roleToJSON(rl))
	case http.MethodPatch:
		caller, ok := requirePermission(w, r, PermRolesManage)
		if !ok {
			return
		}
		existing, err := db.GetRole(name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		if existing == nil {
			writeError(w, http.StatusNotFound, "not_found", "no such role")
			return
		}
		var body roleJSON
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
		rl, fail := buildRoleFromJSON(body)
		if fail != nil {
			writeSpawnFailure(w, fail)
			return
		}
		if !mayGiveByRole(w, r, caller, roleConferralFailureFor(r, caller, existing, rl), existing, rl) {
			return
		}
		rl.ID = existing.ID
		if err := db.UpdateRole(rl); errors.Is(err, db.ErrRoleNameTaken) {
			writeError(w, http.StatusConflict, "exists", err.Error())
			return
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": rl.ID, "name": rl.Name})
	case http.MethodDelete:
		if _, ok := requirePermission(w, r, PermRolesManage); !ok {
			return
		}
		// Confirm the role exists first, so deleting a name that doesn't exist
		// answers 404 — even if some template carries a dangling role_ref to it
		// (which would otherwise trip the reference guard below with a misleading
		// "still referenced" 409). Mirrors the PATCH existence check.
		existing, err := db.GetRole(name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		if existing == nil {
			writeError(w, http.StatusNotFound, "not_found", "no such role")
			return
		}
		// Refuse while a template still references the role (JOH-351): roles
		// resolve at DEPLOY time, so deleting one a template names would silently
		// change that template's next deploy. Refusal is predictable — clear the
		// references (or repoint them) first. The check is a cheap indexed read.
		refs, err := db.TemplatesReferencingRole(name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		if len(refs) > 0 {
			plural := ""
			if len(refs) != 1 {
				plural = "s"
			}
			writeError(w, http.StatusConflict, "role_in_use",
				fmt.Sprintf("role %q is still referenced by %d template%s (%s) — edit those templates to drop or repoint the reference before deleting the role",
					name, len(refs), plural, strings.Join(refs, ", ")))
			return
		}
		profiles, err := db.SpawnProfilesReferencingRole(name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		if len(profiles) > 0 {
			writeError(w, http.StatusConflict, "role_in_use",
				fmt.Sprintf("role %q is still referenced by %d spawn profile(s) (%s) — edit those profiles to drop or repoint the role preset before deleting the role",
					name, len(profiles), strings.Join(profiles, ", ")))
			return
		}
		n, err := db.DeleteRole(name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		if n == 0 {
			writeError(w, http.StatusNotFound, "not_found", "no such role")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method", "GET, PATCH or DELETE")
	}
}
