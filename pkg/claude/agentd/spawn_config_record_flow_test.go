package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Scenario: spawning an agent records the verbatim spawn request onto the new
// actor's agents.initial_spawn_config — the durable, agent-level "what was this
// caller requested" record (JOH-334). Resume does not use it; diagnostics read
// it back only to contrast it with resolved and running launch state.
func TestSpawn_RecordsInitialSpawnConfigVerbatim(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")

	cwd := t.TempDir()
	spawn := f.AsHuman().SpawnWith("alpha", map[string]any{
		"name":   "worker",
		"role":   "builder",
		"cwd":    cwd,
		"model":  "opus[1m]",
		"effort": "high",
	})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	require.NotEmpty(t, spawn.ConvID, "spawn returned a conv-id")

	agentID, err := db.AgentIDForConv(spawn.ConvID)
	require.NoError(t, err)
	require.NotEmpty(t, agentID, "spawn must mint an actor")

	// No production reader for this column (write-only by design), so read it
	// straight from the row.
	d, err := db.Open()
	require.NoError(t, err)
	var cfg string
	require.NoError(t, d.QueryRow(
		`SELECT initial_spawn_config FROM agents WHERE agent_id = ?`, agentID).Scan(&cfg))
	require.NotEmpty(t, cfg, "spawn config must be recorded")

	// The column holds the agentwire.SpawnRequest JSON verbatim — the request as
	// sent, NOT the server-resolved params (so the [1m] alias survives intact).
	var req agentwire.SpawnRequest
	require.NoErrorf(t, json.Unmarshal([]byte(cfg), &req),
		"stored config must be SpawnRequest JSON; got %s", cfg)
	assert.Equal(t, "opus[1m]", req.Model, "verbatim model selection incl. the 1M variant")
	assert.Equal(t, "high", req.Effort)
	assert.Equal(t, "worker", req.Name)
	assert.Equal(t, "builder", req.Role)
}

func TestSpawn_RecordsOmittedNameInInitialSpawnConfig(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("review-team")

	spawn := f.AsHuman().SpawnWith("review-team", map[string]any{"cwd": t.TempDir()})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	agentID, err := db.AgentIDForConv(spawn.ConvID)
	require.NoError(t, err)

	d, err := db.Open()
	require.NoError(t, err)
	var cfg string
	require.NoError(t, d.QueryRow(
		`SELECT initial_spawn_config FROM agents WHERE agent_id = ?`, agentID).Scan(&cfg))
	var req agentwire.SpawnRequest
	require.NoError(t, json.Unmarshal([]byte(cfg), &req))
	assert.Empty(t, req.Name,
		"requested config preserves the omitted field; resolved state owns the generated name")
}

func TestSpawn_RequestedConfigDoesNotFoldInProfileDefaults(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("profile-debug")
	_, err := db.CreateSpawnProfile(&db.SpawnProfile{
		Name: "profile-debug-defaults", Harness: "claude", Model: "sonnet", Effort: "high",
	})
	require.NoError(t, err)

	spawn := f.AsHuman().SpawnWith("profile-debug", map[string]any{
		"profile": "profile-debug-defaults",
		"cwd":     t.TempDir(),
	})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	agentID, err := db.AgentIDForConv(spawn.ConvID)
	require.NoError(t, err)

	d, err := db.Open()
	require.NoError(t, err)
	var raw string
	require.NoError(t, d.QueryRow(
		`SELECT initial_spawn_config FROM agents WHERE agent_id = ?`, agentID).Scan(&raw))
	var req agentwire.SpawnRequest
	require.NoError(t, json.Unmarshal([]byte(raw), &req))
	assert.Equal(t, "profile-debug-defaults", req.Profile)
	assert.Empty(t, req.Harness, "profile-supplied harness was not requested explicitly")
	assert.Empty(t, req.Model, "profile-supplied model was not requested explicitly")
	assert.Empty(t, req.Effort, "profile-supplied effort was not requested explicitly")
}
