package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/configbundle"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// A file with several roles and profiles is one question to the operator, whether the caller
// lacks what the file gives, or the permission to import as well.

func approving(t *testing.T, yes bool) *[]agentd.CapturedApproval {
	t.Helper()
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	shown, restore := agentd.StubCapturingApprovalForTest(yes)
	t.Cleanup(restore)
	return shown
}

func exportOf(t *testing.T, f *testharness.Flow, path string) map[string]any {
	t.Helper()
	rec := humanReq(t, f, http.MethodGet, path, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out map[string]any
	testharness.DecodeJSON(t, rec, &out)
	return out
}

func TestHandOutPlan_ProfileImportAsksOnce(t *testing.T) {
	for name, slugs := range map[string][]string{"may import": {agentd.PermProfilesManage}, "may not": nil} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			f.HaveGroup("alpha")
			f.HaveMember("alpha", librarian)
			for _, slug := range slugs {
				require.NoError(t, db.GrantAgentPermission(librarian, slug, "test"))
			}
			body := map[string]any{"format": "tclaude-spawn-profiles", "format_version": 4, "profiles": []map[string]any{
				{"name": "one", "harness": "claude", "disabled": false, "aliases": []string{"uno"}, "from_a_later_version": 1,
					"permission_overrides": map[string]string{reviewerSlug: "grant"}},
				{"name": "two", "harness": "claude", "disabled": false, "permission_overrides": map[string]string{agentd.PermHumanNotify: "grant"}},
			}}
			shown := approving(t, true)
			rec := (&chatFlow{T: t, F: f}).AskHuman(librarian, http.MethodPost, "/v1/spawn-profiles/import", body)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Len(t, *shown, 1)
			for _, want := range []string{`"one", from now on also as "uno"`, `"two"`, "- " + reviewerSlug, "- " + agentd.PermHumanNotify} {
				assert.Contains(t, (*shown)[0].Body, want)
			}
		})
	}
}

func TestHandOutPlan_ConfigBundleAsksOnce(t *testing.T) {
	for name, slugs := range map[string][]string{"may import": {agentd.PermConfigImport}, "may not": nil} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			f.HaveGroup("alpha")
			f.HaveMember("alpha", librarian)
			for _, slug := range slugs {
				require.NoError(t, db.GrantAgentPermission(librarian, slug, "test"))
			}
			require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/roles",
				map[string]any{"name": "bundled-role", "permissions": []string{reviewerSlug}}).Code)
			require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles",
				profileBody("bundled", map[string]any{"role_refs": []string{"bundled-role"}})).Code)
			rec := humanReq(t, f, http.MethodGet, "/v1/config-bundle/export?only=roles/bundled-role&only=profiles/bundled", nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var b configbundle.Bundle
			testharness.DecodeJSON(t, rec, &b)
			_, err := db.DeleteSpawnProfile("bundled")
			require.NoError(t, err)
			_, err = db.DeleteRole("bundled-role")
			require.NoError(t, err)

			if len(slugs) > 0 {
				rec = agentReq(t, f, librarian, http.MethodPost, "/v1/config-bundle/import", map[string]any{"bundle": b})
				require.Equal(t, http.StatusOK, rec.Code, "a preview: %s", rec.Body.String())
				assert.Contains(t, rec.Body.String(), "needs_human")
			}
			apply := map[string]any{"bundle": b, "apply": true}
			h := &chatFlow{T: t, F: f}
			approving(t, false)
			require.Equal(t, http.StatusForbidden, h.AskHuman(librarian, http.MethodPost, "/v1/config-bundle/import", apply).Code)
			role, err := db.GetRole("bundled-role")
			require.NoError(t, err)
			require.Nil(t, role, "declined: nothing is written")

			shown := approving(t, true)
			rec = h.AskHuman(librarian, http.MethodPost, "/v1/config-bundle/import", apply)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Len(t, *shown, 1)
			assert.Contains(t, (*shown)[0].Body, `the role "bundled-role"`)
			assert.Contains(t, (*shown)[0].Body, `the spawn profile "bundled"`, "it gives what its role does")
			prof, err := db.GetSpawnProfile("bundled")
			require.NoError(t, err)
			require.NotNil(t, prof)
			assert.Equal(t, []string{"bundled-role"}, prof.RoleRefs)
		})
	}
}

