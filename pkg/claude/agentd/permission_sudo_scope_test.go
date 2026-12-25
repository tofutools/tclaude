package agentd

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// holdings are the ways the stranger of maskedDenyWorld can hold slug without
// sudo. The group they join is beta.
var holdings = map[string]func(t *testing.T, slug string){
	"nothing": func(*testing.T, string) {},
	"agent grant": func(t *testing.T, slug string) {
		require.NoError(t, db.SetAgentPermissionOverride("stranger", slug, db.PermEffectGrant, "test"))
	},
	"agent grant for alpha": func(t *testing.T, slug string) {
		require.NoError(t, db.SetAgentPermissionOverrideWithScope("stranger", slug, db.PermEffectGrant, `{"group":["alpha"]}`, "test"))
	},
	"group grant": func(t *testing.T, slug string) { joinBetaWith(t, slug) },
	"group grant under an agent grant for beta": func(t *testing.T, slug string) {
		joinBetaWith(t, slug)
		require.NoError(t, db.SetAgentPermissionOverrideWithScope("stranger", slug, db.PermEffectGrant, `{"group":["beta"]}`, "test"))
	},
	"default": func(t *testing.T, slug string) {
		require.NoError(t, config.Save(&config.Config{Agent: &config.AgentConfig{DefaultPermissions: []string{slug}}}))
	},
	"umbrella": func(t *testing.T, _ string) {
		require.NoError(t, db.SetAgentPermissionOverride("stranger", PermGroupsAdmin, db.PermEffectGrant, "test"))
	},
	"denied, with a group grant, a default and the umbrella": func(t *testing.T, slug string) {
		joinBetaWith(t, slug)
		require.NoError(t, config.Save(&config.Config{Agent: &config.AgentConfig{DefaultPermissions: []string{slug}}}))
		require.NoError(t, db.SetAgentPermissionOverride("stranger", PermGroupsAdmin, db.PermEffectGrant, "test"))
		require.NoError(t, db.SetAgentPermissionOverride("stranger", slug, db.PermEffectDeny, "test"))
	},
}

func joinBetaWith(t *testing.T, slug string) {
	t.Helper()
	g, err := db.GetAgentGroupByName("beta")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{GroupID: g.ID, ConvID: "stranger"}))
	require.NoError(t, db.ReplaceAgentGroupPermissions(g.ID, []string{slug}, "test"))
}

func strangerMay(t *testing.T, slug, group string) bool {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, "http://test.invalid", nil)
	got, _, err := permissionAllowsAction(req, "stranger", slug, ActionContext{Group: group, structuralGroup: group})
	require.NoError(t, err)
	return got
}

// Outside its scope a sudo grant changes nothing, whatever the agent holds or
// is denied without it. Inside, it allows.
func TestScopedSudoAddsOnlyItsScope(t *testing.T) {
	const slug = PermGroupsRename
	for name, hold := range holdings {
		for _, sudoSlug := range []string{slug, PermGroupsAdmin} {
			t.Run(name+"/sudo of "+sudoSlug, func(t *testing.T) {
				maskedDenyWorld(t)
				hold(t, slug)
				groups := []string{"alpha", "beta", "gamma"}
				before := map[string]bool{}
				for _, g := range groups {
					before[g] = strangerMay(t, slug, g)
				}
				giveSudo(t, "stranger", sudoSlug, `{"group":["gamma"]}`)
				denied := name == "denied, with a group grant, a default and the umbrella"
				for _, g := range groups {
					want := before[g]
					if g == "gamma" {
						// The umbrella never answers past a deny of the permission itself.
						want = !(denied && sudoSlug == PermGroupsAdmin)
					}
					assert.Equal(t, want, strangerMay(t, slug, g), g)
				}
				// A second grant adds its own scope to the first.
				giveSudo(t, "stranger", slug, `{"group":["alpha"]}`)
				assert.True(t, strangerMay(t, slug, "alpha"))
				assert.Equal(t, before["beta"], strangerMay(t, slug, "beta"))
			})
		}
	}
}

