package agentd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/taskboard"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// maskedDenyWorld has the group alpha with an owner and a member, and a link
// from it to the group "remote" of the peer inst_x.
func maskedDenyWorld(t *testing.T) {
	t.Helper()
	setupTestDB(t)
	for _, conv := range []string{"owner", "member", "stranger"} {
		_, _, err := db.EnsureAgentForConv(conv, "test")
		require.NoError(t, err)
	}
	alpha, err := db.CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	_, err = db.CreateAgentGroup("beta", "")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(alpha, "owner", "test"))
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{GroupID: alpha, ConvID: "member"}))
	d, err := db.Open()
	require.NoError(t, err)
	now := time.Now().UnixNano()
	_, err = d.Exec(`INSERT INTO federation_group_links (id, local_group_id, peer, remote_group_id, remote_group_name, direction, mode,
			local_state, remote_state, proposal_id, item_id, created_at, updated_at)
		VALUES ('l1', ?, 'inst_x', 'rg', 'remote', 'out', 'members->members', 'active', 'active', 'p1', 'i1', ?, ?)`, alpha, now, now)
	require.NoError(t, err)
	catalog, err := json.Marshal(proto.CatalogPayload{Groups: []proto.CatalogGroup{{ID: "rg", Name: "remote"}}})
	require.NoError(t, err)
	require.NoError(t, db.PutFederationCatalog("inst_x", string(catalog), time.Now()))
}

func giveSudo(t *testing.T, conv, slug, scope string) {
	t.Helper()
	_, err := db.InsertSudoGrant(&db.SudoGrant{ConvID: conv, Slug: slug, ScopeJSON: scope, GrantedBy: "test",
		GrantedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)})
	require.NoError(t, err)
}

// A sudo grant lifts an explicit deny only as far as its scope reaches.
// Elsewhere the deny holds, over what ownership, membership or a link confer.
// Without a deny, a sudo grant that misses takes none of that away.
func TestScopedSudoLiftsADenyOnlyInItsScope(t *testing.T) {
	local := ActionContext{Group: "alpha", structuralGroup: "alpha"}
	linked := ActionContext{RemotePeer: "inst_x", RemoteGroup: "remote"}
	for _, side := range []struct {
		name, slug string
		actx       ActionContext
		sudo       map[string]string
		// confers are the agents that hold the slug without any grant.
		confers map[string]bool
	}{
		{"local", PermTaskboardRead, local,
			map[string]string{"covers": `{"group":["alpha"]}`, "whole": "", "misses": `{"group":["beta"]}`, "unreadable": `{"mystery":["x"]}`},
			map[string]bool{"owner": true, "member": true}},
		{"linked", PermAgentsStatusRead, linked,
			map[string]string{"covers": `{"peer":["inst_x/remote"]}`, "misses": `{"peer":["inst_x/other"]}`},
			map[string]bool{"member": true}},
	} {
		for _, sudo := range []string{"none", "covers", "whole", "misses", "unreadable"} {
			scope, has := side.sudo[sudo]
			if !has && sudo != "none" {
				continue
			}
			for _, deny := range []bool{false, true} {
				for _, conv := range []string{"owner", "member", "stranger"} {
					t.Run(fmt.Sprintf("%s/sudo %s/deny %v/%s", side.name, sudo, deny, conv), func(t *testing.T) {
						maskedDenyWorld(t)
						if deny {
							require.NoError(t, db.SetAgentPermissionOverride(conv, side.slug, db.PermEffectDeny, "test"))
						}
						if has {
							giveSudo(t, conv, side.slug, scope)
						}
						want := sudo == "covers" || sudo == "whole" || !deny && side.confers[conv]
						req, _ := http.NewRequest(http.MethodGet, "http://test.invalid", nil)
						got, _, err := permissionAllowsAction(req, conv, side.slug, side.actx)
						require.NoError(t, err)
						assert.Equal(t, want, got)
					})
				}
			}
		}
	}
}

// The checks that look for a deny on their own follow the same rule.
func TestScopedSudoOverADenyInTheOtherReaders(t *testing.T) {
	maskedDenyWorld(t)
	req, _ := http.NewRequest(http.MethodGet, "http://test.invalid", nil)
	alpha, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	link, err := db.GetFederationGroupLink("l1")
	require.NoError(t, err)
	readers := map[string]struct {
		conv, misses string
		allowed      func() bool
	}{
		PermTaskboardRead: {"owner", `{"group":["beta"]}`, func() bool { return theTaskboard.Access.Reads(req, "owner", alpha) }},
		PermSelfTaskboard: {"member", "", func() bool { return taskboard.OwnsTaskboardForTest(req, "member", alpha) }},
		PermGroupsResourcesRead: {"member", `{"group":["beta"]}`,
			func() bool { return agentHoldsGroupResource(req, "member", "alpha", false) }},
		PermGroupsTriggersRead: {"owner", `{"group":["beta"]}`, func() bool {
			return triggerRuleReadable(req, "owner", &db.TriggerRule{ScopeKind: db.TriggerScopeGroup, GroupID: alpha.ID})
		}},
		PermMessageDirect: {"member", `{"peer":["inst_x/other"]}`, func() bool { return groupLinkSenderAllowed(req, "member", *link) }},
	}
	for slug, c := range readers {
		assert.True(t, c.allowed(), "%s: conferred", slug)
		require.NoError(t, db.SetAgentPermissionOverride(c.conv, slug, db.PermEffectDeny, "test"))
		assert.False(t, c.allowed(), "%s: denied", slug)
		giveSudo(t, c.conv, slug, c.misses)
		assert.Equal(t, c.misses == "", c.allowed(), "%s: sudo", slug)
	}
}

