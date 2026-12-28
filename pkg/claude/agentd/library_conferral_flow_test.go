package agentd_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/configbundle"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Since default profiles reach every spawn path, unattended workers included,
// a profile or role write that adds birth-time access, and setting the global
// default profile, take the same conferral authority as setting a group's
// default (tcl-wxxsvh): permissions.grant plus attenuation for grants, and
// groups.owners.manage over every group for is_owner. An edit that adds no
// access needs none, and the operator always may.

const librarian = "libr-1111-2222-3333-4444"

// libraryAgent is an agent holding the library slugs, and nothing that would
// let it confer access.
func libraryAgent(t *testing.T) *testharness.Flow {
	t.Helper()
	f := newFlow(t)
	f.HaveGroup("alpha")
	f.HaveMember("alpha", librarian)
	for _, slug := range []string{agentd.PermProfilesManage, agentd.PermRolesManage} {
		require.NoError(t, db.GrantAgentPermission(librarian, slug, "test"))
	}
	return f
}

// mayConfer gives the librarian the authority to confer reviewerSlug.
func mayConfer(t *testing.T) {
	t.Helper()
	require.NoError(t, db.GrantAgentPermission(librarian, agentd.PermPermissionsGrant, "test"))
	require.NoError(t, db.GrantAgentPermission(librarian, reviewerSlug, "test"))
}

// hasWhatOwnersHave gives the librarian all that owning any group gives.
func hasWhatOwnersHave(t *testing.T) {
	t.Helper()
	for _, slug := range agentd.OwnerImpliedSlugs() {
		require.NoError(t, db.GrantAgentPermission(librarian, slug, "test"))
	}
}

func profileBody(name string, extra map[string]any) map[string]any {
	body := map[string]any{"name": name, "harness": "claude"}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

var (
	grantsReviewer = map[string]any{"permission_overrides": map[string]string{reviewerSlug: "grant"}}
	deniesReviewer = map[string]any{"permission_overrides": map[string]string{reviewerSlug: "deny"}}
	makesOwners    = map[string]any{"is_owner": true}
)

func TestLibraryConferral_ProfileCreate(t *testing.T) {
	f := libraryAgent(t)
	create := func(name string, extra map[string]any) int {
		return agentReq(t, f, librarian, http.MethodPost, "/v1/spawn-profiles", profileBody(name, extra)).Code
	}
	assert.Equal(t, http.StatusForbidden, create("granting", grantsReviewer), "a grant without permissions.grant")
	assert.Equal(t, http.StatusForbidden, create("owning", makesOwners), "is_owner without groups.owners.manage")
	assert.Equal(t, http.StatusCreated, create("denying", deniesReviewer), "a deny only narrows")
	assert.Equal(t, http.StatusCreated, create("plain", map[string]any{"descr": "no access"}), "a profile conferring nothing")

	mayConfer(t)
	assert.Equal(t, http.StatusCreated, create("granting", grantsReviewer), "with the authority to confer it")
	require.NoError(t, db.GrantAgentPermissionWithScope(librarian, agentd.PermGroupsOwnersManage, `{"group":["alpha"]}`, "test"))
	assert.Equal(t, http.StatusForbidden, create("owning", makesOwners),
		"a library profile can reach any group, so a grant scoped to one does not cover it")
	require.NoError(t, db.GrantAgentPermission(librarian, agentd.PermGroupsOwnersManage, "test"))
	assert.Equal(t, http.StatusForbidden, create("owning", makesOwners), "owners would have more than the librarian")
	hasWhatOwnersHave(t)
	assert.Equal(t, http.StatusCreated, create("owning", makesOwners), "with what owners have")

	assert.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles",
		profileBody("operator-owning", map[string]any{"is_owner": true, "permission_overrides": map[string]string{reviewerSlug: "grant"}})).Code,
		"the operator always may")
}

