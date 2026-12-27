package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A clone's identity lands whole or not at all: a row that fails midway rolls
// back the memberships and grants written before it.
func TestCopyCloneIdentityIsAllOrNothing(t *testing.T) {
	setupTestDB(t)
	groupID, err := CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	agentID, _, err := EnsureAgentForConv("clone-conv-0001", "clone")
	require.NoError(t, err)

	err = CopyCloneIdentity(agentID, CloneIdentity{
		Members: []*AgentGroupMember{{GroupID: groupID, Role: "dev"}},
		Perms: []AgentPermission{
			{Slug: "human.clipboard", Effect: PermEffectGrant},
			{Slug: "agent.stop", Effect: PermEffectDeny, ScopeJSON: `{"group":["alpha"]}`},
		},
	}, "system:clone")
	require.Error(t, err)

	groups, err := ListGroupsForConv("clone-conv-0001")
	require.NoError(t, err)
	assert.Empty(t, groups, "membership rolled back")
	perms, err := ListAgentPermissionOverrideRowsForConv("clone-conv-0001")
	require.NoError(t, err)
	assert.Empty(t, perms, "earlier grant rolled back")

	require.NoError(t, CopyCloneIdentity(agentID, CloneIdentity{
		Members:  []*AgentGroupMember{{GroupID: groupID, Role: "dev", Descr: "d"}},
		Perms:    []AgentPermission{{Slug: "human.clipboard", Effect: PermEffectGrant}},
		OwnedIDs: []int64{groupID},
	}, "system:clone"))
	member, err := FindMemberInGroup(groupID, "clone-conv-0001")
	require.NoError(t, err)
	require.NotNil(t, member)
	assert.Equal(t, "dev", member.Role)
	owned, err := ListGroupsOwnedBy("clone-conv-0001")
	require.NoError(t, err)
	assert.Equal(t, []int64{groupID}, owned)
}

// Clones, copies of a group and files carry the rule of a grant.
func TestGrantRule_GoesWithClonesAndFiles(t *testing.T) {
	setupTestDB(t)
	const scope = `{"group":["alpha"]}`
	want := map[string]GrantRule{"human.notify": GrantRuleUnset, "human.clipboard": GrantAdds, "agent.stop": GrantInstead}
	var perms []AgentPermission
	var grants []PermissionGrant
	for slug, rule := range want {
		perms = append(perms, AgentPermission{Slug: slug, Effect: PermEffectGrant, ScopeJSON: scope, Rule: rule})
		grants = append(grants, PermissionGrant{Slug: slug, Scope: scope, Rule: rule, ScopeSpecified: true})
	}
	groupID, err := CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	const conv = "clone-conv-0002"
	agentID, _, err := EnsureAgentForConv(conv, "clone")
	require.NoError(t, err)
	require.NoError(t, CopyCloneIdentity(agentID, CloneIdentity{
		Members: []*AgentGroupMember{{GroupID: groupID, Role: "dev"}}, Perms: perms}, "system:clone"))
	require.NoError(t, ReplaceAgentGroupPermissionGrants(groupID, grants, "test"))
	rows, err := ListAgentPermissionOverrideRowsForConv(conv)
	require.NoError(t, err)
	got := map[string]GrantRule{}
	for _, row := range rows {
		got[row.Slug] = row.Rule
	}
	assert.Equal(t, want, got, "a clone")

	exp, err := CollectGroupExport("alpha")
	require.NoError(t, err)
	inFile := map[string]string{}
	for _, perm := range exp.Permissions {
		inFile[perm.Slug] = perm.Rule
	}
	inFileOfGroup := map[string]string{}
	for _, perm := range exp.Group.Permissions {
		inFileOfGroup[perm.Slug] = perm.Rule
	}
	for slug, rule := range want {
		assert.Equal(t, string(rule), inFile[slug], "the agent's in a file")
		assert.Equal(t, string(rule), inFileOfGroup[slug], "the group's in a file")
	}

	// The group's come back from the file.
	plan := minimalImportPlan("back", exp.Group)
	plan.CanonicalizePermissionScope = func(_, raw string) (string, error) { return raw, nil }
	_, err = ImportGroup(plan)
	require.NoError(t, err)
	back, err := GetAgentGroupByName("back")
	require.NoError(t, err)
	groupRows, err := ListAgentGroupPermissionRows(back.ID)
	require.NoError(t, err)
	got = map[string]GrantRule{}
	for _, row := range groupRows {
		got[row.Slug] = row.Rule
	}
	assert.Equal(t, want, got, "a group from a file")
}