// The operator is not asked about an import that cannot go through, and the caller hears why.
func TestHandOutPlan_NoPopupForWhatFailsAnyway(t *testing.T) {
	for name, slugs := range map[string][]string{"may import": {agentd.PermProfilesManage}, "may not": nil} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			f.HaveGroup("alpha")
			f.HaveMember("alpha", librarian)
			for _, slug := range slugs {
				require.NoError(t, db.GrantAgentPermission(librarian, slug, "test"))
			}
			require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles", profileBody("two", nil)).Code)
			shown := approving(t, true)
			rec := (&chatFlow{T: t, F: f}).AskHuman(librarian, http.MethodPost, "/v1/spawn-profiles/import", map[string]any{
				"format": "tclaude-spawn-profiles", "format_version": 4, "profiles": []map[string]any{
					{"name": "one", "harness": "claude", "disabled": false, "permission_overrides": map[string]string{reviewerSlug: "grant"}},
					{"name": "two", "harness": "claude", "disabled": false},
				}})
			assert.GreaterOrEqual(t, rec.Code, 400)
			assert.Contains(t, rec.Body.String(), "already exists")
			assert.Empty(t, *shown)
		})
	}
}

// What the operator approves for the file's roles is no yes to other owner scopes of a template.
func TestHandOutPlan_TemplateRolesAndOwnerScopesAreTwoQuestions(t *testing.T) {
	f := newTemplateScribeFlow(t)
	for _, slug := range []string{agentd.PermGroupsSettingsOwnerScopes, agentd.PermPermissionsRevoke} {
		require.NoError(t, db.GrantAgentPermission(templateScribe, slug, "test"))
	}
	env := crewExportWithScopes(t, f, "")
	env["roles"] = []map[string]any{{"name": "brought", "permissions": []string{reviewerSlug}}}
	shown := approving(t, true)
	rec := (&chatFlow{T: t, F: f}).AskHuman(templateScribe, http.MethodPost, "/v1/templates/import?update=true", env)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Len(t, *shown, 2)
}

func TestHandOutPlan_FirstGateNamesTheWholeFile(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	f.HaveMember("alpha", librarian)
	shown := approving(t, true)
	h := &chatFlow{T: t, F: f}
	profiles := func(all ...map[string]any) map[string]any {
		return map[string]any{"format": "tclaude-spawn-profiles", "format_version": 4, "profiles": all}
	}
	rec := h.AskHuman(librarian, http.MethodPost, "/v1/spawn-profiles/import", profiles(
		map[string]any{"name": "gives", "harness": "claude", "disabled": false, "permission_overrides": map[string]string{reviewerSlug: "grant"}},
		map[string]any{"name": "plain", "harness": "claude", "disabled": false}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, *shown, 1)
	assert.Contains(t, (*shown)[0].Body, `The file has "profiles/gives", "profiles/plain"`)

	many := make([]map[string]any, 60_000)
	for i := range many {
		many[i] = map[string]any{}
	}
	rec = h.AskHuman(librarian, http.MethodPost, "/v1/spawn-profiles/import", profiles(many...))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "too many items")
	assert.Len(t, *shown, 1, "nobody is asked")
}

// Without --ask-human a template import leaves out what the caller may not add, as before.
func TestHandOutPlan_TemplateImportAsksOnce(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	f.HaveMember("alpha", librarian)
	require.NoError(t, db.GrantAgentPermission(librarian, agentd.PermTemplatesManage, "test"))
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/roles",
		map[string]any{"name": "carried-role", "permissions": []string{reviewerSlug}}).Code)
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/spawn-profiles",
		profileBody("carried", map[string]any{"role_refs": []string{"carried-role"}})).Code)
	require.Equal(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/templates", map[string]any{
		"name": "team", "agents": []map[string]any{{"name": "dev", "spawn_profile": "carried"}}}).Code)
	env := exportOf(t, f, "/v1/templates/team/export")
	_, err := db.DeleteGroupTemplate("team")
	require.NoError(t, err)
	_, err = db.DeleteSpawnProfile("carried")
	require.NoError(t, err)
	_, err = db.DeleteRole("carried-role")
	require.NoError(t, err)

	rec := agentReq(t, f, librarian, http.MethodPost, "/v1/templates/import?as=without", env)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "was not imported")
	assert.Contains(t, rec.Body.String(), "--ask-human")
	_, err = db.DeleteSpawnProfile("carried") // it gives nothing without its role
	require.NoError(t, err)

	shown := approving(t, true)
	rec = (&chatFlow{T: t, F: f}).AskHuman(librarian, http.MethodPost, "/v1/templates/import", env)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Len(t, *shown, 1)
	assert.Contains(t, (*shown)[0].Body, "- "+reviewerSlug)
	role, err := db.GetRole("carried-role")
	require.NoError(t, err)
	assert.NotNil(t, role)
	prof, err := db.GetSpawnProfile("carried")
	require.NoError(t, err)
	assert.NotNil(t, prof)
}
