package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// The Elevated access band's Revoke on a stored grant offers "this Steward
// only": the grant comes off the running Steward and the next one still gets it.
// "Also future Stewards" is the old Default save and ends both.
func TestSteward_RevokeThisStewardOnlyKeepsTheStoredGrant(t *testing.T) {
	c := newStewardCarryFlow(t)
	first := c.Summon()
	rec := c.Post("/api/permissions", map[string]any{
		"conv": first, "overrides": map[string]string{agentd.PermAgentStop: "grant", agentd.PermNodeExec: "grant"},
		"carry": map[string]bool{agentd.PermAgentStop: true, agentd.PermNodeExec: true},
	})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())

	// This Steward only.
	rec = c.Post("/api/permissions", map[string]any{
		"conv": first, "overrides": map[string]string{agentd.PermAgentStop: "default"}, "carry": map[string]bool{agentd.PermAgentStop: true},
	})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	assert.Equal(t, "", stewardOverride(t, first, agentd.PermAgentStop), "off the running Steward")

	// Also future Stewards.
	rec = c.Post("/api/permissions", map[string]any{
		"conv": first, "overrides": map[string]string{agentd.PermNodeExec: "default"}, "carry": map[string]bool{agentd.PermNodeExec: false},
	})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())

	c.ShutDown(first)
	second := c.Summon()
	assert.Equal(t, "grant", stewardOverride(t, second, agentd.PermAgentStop), "still stored for later Stewards")
	assert.Equal(t, "", stewardOverride(t, second, agentd.PermNodeExec), "ended for later Stewards too")

	// Keeping something that is not stored is refused, and changes nothing.
	rec = c.Post("/api/permissions", map[string]any{
		"conv": second, "overrides": map[string]string{agentd.PermAgentDelete: "default"}, "carry": map[string]bool{agentd.PermAgentDelete: true},
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

// An inherited grant names the group it comes from, so the band can open that
// group's permissions.
func TestSteward_ElevatedInheritedNamesItsGroup(t *testing.T) {
	c := newStewardCarryFlow(t)
	conv := c.Summon()
	agentID := c.AgentID(conv)
	c.F.HaveGroup("ops")
	c.F.HaveMember("ops", conv)
	g, err := db.GetAgentGroupByName("ops")
	require.NoError(t, err)
	require.NoError(t, db.ReplaceAgentGroupPermissions(g.ID, []string{agentd.PermAgentSpawn}, "test"))

	rec := testharness.Serve(c.Dash, testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var snap struct {
		Elevated map[string]struct {
			Inherited     []string            `json:"inherited"`
			InheritedFrom map[string][]string `json:"inherited_from"`
		} `json:"steward_elevated"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &snap))
	assert.Contains(t, snap.Elevated[agentID].Inherited, agentd.PermAgentSpawn)
	assert.Equal(t, []string{"ops"}, snap.Elevated[agentID].InheritedFrom[agentd.PermAgentSpawn])
}

// A deny stored for future Stewards is not lifted by revoking a grant the
// running Steward holds for the same slug, whatever carry choice comes with it.
func TestSteward_RevokeNeverLiftsAStoredDeny(t *testing.T) {
	c := newStewardCarryFlow(t)
	first := c.Summon()
	rec := c.Post("/api/permissions", map[string]any{
		"conv": first, "overrides": map[string]string{agentd.PermAgentStop: "deny"}, "carry": map[string]bool{agentd.PermAgentStop: true},
	})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	rec = c.Post("/api/permissions", map[string]any{"conv": first, "overrides": map[string]string{agentd.PermAgentStop: "grant"}})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	rec = c.Post("/api/permissions", map[string]any{
		"conv": first, "overrides": map[string]string{agentd.PermAgentStop: "default"}, "carry": map[string]bool{agentd.PermAgentStop: false},
	})
	require.Equalf(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	c.ShutDown(first)
	assert.Equal(t, "deny", stewardOverride(t, c.Summon(), agentd.PermAgentStop), "the stored deny holds")
}
