package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// JOH-350 / JOH-354: a template agent's launch config becomes "pick a stored
// spawn profile", and — the heart of JOH-354's close — the referenced profile's
// birth-time PERMISSIONS + owner default now actually ride onto the spawned
// agent at deploy, not just its launch fields. These flow tests assert that at
// the real access surfaces (group ownership + per-conv permission overrides),
// plus the composition precedence and the legacy-inline compatibility path.

// Scenario: a profile carries is_owner + a grant AND a deny override; a template
// agent references it and nothing else. Instantiating must make the agent a
// group owner and apply BOTH overrides to the spawned conv — the profile is the
// single unit of launch config + access.
func TestGroupTemplate_ProfileCarriesPermissionsAndOwnerAtDeploy(t *testing.T) {
	f := newFlow(t)

	require.Equalf(t, http.StatusCreated, createProfile(t, f, map[string]any{
		"name":     "lead-kit",
		"model":    "haiku",
		"is_owner": true,
		"permission_overrides": map[string]any{
			agentd.PermGroupsMembersSpawn: "grant",
			agentd.PermMessageDirect:      "deny",
		},
	}).Code, "create profile")

	require.Equalf(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/templates", map[string]any{
		"name": "crew",
		"agents": []map[string]any{
			{"name": "lead", "spawn_profile": "lead-kit"},
		},
	}).Code, "create template")

	rec := humanReq(t, f, http.MethodPost, "/v1/templates/crew/instantiate",
		map[string]any{"group_name": "voyage"})
	require.Equalf(t, http.StatusCreated, rec.Code, "instantiate: %s", rec.Body.String())
	var res instantiateResult
	testharness.DecodeJSON(t, rec, &res)
	require.Equal(t, 1, res.Spawned)
	require.Equal(t, 0, res.Failed, "no spawn failures: %+v", res.Agents)
	agentd.WaitForBackgroundForTest()

	leadConv := res.Agents[0].ConvID
	require.NotEmpty(t, leadConv)
	// The per-agent result reports the owner + the granted slug (the deny is not
	// a "grant", so it is not listed there).
	assert.True(t, res.Agents[0].Owner, "result reports the profile's owner default")
	assert.Contains(t, res.Agents[0].Granted, agentd.PermGroupsMembersSpawn, "result reports the profile grant")

	// Real surfaces: the profile launched the agent (its model), owns the group,
	// and both overrides landed on the conv.
	model, ok := f.World.SpawnModel(leadConv)
	require.True(t, ok)
	assert.Equal(t, "haiku", model, "the profile's launch fields still apply")

	g, err := db.GetAgentGroupByName("voyage")
	require.NoError(t, err)
	require.NotNil(t, g)
	assert.True(t, ownsGroup(t, g.ID, leadConv), "the profile's is_owner made the agent a group owner")

	overrides, err := db.ListAgentPermissionOverridesForConv(leadConv)
	require.NoError(t, err)
	assert.Equal(t, "grant", overrides[agentd.PermGroupsMembersSpawn], "profile grant applied at deploy")
	assert.Equal(t, "deny", overrides[agentd.PermMessageDirect], "profile deny applied at deploy")
}

// Scenario: composition precedence. A profile DENIES a slug; the agent's own
// inline permission list GRANTS the same slug. The inline grant is the highest
// tier, so it wins — the spawned conv ends up granted, not denied.
func TestGroupTemplate_InlineGrantWinsOverProfileDeny(t *testing.T) {
	f := newFlow(t)

	require.Equalf(t, http.StatusCreated, createProfile(t, f, map[string]any{
		"name": "locked",
		"permission_overrides": map[string]any{
			agentd.PermGroupsMembersSpawn: "deny",
		},
	}).Code, "create profile")

	require.Equalf(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/templates", map[string]any{
		"name": "team",
		"agents": []map[string]any{
			// Inline grant of the slug the profile denies — inline wins.
			{"name": "lead", "spawn_profile": "locked", "permissions": []string{agentd.PermGroupsMembersSpawn}},
		},
	}).Code, "create template")

	rec := humanReq(t, f, http.MethodPost, "/v1/templates/team/instantiate",
		map[string]any{"group_name": "g1"})
	require.Equalf(t, http.StatusCreated, rec.Code, "instantiate: %s", rec.Body.String())
	var res instantiateResult
	testharness.DecodeJSON(t, rec, &res)
	require.Equal(t, 1, res.Spawned)
	agentd.WaitForBackgroundForTest()

	overrides, err := db.ListAgentPermissionOverridesForConv(res.Agents[0].ConvID)
	require.NoError(t, err)
	assert.Equal(t, "grant", overrides[agentd.PermGroupsMembersSpawn],
		"the agent's inline grant overrides the profile's deny")
}

