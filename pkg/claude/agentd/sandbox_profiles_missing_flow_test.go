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

// Scenario: agents are set to run without sandbox profiles. The Doctor names
// those whose sandbox carries profiles while one would apply, and not those
// whose start request shows that it was a choice.
func TestDoctor_NamesAgentsWithoutTheirSandboxProfiles(t *testing.T) {
	f := omissionFixture(t)
	spawn := func(body map[string]any) testharness.SpawnResp {
		t.Helper()
		got := f.AsHuman().SpawnWith("crew", body)
		require.Equalf(t, http.StatusOK, got.Code, "spawn body=%s", got.Raw)
		f.MarkOffline(got.TmuxSession)
		return got
	}
	assign := func(agent testharness.SpawnResp, body map[string]any) {
		t.Helper()
		_, code, raw := postSandboxAssign(t, f, agent.ConvID, body)
		require.Equalf(t, http.StatusOK, code, "assign body=%s", raw)
	}
	fix := func(agent testharness.SpawnResp, how string) string {
		return "tclaude agent sandbox set " + agentIDFor(t, agent.ConvID) + " " + how + " --restart"
	}
	layer := map[string]any{"implementation": "tclaude-layer"}
	worker := spawn(map[string]any{"name": "worker", "sandbox_implementation": "off", "omit_sandbox_profiles": true})
	spawn(map[string]any{"name": "meant", "sandbox_implementation": "tclaude-layer", "omit_sandbox_profiles": true})
	spawn(map[string]any{"name": "covered", "sandbox_implementation": "tclaude-layer"})
	assign(spawn(map[string]any{"name": "returns", "sandbox_implementation": "off"}), layer)
	assign(spawn(map[string]any{"name": "later", "sandbox_implementation": "tclaude-layer"}), map[string]any{"omit_sandbox_profiles": true})
	require.Empty(t, agentd.ProfilesMissingChecksForTest(), "a sandbox without profiles, profiles that apply, or a choice")

	assign(worker, layer)
	checks := agentd.ProfilesMissingChecksForTest()
	require.Len(t, checks, 1)
	assert.Equal(t, "1 agent is set to run without the sandbox profiles that would apply to it", checks[0].Title)
	assert.Contains(t, checks[0].Detail, "(group-env). ")
	assert.Equal(t, fix(worker, "--no-sandbox-profile"), checks[0].Fix)

	// Nothing would apply without the group's profile.
	_, err := db.SetAgentGroupSandboxProfile("crew", "")
	require.NoError(t, err)
	assert.Empty(t, agentd.ProfilesMissingChecksForTest())
	_, err = db.SetAgentGroupSandboxProfile("crew", "group-env")
	require.NoError(t, err)

	// What the line says to do ends it, and the profile applies.
	assign(worker, map[string]any{"sandbox_profile": ""})
	assert.Empty(t, agentd.ProfilesMissingChecksForTest())
	assert.Equal(t, []string{"group-env"}, appliedNames(resumedSandbox(t, f, worker)))

	// Codex without its own sandbox, in tclaude's.
	codex := spawn(map[string]any{"name": "codex", "harness": "codex", "sandbox": "danger-full-access",
		"sandbox_implementation": "tclaude-layer", "omit_sandbox_profiles": true})
	checks = agentd.ProfilesMissingChecksForTest()
	require.Len(t, checks, 1)
	assert.Equal(t, fix(codex, "--no-sandbox-profile"), checks[0].Fix)

	// An agent without a recorded request, such as a clone, is named too.
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE agents SET initial_spawn_config = '' WHERE agent_id = ?`, agentIDFor(t, codex.ConvID))
	require.NoError(t, err)
	assert.Len(t, agentd.ProfilesMissingChecksForTest(), 1)
	assign(codex, map[string]any{"sandbox_profile": ""})
	require.Empty(t, agentd.ProfilesMissingChecksForTest())
}

// The advice for an agent that was started with a profile of its own brings
// back that one too.
func TestDoctor_AdvisesTheProfileTheAgentWasStartedWith(t *testing.T) {
	f := omissionFixture(t)
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "sandbox_implementation": "off", "sandbox_profile": "explicit-env"})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	f.MarkOffline(spawn.TmuxSession)
	for _, body := range []map[string]any{{"omit_sandbox_profiles": true}, {"implementation": "tclaude-layer"}} {
		_, code, raw := postSandboxAssign(t, f, spawn.ConvID, body)
		require.Equalf(t, http.StatusOK, code, "assign body=%s", raw)
	}
	checks := agentd.ProfilesMissingChecksForTest()
	require.Len(t, checks, 1)
	assert.Contains(t, checks[0].Detail, `(group-env, explicit-env), which was started with "explicit-env"`)
	assert.Contains(t, checks[0].Fix, " --sandbox-profile explicit-env --restart")

	_, code, raw := postSandboxAssign(t, f, spawn.ConvID, map[string]any{"sandbox_profile": "explicit-env"})
	require.Equalf(t, http.StatusOK, code, "assign body=%s", raw)
	assert.Empty(t, agentd.ProfilesMissingChecksForTest())
	assert.ElementsMatch(t, []string{"group-env", "explicit-env"}, appliedNames(resumedSandbox(t, f, spawn)))
}
