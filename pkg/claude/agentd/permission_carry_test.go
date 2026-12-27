package agentd

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/agentbundle"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"testing"
)

func TestPermissionCarryStandingPrecedence(t *testing.T) {
	rows := []agentbundle.Permission{
		{Slug: PermGroupsMembersSpawn, Effect: "grant", Source: "agent", Scope: json.RawMessage(`{"group":["source"]}`)},
		{Slug: PermGroupsMembersSpawn, Effect: "grant", Source: "defaults"},
		{Slug: PermGroupsMembersSpawn, Effect: "grant", Source: "profile:old"},
		{Slug: PermAgentStop, Effect: "grant", Source: "agent", Scope: json.RawMessage(`{"target_agent":["old-id"]}`)},
		{Slug: PermAgentStop, Effect: "grant", Source: "defaults"},
		{Slug: PermHumanNotify, Effect: "grant", Source: "profile:old"},
	}
	standing := standingCarryRows(rows)
	require.Len(t, standing, 2)
	decisions, overrides := planCarriedPermissions(rows, permissionCarryPolicy{Enabled: true, AllowSensitive: true, Group: "receiver"})
	require.JSONEq(t, `{"group":["receiver"]}`, overrides[PermGroupsMembersSpawn].Scope)
	require.NotContains(t, overrides, PermAgentStop, "unmappable override must not fall back to a broad default")
	require.NotContains(t, overrides, PermHumanNotify, "revoked historical profile permission must not return")
	require.Equal(t, "drop", decisions[1].Decision)
	require.Equal(t, "drop", decisions[2].Decision)
}

func TestPermissionCarryGroupTierKeepsGroupBoundary(t *testing.T) {
	rows := []agentbundle.Permission{{Slug: PermGroupsMembersSpawn, Effect: "grant", Source: "group:source"}}
	_, overrides := planCarriedPermissions(rows, permissionCarryPolicy{Enabled: true, Group: "receiver"})
	require.JSONEq(t, `{"group":["receiver"]}`, overrides[PermGroupsMembersSpawn].Scope)
}

// A carried grant keeps its rule. Of several that give the same, one that holds back counts.
func TestPermissionCarryKeepsTheRule(t *testing.T) {
	row := func(rule string) agentbundle.Permission {
		return agentbundle.Permission{Slug: PermGroupsMembersSpawn, Effect: "grant", Source: "agent", Scope: json.RawMessage(`{"group":["source"]}`), Rule: rule}
	}
	policy := permissionCarryPolicy{Enabled: true, AllowSensitive: true, Group: "receiver"}
	for rule, want := range map[string]db.GrantRule{"": "", "adds": db.GrantAdds, "instead": db.GrantInstead, "from-later": ""} {
		_, overrides := planCarriedPermissions([]agentbundle.Permission{row(rule)}, policy)
		require.Equal(t, want, overrides[PermGroupsMembersSpawn].Rule, rule)
	}
	for _, rows := range [][]agentbundle.Permission{{row("adds"), row("")}, {row(""), row("adds")}} {
		rows[0].Source, rows[1].Source = "group:one", "group:two"
		_, overrides := planCarriedPermissions(rows, policy)
		require.True(t, overrides[PermGroupsMembersSpawn].Rule.HoldsBack(overrides[PermGroupsMembersSpawn].Scope))
	}
}