// Scenario: composition precedence, the other direction. A ROLE grants a slug
// (its default), the agent's profile DENIES it, and there is no inline grant.
// The profile override is a higher tier than the role default, so the spawned
// conv ends up DENIED — the behaviour-changing path of the new tri-state
// composition (pre-cutover a role grant could never be turned into a deny).
func TestGroupTemplate_ProfileDenyOverridesRoleGrant(t *testing.T) {
	f := newFlow(t)

	require.Equalf(t, http.StatusCreated, createRole(t, f, map[string]any{
		"name":        "spawner",
		"permissions": []string{agentd.PermGroupsMembersSpawn},
	}).Code, "create role")
	require.Equalf(t, http.StatusCreated, createProfile(t, f, map[string]any{
		"name": "no-spawn",
		"permission_overrides": map[string]any{
			agentd.PermGroupsMembersSpawn: "deny",
		},
	}).Code, "create profile")

	require.Equalf(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/templates", map[string]any{
		"name": "team",
		"agents": []map[string]any{
			// role_ref grants groups.members.spawn, profile denies it, no inline override.
			{"name": "lead", "role_ref": "spawner", "spawn_profile": "no-spawn"},
		},
	}).Code, "create template")

	rec := humanReq(t, f, http.MethodPost, "/v1/templates/team/instantiate",
		map[string]any{"group_name": "g1"})
	require.Equalf(t, http.StatusCreated, rec.Code, "instantiate: %s", rec.Body.String())
	var res instantiateResult
	testharness.DecodeJSON(t, rec, &res)
	require.Equal(t, 1, res.Spawned)
	require.Equal(t, 0, res.Failed, "no spawn failures: %+v", res.Agents)
	agentd.WaitForBackgroundForTest()

	overrides, err := db.ListAgentPermissionOverridesForConv(res.Agents[0].ConvID)
	require.NoError(t, err)
	assert.Equal(t, "deny", overrides[agentd.PermGroupsMembersSpawn],
		"the profile's deny overrides the role's default grant")
	// And the deny is not reported as a grant on the per-agent result.
	assert.NotContains(t, res.Agents[0].Granted, agentd.PermGroupsMembersSpawn,
		"a denied slug is not listed as granted")
}

// Scenario: LEGACY compatibility (no migration). A template authored before the
// profile-picker cutover carries inline permissions + is_owner and NO profile.
// Those must still apply at deploy — the backend honours the inline fields so a
// pre-cutover template (or a bundled starter that still lists inline grants)
// keeps deploying its escalated leads correctly.
func TestGroupTemplate_LegacyInlinePermsAndOwnerStillApplyAtDeploy(t *testing.T) {
	f := newFlow(t)

	require.Equalf(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/templates", map[string]any{
		"name": "legacy",
		"agents": []map[string]any{
			{"name": "lead", "is_owner": true, "permissions": []string{agentd.PermGroupsMembersSpawn}},
		},
	}).Code, "create template")

	rec := humanReq(t, f, http.MethodPost, "/v1/templates/legacy/instantiate",
		map[string]any{"group_name": "old"})
	require.Equalf(t, http.StatusCreated, rec.Code, "instantiate: %s", rec.Body.String())
	var res instantiateResult
	testharness.DecodeJSON(t, rec, &res)
	require.Equal(t, 1, res.Spawned)
	agentd.WaitForBackgroundForTest()

	leadConv := res.Agents[0].ConvID
	g, err := db.GetAgentGroupByName("old")
	require.NoError(t, err)
	require.NotNil(t, g)
	assert.True(t, ownsGroup(t, g.ID, leadConv), "inline is_owner still makes the agent a group owner")
	overrides, err := db.ListAgentPermissionOverridesForConv(leadConv)
	require.NoError(t, err)
	assert.Equal(t, "grant", overrides[agentd.PermGroupsMembersSpawn], "inline permission grant still applies")
}

// exportEnvelopeRaw decodes an export as a generic map so a test can re-POST the
// WHOLE envelope (including the embedded profiles/roles arrays) to import,
// faithfully round-tripping every field the daemon emitted.
func exportRaw(t *testing.T, f *testharness.Flow, name string) map[string]any {
	t.Helper()
	rec := humanReq(t, f, http.MethodGet, "/v1/templates/"+name+"/export", nil)
	require.Equalf(t, http.StatusOK, rec.Code, "export: %s", rec.Body.String())
	var raw map[string]any
	testharness.DecodeJSON(t, rec, &raw)
	return raw
}

