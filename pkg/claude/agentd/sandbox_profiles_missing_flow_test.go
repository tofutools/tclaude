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

// Scenario: an agent is recorded to run without sandbox profiles. The Doctor
// names it only while its sandbox carries profiles and one would apply, and
// not when its spawn asked for exactly that.
func TestDoctor_NamesAgentsWithoutTheirSandboxProfiles(t *testing.T) {
	f := omissionFixture(t)
	spawn := func(name, implementation string, omit bool) testharness.SpawnResp {
		t.Helper()
		got := f.AsHuman().SpawnWith("crew", map[string]any{"name": name, "harness": "claude",
			"sandbox_implementation": implementation, "omit_sandbox_profiles": omit})
		require.Equalf(t, http.StatusOK, got.Code, "spawn body=%s", got.Raw)
		f.MarkOffline(got.TmuxSession)
		return got
	}
	assign := func(agent testharness.SpawnResp, body map[string]any) {
		t.Helper()
		_, code, raw := postSandboxAssign(t, f, agent.ConvID, body)
		require.Equalf(t, http.StatusOK, code, "assign body=%s", raw)
	}
	worker := spawn("worker", "off", true)
	spawn("meant", "tclaude-layer", true)
	spawn("covered", "tclaude-layer", false)
	returns := spawn("returns", "off", false)
	assign(returns, map[string]any{"implementation": "tclaude-layer"})
	require.Empty(t, agentd.ProfilesMissingChecksForTest(), "no sandbox carries profiles here, or they apply")

	assign(worker, map[string]any{"implementation": "tclaude-layer"})
	checks := agentd.ProfilesMissingChecksForTest()
	require.Len(t, checks, 1)
	assert.Equal(t, "1 agent runs without the sandbox profiles that would apply to it", checks[0].Title)
	assert.Contains(t, checks[0].Detail, "(group-env). ")
	assert.Equal(t, "tclaude agent sandbox set "+agentIDFor(t, worker.ConvID)+" --no-sandbox-profile --restart", checks[0].Fix)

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
}
