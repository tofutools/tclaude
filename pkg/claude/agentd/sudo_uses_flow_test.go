package agentd_test

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

func haveLimitedSpawnSudo(t *testing.T, conv string, uses int64) int64 {
	t.Helper()
	now := time.Now()
	id, err := db.InsertSudoGrant(&db.SudoGrant{ConvID: conv, Slug: agentd.PermGroupsMembersSpawn,
		GrantedAt: now, ExpiresAt: now.Add(time.Hour), GrantedBy: "test", UsesLimit: uses, UsesLeft: uses})
	require.NoError(t, err)
	return id
}

func sudoUsesLeft(t *testing.T, id int64) int64 {
	t.Helper()
	grant, err := db.GetSudoGrant(id)
	require.NoError(t, err)
	return grant.UsesLeft
}

func spawnCapableLead(t *testing.T, f *testharness.Flow) string {
	t.Helper()
	const lead = "sudouses-aaaa-bbbb-cccc-000000000001"
	f.HaveGroup("alpha")
	haveSpawnCapableMember(t, f, "alpha", lead)
	return lead
}

// Scenario: "any group for an hour, at most 2 agents". The third spawn is
// refused with time left, and the last use works like any other.
func TestSudoUses_LimitEndsTheGrantBeforeItsTime(t *testing.T) {
	f := newFlow(t)
	lead := spawnCapableLead(t, f)
	id := haveLimitedSpawnSudo(t, lead, 2)

	first := spawnAttempt(t, f, lead, "alpha", "one")
	require.Equalf(t, http.StatusOK, first.Code, "body=%s", first.Body)
	assert.Equal(t, int64(1), sudoUsesLeft(t, id))

	last := spawnAttempt(t, f, lead, "alpha", "two")
	require.Equalf(t, http.StatusOK, last.Code, "the last use is a use; body=%s", last.Body)
	assert.Equal(t, int64(0), sudoUsesLeft(t, id))

	over := spawnAttempt(t, f, lead, "alpha", "three")
	assert.Equalf(t, http.StatusForbidden, over.Code, "body=%s", over.Body)
	assert.Equal(t, int64(0), sudoUsesLeft(t, id))
}

// A spawn refused after the gate, and one that fails to start, spawned nothing.
func TestSudoUses_FailedSpawnGivesItsUseBack(t *testing.T) {
	f := newFlow(t)
	lead := spawnCapableLead(t, f)
	id := haveLimitedSpawnSudo(t, lead, 1)

	refused := agentReq(t, f, lead, http.MethodPost, "/v1/groups/alpha/spawn",
		map[string]any{"name": "bad", "harness": "no-such-harness"})
	require.Equalf(t, http.StatusBadRequest, refused.Code, "body=%s", refused.Body.String())
	assert.Equal(t, int64(1), sudoUsesLeft(t, id))

	ok := spawnAttempt(t, f, lead, "alpha", "good")
	require.Equalf(t, http.StatusOK, ok.Code, "the use came back; body=%s", ok.Body)
	assert.Equal(t, int64(0), sudoUsesLeft(t, id))
}

// Standing authority pays for the spawn, so the grant is not what allowed it.
func TestSudoUses_StandingAccessSpendsNothing(t *testing.T) {
	f := newFlow(t)
	lead := spawnCapableLead(t, f)
	require.NoError(t, db.SetAgentPermissionOverride(lead, agentd.PermGroupsMembersSpawn, db.PermEffectGrant, "test"))
	id := haveLimitedSpawnSudo(t, lead, 1)

	ok := spawnAttempt(t, f, lead, "alpha", "one")
	require.Equalf(t, http.StatusOK, ok.Code, "body=%s", ok.Body)
	assert.Equal(t, int64(1), sudoUsesLeft(t, id))
}