func TestLibraryConferral_ProfileUpdate(t *testing.T) {
	f := libraryAgent(t)
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/roles",
		map[string]any{"name": "conferral-reviewer", "permissions": []string{reviewerSlug}}).Code)
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles",
		profileBody("worker", grantsReviewer)).Code)
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles",
		profileBody("bare", nil)).Code)
	patch := func(name string, body map[string]any) int {
		return agentReq(t, f, librarian, http.MethodPatch, "/v1/spawn-profiles/"+name, body).Code
	}
	namesRole := map[string]any{"role_refs": []string{"conferral-reviewer"}}

	// The librarian holds no permissions.grant, so it cannot confer anything,
	// yet an edit that keeps the profile's access as it is needs no authority.
	assert.Equal(t, http.StatusOK, patch("worker", profileBody("worker", map[string]any{
		"descr": "reworded", "model": "opus", "permission_overrides": map[string]string{reviewerSlug: "grant"}})),
		"an edit that adds no access")
	assert.Equal(t, http.StatusForbidden, patch("bare", profileBody("bare", grantsReviewer)), "adding a grant")
	assert.Equal(t, http.StatusForbidden, patch("bare", profileBody("bare", namesRole)), "naming a role that grants")
	assert.Equal(t, http.StatusForbidden, patch("bare", profileBody("bare", makesOwners)), "adding is_owner")
	assert.Equal(t, http.StatusOK, patch("bare", profileBody("bare", deniesReviewer)), "adding a deny")

	mayConfer(t)
	assert.Equal(t, http.StatusOK, patch("bare", profileBody("bare", namesRole)), "with the authority to confer it")
	assert.Equal(t, http.StatusOK, humanReq(t, f, http.MethodPatch, "/v1/spawn-profiles/bare",
		profileBody("bare", makesOwners)).Code, "the operator always may")
	got, err := db.ResolveSpawnProfile("bare")
	require.NoError(t, err)
	require.NotNil(t, got.IsOwner)
	assert.True(t, *got.IsOwner)
}

func TestLibraryConferral_Role(t *testing.T) {
	f := libraryAgent(t)
	create := func(body map[string]any) int {
		return agentReq(t, f, librarian, http.MethodPost, "/v1/roles", body).Code
	}
	patch := func(name string, body map[string]any) int {
		return agentReq(t, f, librarian, http.MethodPatch, "/v1/roles/"+name, body).Code
	}
	grants := func(name string) map[string]any {
		return map[string]any{"name": name, "permissions": []string{reviewerSlug}}
	}
	assert.Equal(t, http.StatusForbidden, create(grants("conferral-granting")), "a grant without permissions.grant")
	assert.Equal(t, http.StatusCreated, create(map[string]any{"name": "conferral-plain", "brief": "Review."}),
		"a role granting nothing")

	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/roles",
		map[string]any{"name": "conferral-reviewer", "brief": "Review.", "permissions": []string{reviewerSlug}}).Code)
	assert.Equal(t, http.StatusOK, patch("conferral-reviewer", map[string]any{
		"name": "conferral-reviewer", "brief": "Review closely.", "permissions": []string{reviewerSlug}}),
		"an edit that adds no grant")
	assert.Equal(t, http.StatusForbidden, patch("conferral-plain", grants("conferral-plain")), "adding a grant")

	// Attenuation: holding the slug only within alpha, the librarian cannot
	// put it on a role unscoped.
	mayConfer(t)
	require.NoError(t, db.GrantAgentPermissionWithScope(librarian, reviewerSlug, `{"group":["alpha"]}`, "test"))
	assert.Equal(t, http.StatusForbidden, patch("conferral-plain", grants("conferral-plain")),
		"a grant wider than the librarian's own")
	_, err := db.RevokeAgentPermission(librarian, reviewerSlug)
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, patch("conferral-plain", grants("conferral-plain")), "a grant that the librarian does not have")
	mayConfer(t)
	assert.Equal(t, http.StatusOK, patch("conferral-plain", grants("conferral-plain")), "with the authority to confer it")
	assert.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/roles",
		map[string]any{"name": "conferral-operator", "permissions": []string{agentd.PermGroupsAdmin}}).Code,
		"the operator always may")
}