// Nor does an umbrella permission answer past a deny that sudo lifts only
// elsewhere, and the listing and delegation do not claim ownership's reach.
func TestScopedSudoOverADenyHidesUmbrellaAndOwnership(t *testing.T) {
	maskedDenyWorld(t)
	const slug = PermGroupsRename
	require.Equal(t, PermGroupsAdmin, permissionUmbrellaFor(slug))
	require.NoError(t, db.SetAgentPermissionOverride("owner", PermGroupsAdmin, db.PermEffectGrant, "test"))
	require.NoError(t, db.SetAgentPermissionOverride("owner", slug, db.PermEffectDeny, "test"))
	giveSudo(t, "owner", slug, `{"group":["beta"]}`)
	req, _ := http.NewRequest(http.MethodPost, "http://test.invalid", nil)
	for group, want := range map[string]bool{"alpha": false, "beta": true} {
		got, _, err := permissionAllowsAction(req, "owner", slug, ActionContext{Group: group, structuralGroup: group})
		require.NoError(t, err)
		assert.Equal(t, want, got, group)
	}
	state, err := snapshotPermissions()
	require.NoError(t, err)
	tier := ownerImpliedSlugsFor("owner")
	_, _, provenance, _ := effectivePermsFor(state, "owner", tier)
	assert.Contains(t, provenance[slug], "sudo")
	assert.NotContains(t, provenance[slug], "owner")
	cfg, _ := config.Load()
	scopes, constrained := granterScopesForSlug(loadPermSources("owner"), cfg, tier, slug)
	assert.True(t, constrained)
	assert.Equal(t, []PermissionScope{{ScopeDimGroup: {"beta"}}}, scopes)
}

// A deny of an umbrella permission denies nothing that the agent holds in
// another way, also when a scoped sudo grant of the umbrella stands over it.
func TestScopedSudoOverADenyOfTheUmbrella(t *testing.T) {
	maskedDenyWorld(t)
	req, _ := http.NewRequest(http.MethodPost, "http://test.invalid", nil)
	alpha, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)

	mayRename := func(group string) bool {
		got, _, err := permissionAllowsAction(req, "owner", PermGroupsRename, ActionContext{Group: group, structuralGroup: group})
		require.NoError(t, err)
		return got
	}
	require.NoError(t, db.SetAgentPermissionOverride("owner", PermGroupsAdmin, db.PermEffectDeny, "test"))
	assert.True(t, mayRename("alpha"), "ownership")
	assert.False(t, mayRename("beta"))
	giveSudo(t, "owner", PermGroupsAdmin, `{"group":["beta"]}`)
	assert.True(t, mayRename("alpha"), "ownership is not taken away")
	assert.True(t, mayRename("beta"), "sudo")
	state, err := snapshotPermissions()
	require.NoError(t, err)
	tier := ownerImpliedSlugsFor("owner")
	_, _, provenance, _ := effectivePermsFor(state, "owner", tier)
	assert.Contains(t, provenance[PermGroupsRename], "owner")
	assert.Contains(t, provenance[PermGroupsRename], "sudo [group=beta]")

	reads := func(group string) bool {
		return agentReachesThroughScopedUmbrella(req, "stranger", PermDrawingBoardsRead, []string{group}, "drawing_board:b", false)
	}
	require.NoError(t, db.SetAgentPermissionOverride("stranger", PermResourcesRead, db.PermEffectDeny, "test"))
	giveSudo(t, "stranger", PermResourcesRead, `{"group":["beta"]}`)
	assert.True(t, reads("beta"), "sudo lifts the deny in its own scope")
	assert.False(t, reads("alpha"))

	require.NoError(t, db.SetAgentPermissionOverride("member", PermTaskboardOptionsOwnRead, db.PermEffectGrant, "test"))
	require.NoError(t, db.SetAgentPermissionOverride("member", PermTaskboardOptionsWrite, db.PermEffectDeny, "test"))
	assert.True(t, taskboard.ReadsTaskboardOptionsForTest(req, "member", alpha))
	giveSudo(t, "member", PermTaskboardOptionsWrite, `{"group":["beta"]}`)
	assert.True(t, taskboard.ReadsTaskboardOptionsForTest(req, "member", alpha), "own options stay readable")
}