// What an agent may confer with a sudo grant is what it could confer without
// it, plus what lies in the grant's own scope. Spawning and granting both ask
// checkGrantAttenuation.
func TestScopedSudoDoesNotWidenDelegation(t *testing.T) {
	const slug = PermGroupsRename
	const sudoScope = `{"group":["gamma"]}`
	conferred := map[string]bool{ // whether the sudo grant's scope covers it
		"": false, `{"group":["alpha"]}`: false, `{"group":["beta"]}`: false,
		`{"group":["gamma"]}`: true, `{"group":["alpha","gamma"]}`: false,
	}
	may := func(scope string) bool {
		return checkGrantAttenuation("stranger", grantConferee{}, []conferredGrant{{Slug: slug, Scope: scope}}) == nil
	}
	for name, hold := range holdings {
		t.Run(name, func(t *testing.T) {
			maskedDenyWorld(t)
			hold(t, slug)
			before := map[string]bool{}
			for scope := range conferred {
				before[scope] = may(scope)
			}
			giveSudo(t, "stranger", slug, sudoScope)
			for scope, inSudo := range conferred {
				if name == "nothing" {
					// Conferring what one does not hold is allowed as such; holding
					// it by sudo alone brings the sudo grant's limit with it.
					assert.Equal(t, inSudo, may(scope), "%q", scope)
					continue
				}
				assert.Equal(t, before[scope] || inSudo, may(scope), "%q", scope)
			}
		})
	}
}

// The listing shows what the agent holds and the sudo grant, with its scope
// and its end.
func TestListingShowsStandingSourceAndSudo(t *testing.T) {
	const slug = PermGroupsRename
	for name, want := range map[string]string{
		"nothing": "", "agent grant": "override + ", "agent grant for alpha": "override [group=alpha] + ",
		"group grant": "group + ", "default": "default + ", "umbrella": "override + ",
		"denied, with a group grant, a default and the umbrella": "",
	} {
		maskedDenyWorld(t)
		holdings[name](t, slug)
		giveSudo(t, "stranger", slug, `{"group":["gamma"]}`)
		grants, err := db.ListActiveSudoGrants("stranger")
		require.NoError(t, err)
		state, err := snapshotPermissions()
		require.NoError(t, err)
		_, _, provenance, _ := effectivePermsFor(state, "stranger", ownerImpliedSlugsFor("stranger"))
		assert.Equal(t, want+"sudo [group=gamma] until "+rfc3339(grants[0].ExpiresAt), provenance[slug], name)
	}
	maskedDenyWorld(t)
	giveSudo(t, "owner", PermGroupsRename, "")
	state, err := snapshotPermissions()
	require.NoError(t, err)
	_, ownerAdded, provenance, _ := effectivePermsFor(state, "owner", ownerImpliedSlugsFor("owner"))
	assert.Regexp(t, `^owner.* \+ sudo until `, provenance[slug], "a sudo grant without a scope hides nothing either")
	assert.NotContains(t, ownerAdded, slug)
}

// The audit log names the sudo grant only for what it allowed.
func TestAuditNamesTheSourceThatAllowed(t *testing.T) {
	const slug = PermGroupsRename
	maskedDenyWorld(t)
	holdings["agent grant for alpha"](t, slug)
	giveSudo(t, "stranger", slug, `{"group":["gamma"]}`)
	giveSudo(t, "stranger", slug, `{"group":["alpha","beta"]}`)
	grants, err := db.ListActiveSudoGrants("stranger")
	require.NoError(t, err)
	require.Len(t, grants, 2)
	byScope := map[string]int64{}
	for _, g := range grants {
		byScope[g.ScopeJSON] = g.ID
	}
	req, _ := http.NewRequest(http.MethodPost, "http://test.invalid", nil)
	for group, want := range map[string]struct {
		id      int64
		matched string
	}{
		"alpha": {0, "group=alpha"},
		"beta":  {byScope[`{"group":["alpha","beta"]}`], "group=alpha,beta"},
		"gamma": {byScope[`{"group":["gamma"]}`], "group=gamma"},
		"delta": {0, ""},
	} {
		actx := ActionContext{Group: group, structuralGroup: group}
		_, matched, err := permissionAllowsAction(req, "stranger", slug, actx)
		require.NoError(t, err)
		assert.Equal(t, want.matched, matched, group)
		assert.Equal(t, want.id, loadBearingSudoGrantID(req, "stranger", slug, actx), group)
	}
	assert.Equal(t, "stranger", auditedCaller("stranger", slug), "no grant covers an action nobody described")
}