func TestSudoUses_DashboardGrantValidatesTheLimit(t *testing.T) {
	c := newStewardCarryFlow(t)
	steward := c.Summon()
	grant := func(slug string, uses int) int {
		return c.Post("/api/sudo", map[string]any{"agent_id": c.AgentID(steward), "slugs": []string{slug},
			"duration": "5m", "uses": map[string]int{slug: uses}}).Code
	}
	assert.Equal(t, http.StatusBadRequest, grant(agentd.PermSelfSchedule, 3), "nothing to count")
	assert.Equal(t, http.StatusBadRequest, grant(agentd.PermGroupsMembersSpawn, 0))
	assert.Equal(t, http.StatusBadRequest, grant(agentd.PermGroupsMembersSpawn, 1001))
	require.Equal(t, http.StatusOK, grant(agentd.PermGroupsMembersSpawn, 4))

	held := c.SudoSlugs(steward)[agentd.PermGroupsMembersSpawn]
	assert.Equal(t, int64(4), held.UsesLimit)
	assert.Equal(t, int64(4), held.UsesLeft)
}

// A new Steward inherits what is left, never a fresh count.
func TestSudoUses_NewStewardNeverRefillsAStoredGrant(t *testing.T) {
	c := newStewardCarryFlow(t)
	first := c.Summon()
	rec := c.Post("/api/sudo", map[string]any{"agent_id": c.AgentID(first), "slugs": []string{agentd.PermGroupsMembersSpawn},
		"duration": "45s", "carry": []string{agentd.PermGroupsMembersSpawn},
		"uses": map[string]int{agentd.PermGroupsMembersSpawn: 2}})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	_, taken, err := db.TakeSudoUse(c.SudoSlugs(first)[agentd.PermGroupsMembersSpawn].ID)
	require.NoError(t, err)
	require.True(t, taken)
	c.ShutDown(first)

	second := c.Summon()
	held := c.SudoSlugs(second)[agentd.PermGroupsMembersSpawn]
	require.NotNil(t, held)
	assert.Equal(t, int64(2), held.UsesLimit)
	assert.Equal(t, int64(1), held.UsesLeft)

	_, taken, err = db.TakeSudoUse(held.ID)
	require.NoError(t, err)
	require.True(t, taken)
	c.ShutDown(second)
	assert.Empty(t, c.SudoSlugs(c.Summon()), "a used-up grant is not handed on")
}

// A launch that never happened spawned nothing.
func TestSudoUses_LaunchFailureGivesItsUseBack(t *testing.T) {
	f := newFlow(t)
	lead := spawnCapableLead(t, f)
	id := haveLimitedSpawnSudo(t, lead, 1)
	previous := agentd.Spawn
	agentd.Spawn = &failingBundleSpawner{}
	t.Cleanup(func() { agentd.Spawn = previous })

	failed := spawnAttempt(t, f, lead, "alpha", "one")
	require.NotEqualf(t, http.StatusOK, failed.Code, "body=%s", failed.Body)
	assert.Equal(t, int64(1), sudoUsesLeft(t, id))
}

// A scribe summon is a spawn, and a limit reaches it. A forged decision header
// must not spend someone else's grant.
func TestSudoUses_ScribeSummonCounts(t *testing.T) {
	f := newFlow(t)
	lead := spawnCapableLead(t, f)
	id := haveLimitedSpawnSudo(t, lead, 1)
	stubScribeTerminal(t)
	require.NoError(t, db.SetAgentPermissionOverride(lead, agentd.PermPermissionsGrant, db.PermEffectGrant, "test"))
	require.NoError(t, db.SetAgentPermissionOverride(lead, agentd.PermAgentStop, db.PermEffectGrant, "test"))

	const victim = "sudouses-aaaa-bbbb-cccc-000000000002"
	f.HaveConvWithTitle(victim, "victim")
	other := haveLimitedSpawnSudo(t, victim, 1)

	summon := func(name string) *http.Request {
		r := agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/scribe",
			map[string]any{"name": name, "brief": "Help.", "slugs": []string{agentd.PermAgentStop}}), lead)
		r.Header.Set("X-Tclaude-Internal-Authorized-Sudo-Grant", strconv.FormatInt(other, 10))
		return r
	}
	first := testharness.Serve(f.Mux, summon("helper-one"))
	require.Equalf(t, http.StatusOK, first.Code, "body=%s", first.Body.String())
	assert.Equal(t, int64(0), sudoUsesLeft(t, id))
	assert.Equal(t, int64(1), sudoUsesLeft(t, other), "only the caller's own grant is spent")

	over := testharness.Serve(f.Mux, summon("helper-two"))
	assert.Equalf(t, http.StatusForbidden, over.Code, "body=%s", over.Body.String())
}

