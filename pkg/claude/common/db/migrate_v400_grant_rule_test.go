package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV399toV400_GrantRule(t *testing.T) {
	setupTestDB(t)
	const conv, scope = "rule-aaaa-bbbb-cccc-0001", `{"group":["a"]}`
	d, err := Open()
	require.NoError(t, err)
	// The way back.
	_, err = d.Exec(`ALTER TABLE agent_permissions DROP COLUMN grant_rule;
		ALTER TABLE agent_group_permissions DROP COLUMN grant_rule;
		ALTER TABLE steward_carried_permissions DROP COLUMN grant_rule;
		UPDATE schema_version SET version = 399`)
	require.NoError(t, err)
	agentID, _, err := EnsureAgentForConv(conv, "test")
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO agent_permissions (agent_id, slug, granted_at, granted_by, effect, scope_json)
		VALUES (?, 'human.notify', 1, 'test', 'grant', ?)`, agentID, scope)
	require.NoError(t, err)
	require.NoError(t, migrateV399toV400(d))
	_, err = d.Exec(`UPDATE agent_permissions SET grant_rule = 'adds'`)
	require.NoError(t, err)
	require.NoError(t, migrateV399toV400(d), "again, over a column that an older tclaude left as it was")

	rows, err := ListAgentPermissionOverrideRowsForConv(conv)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, PermissionOverride{Effect: PermEffectGrant, Scope: scope}, rows[0].Override())
	assert.True(t, rows[0].Rule.HoldsBack(scope), "a grant from before goes on holding the agent back")
}

// A writer that knows nothing of the rule changes none, unless it writes another scope.
func TestGrantRule_StaysUnderAWriterThatDoesNotSay(t *testing.T) {
	setupTestDB(t)
	const conv, scope, other = "rule-aaaa-bbbb-cccc-0002", `{"group":["a"]}`, `{"group":["b"]}`
	rule := func() GrantRule {
		t.Helper()
		rows, err := ListAgentPermissionOverrideRowsForConv(conv)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0].Rule
	}
	for _, stored := range []GrantRule{GrantRuleUnset, GrantAdds, GrantInstead} {
		require.NoError(t, SetAgentPermission(conv, "human.notify", PermissionOverride{Effect: PermEffectGrant, Scope: other}, "test"))
		require.NoError(t, SetAgentPermission(conv, "human.notify", PermissionOverride{Effect: PermEffectGrant, Scope: scope, Rule: stored}, "test"))
		require.Equal(t, stored, rule())
		require.NoError(t, SetAgentPermissionOverrideWithScope(conv, "human.notify", PermEffectGrant, scope, "test"))
		assert.Equal(t, stored, rule(), "the same scope again")
		require.NoError(t, SetAgentPermissionOverrideWithScope(conv, "human.notify", PermEffectGrant, other, "test"))
		assert.Equal(t, GrantRuleUnset, rule(), "another scope holds back")
	}
	require.NoError(t, SetAgentPermission(conv, "human.notify", PermissionOverride{Effect: PermEffectGrant, Rule: GrantAdds}, "test"))
	assert.Equal(t, GrantRuleUnset, rule(), "no scope, no rule")
}

func TestGrantRule_JSON(t *testing.T) {
	for _, rule := range []GrantRule{GrantRuleUnset, GrantAdds, GrantInstead} {
		override := PermissionOverride{Effect: PermEffectGrant, Scope: `{"group":["a"]}`, Rule: rule}
		raw, err := override.MarshalJSON()
		require.NoError(t, err)
		var back PermissionOverride
		require.NoError(t, back.UnmarshalJSON(raw))
		assert.Equal(t, override, back)

		grant := PermissionGrant{Slug: "human.notify", Scope: override.Scope, Rule: rule, ScopeSpecified: true}
		raw, err = grant.MarshalJSON()
		require.NoError(t, err)
		var grantBack PermissionGrant
		require.NoError(t, grantBack.UnmarshalJSON(raw))
		assert.Equal(t, grant, grantBack)
	}
	// A file from before the rule holds back.
	var old PermissionOverride
	require.NoError(t, old.UnmarshalJSON([]byte(`{"effect":"grant","scope":{"group":["a"]}}`)))
	assert.True(t, old.Rule.HoldsBack(old.Scope))
}