func TestLibraryConferral_GlobalDefault(t *testing.T) {
	f := libraryAgent(t)
	isOwner := true
	for _, p := range []*db.SpawnProfile{
		{Name: "granting", Harness: "claude", PermissionOverrides: map[string]db.PermissionOverride{
			reviewerSlug: {Effect: db.PermEffectGrant}}},
		{Name: "owning", Harness: "claude", IsOwner: &isOwner},
		{Name: "denying", Harness: "claude", PermissionOverrides: map[string]db.PermissionOverride{
			reviewerSlug: {Effect: db.PermEffectDeny}}},
	} {
		_, err := db.CreateSpawnProfile(p)
		require.NoError(t, err)
	}
	set := func(name string) int {
		return agentReq(t, f, librarian, http.MethodPut, "/v1/spawn-profile-default", map[string]any{"name": name}).Code
	}
	assert.Equal(t, http.StatusForbidden, set("granting"), "a grant without permissions.grant")
	assert.Equal(t, http.StatusForbidden, set("owning"), "is_owner without groups.owners.manage")
	assert.Equal(t, http.StatusOK, set("denying"), "a deny only narrows")

	mayConfer(t)
	assert.Equal(t, http.StatusOK, set("granting"), "with the authority to confer it")
	require.NoError(t, db.GrantAgentPermissionWithScope(librarian, agentd.PermGroupsOwnersManage, `{"group":["alpha"]}`, "test"))
	assert.Equal(t, http.StatusForbidden, set("owning"), "the global default reaches every group, not just alpha")
	require.NoError(t, db.GrantAgentPermission(librarian, agentd.PermGroupsOwnersManage, "test"))
	assert.Equal(t, http.StatusForbidden, set("owning"), "owners would have more than the librarian")
	hasWhatOwnersHave(t)
	assert.Equal(t, http.StatusOK, set("owning"), "with what owners have")

	_, err := db.RevokeAgentPermission(librarian, agentd.PermGroupsOwnersManage)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, humanReq(t, f, http.MethodPut, "/v1/spawn-profile-default",
		map[string]any{"name": "owning"}).Code, "the operator always may")
}

// Importing a profile is a profile write too, judged before anything lands.
func TestLibraryConferral_ProfileImport(t *testing.T) {
	f := libraryAgent(t)
	body := map[string]any{
		"format": "tclaude-spawn-profiles", "format_version": 2,
		"profiles": []map[string]any{profileBody("imported", grantsReviewer), profileBody("imported-plain", nil)},
	}
	assert.Equal(t, http.StatusForbidden, agentReq(t, f, librarian, http.MethodPost, "/v1/spawn-profiles/import", body).Code)
	for _, name := range []string{"imported", "imported-plain"} {
		got, err := db.ResolveSpawnProfile(name)
		require.NoError(t, err)
		assert.Nilf(t, got, "a refused import writes nothing, %s included", name)
	}
	assert.Equal(t, http.StatusOK, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles/import", body).Code,
		"the operator always may")
}

// Renaming a role onto a name a profile already references (one that dangled,
// say from older data) hands that profile the role's grants, so the rename is
// judged as conferring them all, through either rename route.
func TestLibraryConferral_RoleRenameOntoAReferencedName(t *testing.T) {
	f := libraryAgent(t)
	_, err := db.CreateRole(&db.Role{Name: "conferral-admin",
		Permissions: []db.PermissionGrant{{Slug: reviewerSlug}}})
	require.NoError(t, err)
	_, err = db.CreateSpawnProfile(&db.SpawnProfile{Name: "dangling", Harness: "claude",
		RoleRefs: []string{"conferral-target"}})
	require.NoError(t, err)
	patchRename := func(to string) int {
		return agentReq(t, f, librarian, http.MethodPatch, "/v1/roles/conferral-admin",
			map[string]any{"name": to, "permissions": []string{reviewerSlug}}).Code
	}
	libraryRename := func(from, to string) int {
		return agentReq(t, f, librarian, http.MethodPost, "/v1/library/rename",
			map[string]any{"kind": "roles", "name": from, "to": to}).Code
	}
	assert.Equal(t, http.StatusForbidden, patchRename("conferral-target"), "PATCH onto a referenced name")
	assert.Equal(t, http.StatusForbidden, libraryRename("conferral-admin", "conferral-target"), "library rename onto a referenced name")
	assert.Equal(t, http.StatusForbidden, libraryRename("conferral-admin", "conferral-elsewhere"),
		"a template or a schedule can refer to any name")

	mayConfer(t)
	assert.Equal(t, http.StatusOK, libraryRename("conferral-admin", "conferral-elsewhere"))
	assert.Equal(t, http.StatusOK, libraryRename("conferral-elsewhere", "conferral-target"), "with the authority to confer it")
	got, err := db.GetRole("conferral-target")
	require.NoError(t, err)
	assert.NotNil(t, got)
}