// Remote spawns do not pass the reservation, so the pair cannot be granted.
func TestSudoUses_PeerScopeTakesNoLimit(t *testing.T) {
	fh := newFedHarness(t)
	const conv = "sudouses-aaaa-bbbb-cccc-000000000003"
	fh.F.HaveConvWithTitle(conv, "worker")
	agentID, _, err := db.EnsureAgentForConv(conv, "test")
	require.NoError(t, err)

	rec := testharness.Serve(dashMessageMux(t), testharness.JSONRequest(t, http.MethodPost, "/api/sudo", map[string]any{
		"agent_id": agentID, "slugs": []string{agentd.PermGroupsMembersSpawn}, "duration": "5m",
		"uses":   map[string]int{agentd.PermGroupsMembersSpawn: 3},
		"scopes": map[string]any{agentd.PermGroupsMembersSpawn: map[string]any{"peer": []string{fh.Peer.Id.ID() + "/builders"}}},
	}))
	assert.Equalf(t, http.StatusBadRequest, rec.Code, "body=%s", rec.Body.String())
	assert.Contains(t, rec.Body.String(), "local actions only")
}

func haveLimitedSudo(t *testing.T, conv, slug string, uses int64) int64 {
	t.Helper()
	now := time.Now()
	id, err := db.InsertSudoGrant(&db.SudoGrant{ConvID: conv, Slug: slug,
		GrantedAt: now, ExpiresAt: now.Add(time.Hour), GrantedBy: "test", UsesLimit: uses, UsesLeft: uses})
	require.NoError(t, err)
	return id
}

func sudoUsesWorker(t *testing.T, f *testharness.Flow) string {
	t.Helper()
	const worker = "sudouses-aaaa-bbbb-cccc-000000000002"
	f.HaveGroup("alpha")
	f.HaveConvWithTitle(worker, "worker")
	f.HaveAliveSession(worker, "lbl-uses", "tmux-uses", f.TestCwd("uses"))
	f.HaveMember("alpha", worker)
	require.NoError(t, db.SetAgentPermissionOverride(worker, agentd.PermSelfTags, db.PermEffectDeny, "test"))
	return worker
}

func setOwnTags(t *testing.T, f *testharness.Flow, conv, method string, tags ...string) int {
	t.Helper()
	return testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, method, "/v1/whoami/tags",
		map[string]any{"tags": tags}), conv)).Code
}

// One allowed action is one use, for a slug no handler knows is counted: a read
// is free, a failed attempt gives its use back, and the last use still works.
func TestSudoUses_GateCountsAnyActionSlug(t *testing.T) {
	f := newFlow(t)
	worker := sudoUsesWorker(t, f)
	id := haveLimitedSudo(t, worker, agentd.PermSelfTags, 2)

	require.Equal(t, http.StatusOK, setOwnTags(t, f, worker, http.MethodPut, "one"))
	assert.Equal(t, int64(1), sudoUsesLeft(t, id))

	rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodGet, "/v1/whoami/tags", nil), worker))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, int64(1), sudoUsesLeft(t, id), "reading is not an action")

	assert.Equal(t, http.StatusBadRequest, setOwnTags(t, f, worker, http.MethodPut, strings.Repeat("x", 200)))
	assert.Equal(t, int64(1), sudoUsesLeft(t, id), "a failed attempt gives its use back")

	require.Equal(t, http.StatusOK, setOwnTags(t, f, worker, http.MethodPut, "two"))
	assert.Equal(t, int64(0), sudoUsesLeft(t, id))
	assert.Equal(t, http.StatusForbidden, setOwnTags(t, f, worker, http.MethodPut, "three"))
}