// Scenario (JOH-350 portability): a template references a spawn profile. Export
// must embed the full profile definition; importing on a machine where that
// profile is MISSING must materialize it by name (so the imported template is
// instantiable), and importing where a same-named profile already EXISTS must
// keep the local one and warn (sacred edits) — mirroring the roles embed rule.
func TestTemplateExportImport_EmbedsAndMaterializesProfile(t *testing.T) {
	f := newFlow(t)

	require.Equalf(t, http.StatusCreated, createRole(t, f, map[string]any{
		"name": "shipped-role", "brief": "Portable role guidance.",
	}).Code, "create role")
	require.Equalf(t, http.StatusCreated, createProfile(t, f, map[string]any{
		"name":            "shipped-kit",
		"role_ref":        "shipped-role",
		"model":           "haiku",
		"is_owner":        true,
		"disabled":        true,
		"disabled_reason": "provider maintenance",
		"permission_overrides": map[string]any{
			agentd.PermGroupsMembersSpawn: "grant",
		},
	}).Code, "create profile")
	require.Equalf(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/templates", map[string]any{
		"name":   "shipper",
		"agents": []map[string]any{{"name": "lead", "spawn_profile": "shipped-kit"}},
	}).Code, "create template")

	env := exportRaw(t, f, "shipper")
	assert.Equal(t, float64(3), env["format_version"],
		"version 3 preserves the explicit disabled state independently of its reason")
	profiles, _ := env["profiles"].([]any)
	require.Len(t, profiles, 1, "export embeds the referenced profile")
	p0, _ := profiles[0].(map[string]any)
	assert.Equal(t, "shipped-kit", p0["name"], "embedded profile carries its definition")
	assert.Equal(t, true, p0["is_owner"], "embedded profile carries its owner default")
	assert.Equal(t, true, p0["disabled"], "embedded profile carries its disable switch")
	assert.Equal(t, "provider maintenance", p0["disabled_reason"],
		"embedded profile carries its spawn safety state")
	assert.Equal(t, "shipped-role", p0["role_ref"], "embedded profile carries its role preset")
	roles, _ := env["roles"].([]any)
	require.Len(t, roles, 1, "export embeds the role referenced indirectly by the profile")
	r0, _ := roles[0].(map[string]any)
	assert.Equal(t, "shipped-role", r0["name"])

	// Simulate importing on a machine that lacks both presets. Import must
	// materialize the role before validating/materializing the profile.
	_, err := db.DeleteSpawnProfile("shipped-kit")
	require.NoError(t, err, "delete local profile to simulate a fresh machine")
	_, err = db.DeleteRole("shipped-role")
	require.NoError(t, err, "delete local role to simulate a fresh machine")

	rec := humanReq(t, f, http.MethodPost, "/v1/templates/import?as=shipper2", env)
	require.Equalf(t, http.StatusCreated, rec.Code, "import (missing profile): %s", rec.Body.String())
	revivedRole, err := db.GetRole("shipped-role")
	require.NoError(t, err)
	require.NotNil(t, revivedRole, "import materializes the profile's role preset first")
	var ir tmplImportResult
	testharness.DecodeJSON(t, rec, &ir)
	assert.Contains(t, ir.Warnings, `imported spawn profile "shipped-kit"`, "materialized the missing profile")

	got, err := db.GetSpawnProfile("shipped-kit")
	require.NoError(t, err)
	require.NotNil(t, got, "profile materialized on import")
	require.NotNil(t, got.IsOwner)
	assert.True(t, *got.IsOwner, "materialized profile keeps its owner default")
	assert.True(t, got.Disabled, "materialized profile remains disabled")
	assert.Equal(t, "provider maintenance", got.DisabledReason,
		"materialized profile remains disabled")
	assert.Equal(t, db.Grant(), got.PermissionOverrides[agentd.PermGroupsMembersSpawn], "materialized profile keeps its overrides")

	// The imported template's agent still references the materialized profile by
	// name. Its disabled state intentionally blocks instantiation until enabled.
	tmpl, err := db.GetGroupTemplate("shipper2")
	require.NoError(t, err)
	require.NotNil(t, tmpl)
	require.Len(t, tmpl.Agents, 1)
	assert.Equal(t, "shipped-kit", tmpl.Agents[0].SpawnProfile, "profile reference preserved on import")

	// Now re-import AGAIN (profile now exists locally, possibly user-edited): the
	// importer must KEEP the local profile and warn, never overwrite.
	rec = humanReq(t, f, http.MethodPost, "/v1/templates/import?as=shipper3", env)
	require.Equalf(t, http.StatusCreated, rec.Code, "import (existing profile): %s", rec.Body.String())
	testharness.DecodeJSON(t, rec, &ir)
	assert.Contains(t, ir.Warnings, `spawn profile "shipped-kit" already exists here — kept the local version (import never overwrites a profile)`,
		"existing profile kept local + warned")
}