// A profile's new name or alias can be referred to already as well, so taking one is judged as
// giving all that the profile gives; what it was called before, and a profile that gives
// nothing, are free.
func TestLibraryConferral_ProfileTakesAnotherName(t *testing.T) {
	f := libraryAgent(t)
	for name, extra := range map[string]map[string]any{"gives": grantsReviewer, "plain": nil} {
		require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles", profileBody(name, extra)).Code)
	}
	patch := func(name string, body map[string]any) int {
		return agentReq(t, f, librarian, http.MethodPatch, "/v1/spawn-profiles/"+name, body).Code
	}
	rename := func(from, to string) *httptest.ResponseRecorder {
		return agentReq(t, f, librarian, http.MethodPost, "/v1/library/rename", map[string]any{"kind": "profiles", "name": from, "to": to})
	}
	with := func(name string, aliases ...string) map[string]any {
		body := profileBody(name, grantsReviewer)
		body["aliases"] = aliases
		return body
	}
	assert.Equal(t, http.StatusOK, patch("gives", with("gives")), "an edit that keeps the name")
	assert.Equal(t, http.StatusForbidden, patch("gives", with("other")))
	assert.Equal(t, http.StatusForbidden, patch("gives", with("gives", "other")))
	rec := rename("gives", "other")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "X-Tclaude-Ask-Human")
	assert.Equal(t, http.StatusOK, rename("plain", "plainer").Code)

	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	shown, restore := agentd.StubCapturingApprovalForTest(true)
	t.Cleanup(restore)
	h := &chatFlow{T: t, F: f}
	rec = h.AskHuman(librarian, http.MethodPost, "/v1/library/rename", map[string]any{"kind": "profiles", "name": "gives", "to": "other"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, *shown, 1)
	assert.Contains(t, (*shown)[0].Body, `"other", named "gives" until now`)
	assert.Contains(t, (*shown)[0].Body, "- "+reviewerSlug)

	require.Equal(t, http.StatusOK, humanReq(t, f, http.MethodPatch, "/v1/spawn-profiles/other", with("other", "second")).Code)
	assert.Equal(t, http.StatusOK, patch("other", with("second", "other")), "its own names, the other way round")
}

// limitedRoles makes two roles that give one permission with different limits.
func limitedRoles(t *testing.T, f *testharness.Flow) {
	t.Helper()
	for name, group := range map[string]string{"for-alpha": "alpha", "for-beta": "beta"} {
		require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/roles", map[string]any{"name": name,
			"permissions": []any{map[string]any{"slug": agentd.PermGroupsMembersSpawn,
				"scope": map[string]any{"group": []string{group}}}}}).Code)
	}
}

// A profile whose roles give one permission with different limits is refused when it is saved,
// as a spawn with it is, whatever the agent may give.
func TestLibraryConferral_ProfileWithRolesThatDiffer(t *testing.T) {
	f := libraryAgent(t)
	limitedRoles(t, f)
	for _, slug := range []string{agentd.PermPermissionsGrant, agentd.PermGroupsMembersSpawn} {
		require.NoError(t, db.GrantAgentPermission(librarian, slug, "test"))
	}
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles", profileBody("worker", nil)).Code)
	edit := func(roles ...string) (int, string) {
		rec := agentReq(t, f, librarian, http.MethodPatch, "/v1/spawn-profiles/worker", profileBody("worker", map[string]any{"role_refs": roles}))
		return rec.Code, rec.Body.String()
	}
	for _, refs := range [][]string{{"for-alpha", "for-beta"}, {"for-beta", "for-alpha"}} {
		code, body := edit(refs...)
		assert.Equal(t, http.StatusBadRequest, code, body)
		assert.Contains(t, body, "role_scope_conflict")
	}
	code, body := edit("for-alpha")
	assert.Equal(t, http.StatusOK, code, body)
}