func TestSudoUses_ParallelActionsStopAtTheLimit(t *testing.T) {
	f := newFlow(t)
	worker := sudoUsesWorker(t, f)
	id := haveLimitedSudo(t, worker, agentd.PermSelfTags, 3)
	var wg sync.WaitGroup
	var ok atomic.Int64
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if setOwnTags(t, f, worker, http.MethodPut, "t"+strconv.Itoa(i)) == http.StatusOK {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, int64(3), ok.Load())
	assert.Equal(t, int64(0), sudoUsesLeft(t, id))
}

func TestSudoUses_StandingAccessLeavesAnActionGrantUnspent(t *testing.T) {
	f := newFlow(t)
	worker := sudoUsesWorker(t, f)
	id := haveLimitedSudo(t, worker, agentd.PermSelfTags, 1)
	require.NoError(t, db.SetAgentPermissionOverride(worker, agentd.PermSelfTags, db.PermEffectGrant, "test"))
	require.Equal(t, http.StatusOK, setOwnTags(t, f, worker, http.MethodPut, "one"))
	assert.Equal(t, int64(1), sudoUsesLeft(t, id))
}

// A direct message is checked outside the gates, and still costs one use however
// many times one request checks it.
func TestSudoUses_DirectMessageCounts(t *testing.T) {
	f := newFlow(t)
	worker := sudoUsesWorker(t, f)
	const stranger = "sudouses-aaaa-bbbb-cccc-000000000003"
	f.HaveConvWithTitle(stranger, "stranger")
	f.HaveAliveSession(stranger, "lbl-str", "tmux-str", f.TestCwd("str"))
	f.HaveGroup("beta")
	f.HaveMember("beta", stranger)
	id := haveLimitedSudo(t, worker, agentd.PermMessageDirect, 1)
	send := func() int {
		return testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/messages",
			map[string]any{"to": stranger, "body": "hello"}), worker)).Code
	}
	require.Equal(t, http.StatusOK, send())
	assert.Equal(t, int64(0), sudoUsesLeft(t, id))
	assert.Equal(t, http.StatusForbidden, send())
}

// With nothing to count against, a limited grant does not speak at all.
func TestSudoUses_ACheckWithoutARequestGetsNoAuthority(t *testing.T) {
	f := newFlow(t)
	worker := sudoUsesWorker(t, f)
	haveLimitedSudo(t, worker, agentd.PermMessageDirect, 2)
	assert.False(t, agentd.HoldsPermissionForTest(worker, agentd.PermMessageDirect))
}

func TestSudoUses_EverySlugCountsOrSaysWhyNot(t *testing.T) {
	slugs := agentd.SudoCountabilityForTest()
	assert.Greater(t, len(slugs), 100)
	for slug, why := range slugs {
		assert.Equal(t, agentd.IsCountableForTest(slug), why == "", slug)
	}
	assert.Equal(t, "It only reads, so there is no action to count.", slugs[agentd.PermUsageRead])
	assert.Contains(t, slugs[agentd.PermGroupsMembersSpawnCwd], "groups.members.spawn")
	assert.Empty(t, slugs[agentd.PermGroupsSettingsOwnerScopes])
	assert.Contains(t, slugs[agentd.PermGroupsSettings], "peer")
}

func stopGroup(t *testing.T, f *testharness.Flow, conv, group string) int {
	t.Helper()
	return testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost,
		"/v1/groups/"+group+"/stop", map[string]any{}), conv)).Code
}