func TestTemplateImport_V2ProfileReasonBackfillsDisabledState(t *testing.T) {
	f := newFlow(t)
	env := map[string]any{
		"format": "tclaude-task-force", "format_version": 2,
		"template": map[string]any{
			"name":   "legacy-force",
			"agents": []map[string]any{{"name": "worker", "spawn_profile": "legacy-paused"}},
		},
		"profiles": []map[string]any{{
			"name": "legacy-paused", "disabled_reason": "legacy provider outage",
		}},
	}
	rec := humanReq(t, f, http.MethodPost, "/v1/templates/import", env)
	require.Equalf(t, http.StatusCreated, rec.Code, "import body=%s", rec.Body.String())
	got, err := db.GetSpawnProfile("legacy-paused")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.True(t, got.Disabled)
	assert.Equal(t, "legacy provider outage", got.DisabledReason)
}

func TestTemplateImport_V3RequiresExplicitProfileDisabledState(t *testing.T) {
	f := newFlow(t)
	env := map[string]any{
		"format": "tclaude-task-force", "format_version": 3,
		"template": map[string]any{
			"name":   "ambiguous-force",
			"agents": []map[string]any{{"name": "worker", "spawn_profile": "ambiguous"}},
		},
		"profiles": []map[string]any{{
			"name": "ambiguous", "disabled_reason": "old outage",
		}},
	}
	rec := humanReq(t, f, http.MethodPost, "/v1/templates/import", env)
	assert.Equalf(t, http.StatusBadRequest, rec.Code, "import body=%s", rec.Body.String())
	assert.Contains(t, rec.Body.String(), "missing disabled")
}

// Scenario: templateToJSON derives effective_is_owner — the owner bit a deploy
// would grant across the tiers (ref profile default → profile_inline tri-state
// → legacy flag) — so thin clients (the CLI's owner column) see profile-granted
// ownership without re-resolving registry refs. Ref-granted = true; explicit
// inline false over the same ref = false; plain member = false.
func TestGroupTemplate_EffectiveIsOwnerDerivedInWire(t *testing.T) {
	f := newFlow(t)

	require.Equalf(t, http.StatusCreated,
		createProfile(t, f, map[string]any{"name": "boss-kit", "is_owner": true}).Code, "create owner profile")

	require.Equalf(t, http.StatusCreated, humanReq(t, f, http.MethodPost, "/v1/templates", map[string]any{
		"name": "drawing-board",
		"agents": []map[string]any{
			{"name": "chair", "spawn_profile": "boss-kit"},
			{"name": "guest"},
			{"name": "observer", "spawn_profile": "boss-kit",
				"profile_inline": map[string]any{"is_owner": false}},
			// Legacy flag raises past an explicit inline false (highest tier) —
			// the derived bit must show what deploy actually grants.
			{"name": "captain", "is_owner": true,
				"profile_inline": map[string]any{"is_owner": false}},
		},
	}).Code, "create template")

	rec := humanReq(t, f, http.MethodGet, "/v1/templates/drawing-board", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var got struct {
		Agents []struct {
			Name             string `json:"name"`
			IsOwner          bool   `json:"is_owner"`
			EffectiveIsOwner bool   `json:"effective_is_owner"`
		} `json:"agents"`
	}
	testharness.DecodeJSON(t, rec, &got)
	require.Len(t, got.Agents, 4)
	byName := map[string]bool{}
	for _, a := range got.Agents {
		byName[a.Name] = a.EffectiveIsOwner
		assert.Equal(t, a.Name == "captain", a.IsOwner, "only captain carries the legacy flag")
	}
	assert.True(t, byName["chair"], "ref profile's owner default surfaces as effective_is_owner")
	assert.False(t, byName["guest"], "plain member is not an owner")
	assert.False(t, byName["observer"], "explicit profile_inline.is_owner=false wins over the ref default")
	assert.True(t, byName["captain"], "the legacy flag's raise over an inline false is reflected, not hidden")
}