// A grant with a use limit is spent only on what nothing else covers, and the
// next one of the same permission takes over once it is used up.
func TestScopedSudoUsesAreSpentOnlyWhereNeeded(t *testing.T) {
	const slug = PermGroupsRename
	maskedDenyWorld(t)
	holdings["agent grant for alpha"](t, slug)
	limited := func(scope string, until time.Duration) int64 {
		id, err := db.InsertSudoGrant(&db.SudoGrant{ConvID: "stranger", Slug: slug, ScopeJSON: scope, GrantedBy: "test",
			GrantedAt: time.Now(), ExpiresAt: time.Now().Add(until), UsesLimit: 1, UsesLeft: 1})
		require.NoError(t, err)
		return id
	}
	limited(`{"group":["alpha","beta"]}`, time.Minute)
	limited(`{"group":["gamma"]}`, time.Hour)
	try := func(group string) bool {
		req, _ := http.NewRequest(http.MethodPost, "http://test.invalid", nil)
		req, meter := withSudoUseMeter(req)
		actx := ActionContext{Group: group, structuralGroup: group}
		ok, _, err := permissionAllowsAction(req, "stranger", slug, actx)
		require.NoError(t, err)
		if ok {
			w := httptest.NewRecorder()
			require.True(t, spendSudoUse(w, req, "stranger", slug, actx))
			again, _, _ := permissionAllowsAction(req, "stranger", slug, actx)
			assert.True(t, again, "a later check of the same request")
		}
		meter.settle(ok)
		return ok
	}
	assert.True(t, try("alpha"))
	assert.True(t, try("alpha"), "the agent's own grant covers it, so no use went")
	assert.True(t, try("beta"))
	assert.False(t, try("beta"), "used up")
	assert.True(t, try("gamma"), "the next grant")
	assert.False(t, try("gamma"))
	assert.True(t, try("alpha"))
}

// A launch check that asks whether the operator pinned a dimension is not
// tightened by a sudo grant that was not needed.
func TestScopePinsDimensionWithSudo(t *testing.T) {
	maskedDenyWorld(t)
	const slug = PermGroupsMembersSpawn
	actx := ActionContext{Group: "alpha", SpawnProfile: "p"}
	req, _ := http.NewRequest(http.MethodPost, "http://test.invalid", nil)
	giveSudo(t, "stranger", slug, `{"group":["alpha"],"spawn_profile":["p"]}`)
	assert.True(t, scopePinsDimension(req, "stranger", slug, actx, ScopeDimSpawnProfile))
	require.NoError(t, db.SetAgentPermissionOverrideWithScope("stranger", slug, db.PermEffectGrant, `{"group":["alpha"]}`, "test"))
	assert.False(t, scopePinsDimension(req, "stranger", slug, actx, ScopeDimSpawnProfile))
}

// A grant with a use limit lifts a deny only in its scope too, and is not
// spent on what it does not allow.
func TestScopedSudoWithUsesOverADeny(t *testing.T) {
	const slug = PermGroupsRename
	maskedDenyWorld(t)
	require.NoError(t, db.SetAgentPermissionOverride("owner", slug, db.PermEffectDeny, "test"))
	_, err := db.InsertSudoGrant(&db.SudoGrant{ConvID: "owner", Slug: slug, ScopeJSON: `{"group":["beta"]}`, GrantedBy: "test",
		GrantedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour), UsesLimit: 1, UsesLeft: 1})
	require.NoError(t, err)
	req, _ := http.NewRequest(http.MethodPost, "http://test.invalid", nil)
	req, _ = withSudoUseMeter(req)
	for group, want := range map[string]bool{"alpha": false, "beta": true} {
		actx := ActionContext{Group: group, structuralGroup: group}
		got, _, err := permissionAllowsAction(req, "owner", slug, actx)
		require.NoError(t, err)
		assert.Equal(t, want, got, group)
		_, spends := limitedSudoSource(req, "owner", slug, actx)
		assert.Equal(t, want, spends, group)
	}
}