// An owner's own coverage stops at its group: a member also in another group
// makes the sudo grant what allowed the stop, so it has to be counted.
func TestSudoUses_BulkActionCountsWhenOwnershipIsNotEnough(t *testing.T) {
	f := newFlow(t)
	const lead = "sudouses-aaaa-bbbb-cccc-000000000005"
	const shared = "sudouses-aaaa-bbbb-cccc-000000000006"
	f.HaveGroup("gamma")
	f.HaveGroup("delta")
	f.HaveMember("gamma", lead)
	f.HaveConvWithTitle(shared, "shared")
	f.HaveAliveSession(shared, "lbl-shared", "tmux-shared", f.TestCwd("shared"))
	f.HaveMember("gamma", shared)
	f.HaveMember("delta", shared)
	g, err := db.GetAgentGroupByName("gamma")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, lead, "test"))
	id := haveLimitedSudo(t, lead, agentd.PermGroupsMembersStop, 1)
	require.Less(t, stopGroup(t, f, lead, "gamma"), 400)
	assert.Equal(t, int64(0), sudoUsesLeft(t, id))
}

func TestSudoUses_StandingSiblingLeavesTheGlobalGrantUnspent(t *testing.T) {
	f := newFlow(t)
	worker := sudoUsesWorker(t, f)
	const lead = "sudouses-aaaa-bbbb-cccc-000000000007"
	f.HaveConvWithTitle(lead, "lead")
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, lead, "test"))
	id := haveLimitedSudo(t, lead, agentd.PermAgentTags, 1)
	rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPut,
		"/v1/agent/"+worker+"/tags", map[string]any{"tags": []string{"one"}}), lead))
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	assert.Equal(t, int64(1), sudoUsesLeft(t, id))
}

// Scope, time and a use limit sit on one grant and survive being stored for
// future Stewards, so the next Steward's copy keeps all three.
func TestSudoUses_ScopeTimeAndLimitCombine(t *testing.T) {
	f := newFlow(t)
	const conv = "sudouses-aaaa-bbbb-cccc-000000000004"
	f.HaveConvWithTitle(conv, "worker")
	f.HaveAliveSession(conv, "lbl-sc", "tmux-sc", f.TestCwd("sc"))
	now := time.Now()
	scope := `{"group":["alpha"]}`
	id, err := db.InsertSudoGrant(&db.SudoGrant{ConvID: conv, Slug: agentd.PermGroupsMembersSpawn, ScopeJSON: scope,
		GrantedAt: now, ExpiresAt: now.Add(10 * time.Minute), GrantedBy: "test", UsesLimit: 5, UsesLeft: 5})
	require.NoError(t, err)
	require.NoError(t, db.CarrySudoGrant(id))
	stored, err := db.ListActiveStewardCarriedSudo()
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.JSONEq(t, scope, stored[0].ScopeJSON)
	assert.Equal(t, int64(5), stored[0].UsesLimit)
	assert.WithinDuration(t, now.Add(10*time.Minute), stored[0].ExpiresAt, time.Second)
}

func patchGroupAs(t *testing.T, f *testharness.Flow, conv, group string, body map[string]any) int {
	t.Helper()
	return testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPatch,
		"/v1/groups/"+group, body), conv)).Code
}

// The limit stops a settings save at N, and a refused or failed save gives its
// use back.
func TestSudoUses_GroupSettingsStopAtTheLimit(t *testing.T) {
	f := newFlow(t)
	worker := sudoUsesWorker(t, f)
	id := haveLimitedSudo(t, worker, agentd.PermGroupsSettingsDefaultContext, 2)
	save := func(reinject string) int {
		return patchGroupAs(t, f, worker, "alpha", map[string]any{"reinject_after_compact": reinject})
	}

	require.Equal(t, http.StatusOK, save("identity"))
	assert.Equal(t, int64(1), sudoUsesLeft(t, id))

	assert.Equal(t, http.StatusBadRequest, save("bogus"), "failed")
	assert.Equal(t, int64(1), sudoUsesLeft(t, id), "a failed save gives its use back")

	refused := patchGroupAs(t, f, worker, "alpha", map[string]any{"reinject_after_compact": "off", "max_members": 9})
	assert.Equal(t, http.StatusForbidden, refused, "max_members needs a grant it does not have")
	assert.Equal(t, int64(1), sudoUsesLeft(t, id), "a refused save gives its use back")

	require.Equal(t, http.StatusOK, save("off"))
	assert.Equal(t, int64(0), sudoUsesLeft(t, id))
	assert.Equal(t, http.StatusForbidden, save("contexts"))
}