func TestLibraryConferral_ConfigBundleWithRolesThatDiffer(t *testing.T) {
	f := libraryAgent(t)
	limitedRoles(t, f)
	for _, slug := range []string{agentd.PermConfigImport, agentd.PermPermissionsGrant, agentd.PermGroupsMembersSpawn} {
		require.NoError(t, db.GrantAgentPermission(librarian, slug, "test"))
	}
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles",
		profileBody("worker", map[string]any{"role_refs": []string{"for-alpha", "for-beta"}})).Code, "the operator is not held to it")
	rec := humanReq(t, f, http.MethodGet, "/v1/config-bundle/export?only=roles/for-alpha&only=roles/for-beta&only=profiles/worker", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var b configbundle.Bundle
	testharness.DecodeJSON(t, rec, &b)
	_, err := db.DeleteSpawnProfile("worker")
	require.NoError(t, err)
	for _, name := range []string{"for-alpha", "for-beta"} {
		_, err = db.DeleteRole(name)
		require.NoError(t, err)
	}
	apply := map[string]any{"bundle": b, "apply": true}
	rec = agentReq(t, f, librarian, http.MethodPost, "/v1/config-bundle/import", apply)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "incompatible scopes")
	role, err := db.GetRole("for-alpha")
	require.NoError(t, err)
	assert.Nil(t, role, "nothing in the bundle applies")
	assert.Equal(t, http.StatusOK, humanReq(t, f, http.MethodPost, "/v1/config-bundle/import", apply).Code)
}

func TestLibraryConferral_NoPopupForATakenName(t *testing.T) {
	f := libraryAgent(t)
	for _, name := range []string{"gives", "taken"} {
		require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/roles",
			map[string]any{"name": name, "permissions": []string{reviewerSlug}}).Code)
		require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles", profileBody(name, grantsReviewer)).Code)
	}
	shown := approving(t, true)
	for _, kind := range []string{"roles", "profiles"} {
		rec := (&chatFlow{T: t, F: f}).AskHuman(librarian, http.MethodPost, "/v1/library/rename",
			map[string]any{"kind": kind, "name": "gives", "to": "taken"})
		assert.Equal(t, http.StatusConflict, rec.Code, "%s: %s", kind, rec.Body.String())
	}
	assert.Empty(t, *shown)
}

// What a role or profile gives can change while the operator looks at the popup of its rename.
func TestLibraryConferral_RenameGivesWhatWasShown(t *testing.T) {
	f := libraryAgent(t)
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/roles",
		map[string]any{"name": "shown", "permissions": []string{reviewerSlug}}).Code)
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles", profileBody("shown", grantsReviewer)).Code)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	h := &chatFlow{T: t, F: f}
	for kind, edit := range map[string]func() int{
		"roles": func() int {
			return humanReq(t, f, http.MethodPatch, "/v1/roles/shown",
				map[string]any{"name": "shown", "permissions": []string{reviewerSlug, agentd.PermHumanClipboard}}).Code
		},
		"profiles": func() int {
			return humanReq(t, f, http.MethodPatch, "/v1/spawn-profiles/shown", profileBody("shown", map[string]any{
				"permission_overrides": map[string]string{reviewerSlug: "grant", agentd.PermHumanClipboard: "grant"}})).Code
		},
	} {
		restore := agentd.StubApprovalWithSideEffectForTest(true, func() { assert.Equal(t, http.StatusOK, edit()) })
		rec := h.AskHuman(librarian, http.MethodPost, "/v1/library/rename", map[string]any{"kind": kind, "name": "shown", "to": "other"})
		restore()
		assert.Equal(t, http.StatusConflict, rec.Code, "%s: %s", kind, rec.Body.String())
	}
}

// A config bundle is judged while it is planned, so a refused profile leaves
// the bundle's other items unwritten too.
func TestLibraryConferral_ConfigBundleRefusesBeforeApplying(t *testing.T) {
	f := libraryAgent(t)
	require.NoError(t, db.GrantAgentPermission(librarian, agentd.PermConfigImport, "test"))
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/roles",
		map[string]any{"name": "conferral-bundled", "brief": "Review."}).Code)
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles",
		profileBody("bundled", grantsReviewer)).Code)
	rec := humanReq(t, f, http.MethodGet, "/v1/config-bundle/export?only=roles/conferral-bundled&only=profiles/bundled", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var b configbundle.Bundle
	testharness.DecodeJSON(t, rec, &b)
	_, err := db.DeleteSpawnProfile("bundled")
	require.NoError(t, err)
	_, err = db.DeleteRole("conferral-bundled")
	require.NoError(t, err)

	rec = agentReq(t, f, librarian, http.MethodPost, "/v1/config-bundle/import", map[string]any{"bundle": b, "apply": true})
	assert.NotEqual(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), agentd.PermPermissionsGrant)
	role, err := db.GetRole("conferral-bundled")
	require.NoError(t, err)
	assert.Nil(t, role, "nothing in the bundle applies")

	rec = humanReq(t, f, http.MethodPost, "/v1/config-bundle/import", map[string]any{"bundle": b, "apply": true})
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}