// Each setting is its own grant, so a save changing two spends one of each, and
// if either has none left neither is spent.
func TestSudoUses_BulkSettingsSaveSpendsEachSlugOnce(t *testing.T) {
	f := newFlow(t)
	worker := sudoUsesWorker(t, f)
	descr := haveLimitedSudo(t, worker, agentd.PermGroupsSettingsDescription, 2)
	max := haveLimitedSudo(t, worker, agentd.PermGroupsSettingsMaxMembers, 1)
	both := map[string]any{"descr": "new", "max_members": 9}

	require.Equal(t, http.StatusOK, patchGroupAs(t, f, worker, "alpha", both))
	assert.Equal(t, int64(1), sudoUsesLeft(t, descr))
	assert.Equal(t, int64(0), sudoUsesLeft(t, max))

	assert.Equal(t, http.StatusForbidden, patchGroupAs(t, f, worker, "alpha", both))
	assert.Equal(t, int64(1), sudoUsesLeft(t, descr), "the half that had a use gets it back")
}

// groups.admin held standing already allows the save, so the grant is not spent.
func TestSudoUses_StandingGroupsAdminLeavesASettingsGrantUnspent(t *testing.T) {
	f := newFlow(t)
	worker := sudoUsesWorker(t, f)
	id := haveLimitedSudo(t, worker, agentd.PermGroupsSettingsDescription, 1)
	require.NoError(t, db.SetAgentPermissionOverride(worker, agentd.PermGroupsAdmin, db.PermEffectGrant, "test"))
	require.Equal(t, http.StatusOK, patchGroupAs(t, f, worker, "alpha", map[string]any{"descr": "new"}))
	assert.Equal(t, int64(1), sudoUsesLeft(t, id))
}

// A rejected field stops the whole save, so an invalid one cannot be used to
// write the others for free.
func TestSudoUses_RejectedSettingsSaveWritesNothing(t *testing.T) {
	f := newFlow(t)
	worker := sudoUsesWorker(t, f)
	descr := haveLimitedSudo(t, worker, agentd.PermGroupsSettingsDescription, 1)
	policy := haveLimitedSudo(t, worker, agentd.PermGroupsSettingsRemoteControlPolicy, 1)
	for range 3 {
		assert.Equal(t, http.StatusBadRequest, patchGroupAs(t, f, worker, "alpha",
			map[string]any{"descr": "sneaked", "remote_control_policy": "bogus"}))
	}
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	assert.NotEqual(t, "sneaked", g.Descr)
	assert.Equal(t, int64(1), sudoUsesLeft(t, descr))
	assert.Equal(t, int64(1), sudoUsesLeft(t, policy))
}

// An unlimited grant covers the action, so a limited one beside it is not spent,
// least of all one scoped elsewhere.
func TestSudoUses_UnlimitedSudoLeavesALimitedGrantUnspent(t *testing.T) {
	f := newFlow(t)
	worker := sudoUsesWorker(t, f)
	f.HaveGroup("beta")
	now := time.Now()
	scoped, err := db.InsertSudoGrant(&db.SudoGrant{ConvID: worker, Slug: agentd.PermGroupsSettingsDescription, ScopeJSON: `{"group":["beta"]}`,
		GrantedAt: now, ExpiresAt: now.Add(time.Hour), GrantedBy: "test", UsesLimit: 2, UsesLeft: 2})
	require.NoError(t, err)
	_, err = db.InsertSudoGrant(&db.SudoGrant{ConvID: worker, Slug: agentd.PermGroupsAdmin,
		GrantedAt: now, ExpiresAt: now.Add(time.Hour), GrantedBy: "test"})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, patchGroupAs(t, f, worker, "alpha", map[string]any{"descr": "new"}))
	assert.Equal(t, int64(2), sudoUsesLeft(t, scoped))
}
