package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// omissionFixture is a group assigned an environment-only sandbox profile,
// and a second profile a spawn can name explicitly.
func omissionFixture(t *testing.T) *testharness.Flow {
	t.Helper()
	f := newFlow(t)
	f.HaveGroup("crew")
	for _, name := range []string{"group-env", "explicit-env"} {
		_, err := db.CreateSandboxProfile(&db.SandboxProfile{
			Name: name, Environment: []db.SandboxEnvironmentEntry{{Name: "FROM_" + name[:5], Value: "yes"}},
		})
		require.NoError(t, err)
	}
	_, err := db.SetAgentGroupSandboxProfile("crew", "group-env")
	require.NoError(t, err)
	return f
}

// setRelaunchMode stands in for whatever later changes an offline agent's
// sandbox mode: the next resume launches with it.
func setRelaunchMode(t *testing.T, convID, mode string) {
	t.Helper()
	stored := storedRelaunch(t, convID)
	stored.HarnessBuiltinMode = &mode
	require.NoError(t, db.SetAgentRelaunchProfile(agentIDFor(t, convID), *stored))
}

func resumedSandbox(t *testing.T, f *testharness.Flow, spawn testharness.SpawnResp) *sandboxpolicy.Snapshot {
	t.Helper()
	f.MarkOffline(spawn.TmuxSession)
	resume := f.AsHuman().Resume(spawn.ConvID)
	f.AssertResumeSpawned(resume)
	persisted, err := db.AgentEffectiveSandboxConfigForConv(spawn.ConvID)
	require.NoError(t, err)
	require.NotNil(t, persisted)
	return persisted
}

func appliedNames(s *sandboxpolicy.Snapshot) []string {
	var out []string
	for _, a := range s.Applied {
		out = append(out, a.Name)
	}
	return out
}

// An omission the launch mode forced (Codex's raw no-sandbox mode carries no
// tclaude sandbox profile) is recorded as derived. Once the agent's mode can
// carry profiles again, its next resume re-reads the group's assignment as it
// is now, and the profile the spawn named.
func TestSandboxOmission_ADerivedOmissionIsReResolvedWhenTheModeChanges(t *testing.T) {
	f := omissionFixture(t)
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "worker", "harness": "codex", "sandbox": "danger-full-access", "sandbox_profile": "explicit-env",
	})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	born, err := db.AgentEffectiveSandboxConfigForConv(spawn.ConvID)
	require.NoError(t, err)
	require.NotNil(t, born)
	require.True(t, born.ProfilesOmitted)
	require.True(t, born.ProfilesOmittedDerived, "the mode forced this omission")

	setRelaunchMode(t, spawn.ConvID, "tclaude-agent")
	resumed := resumedSandbox(t, f, spawn)
	assert.False(t, resumed.ProfilesOmitted, "the new mode carries profiles, so they apply")
	assert.ElementsMatch(t, []string{"group-env", "explicit-env"}, appliedNames(resumed))
	assert.Contains(t, resumed.Effective.Environment, db.SandboxEnvironmentEntry{Name: "FROM_group", Value: "yes"})
	assert.Contains(t, resumed.Effective.Environment, db.SandboxEnvironmentEntry{Name: "FROM_expli", Value: "yes"})
}

// The assignment dialog and command are told which omission it is, and which
// profile the agent's spawn named: a derived one ends with the next sandbox
// that can carry profiles, a chosen one doesn't.
func TestSandboxOmission_TheAssignmentSaysWhetherProfilesReturn(t *testing.T) {
	for _, chosen := range []bool{false, true} {
		f := omissionFixture(t)
		body := map[string]any{"name": "worker", "harness": "claude", "sandbox_implementation": "off", "sandbox_profile": "explicit-env"}
		if chosen {
			delete(body, "sandbox_profile")
			body["omit_sandbox_profiles"] = true
		}
		spawn := f.AsHuman().SpawnWith("crew", body)
		require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
		f.MarkOffline(spawn.TmuxSession)

		shown := getSandboxAssign(t, f, spawn.ConvID)
		assert.True(t, shown.Omitted)
		assert.Equal(t, !chosen, shown.OmittedDerived)
		_, code, raw := postSandboxAssign(t, f, spawn.ConvID, map[string]any{"implementation": "tclaude-layer"})
		require.Equalf(t, http.StatusOK, code, "assign body=%s", raw)
		resumed := resumedSandbox(t, f, spawn)
		if chosen {
			assert.Empty(t, shown.Profile)
			assert.Empty(t, resumed.Applied, "left out by choice, they stay out")
			continue
		}
		assert.Equal(t, "explicit-env", shown.Profile)
		assert.ElementsMatch(t, []string{"group-env", "explicit-env"}, appliedNames(resumed))
	}
}

// The answer is about the sandbox that the next start uses, not the last one.
func TestSandboxOmission_TheAssignmentReportsNoProfilesForASandboxWithout(t *testing.T) {
	for _, harnessName := range []string{"claude", "codex"} {
		f := omissionFixture(t)
		spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "harness": harnessName,
			"sandbox_implementation": "tclaude-layer", "sandbox_profile": "explicit-env"})
		require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
		f.MarkOffline(spawn.TmuxSession)
		_, code, raw := postSandboxAssign(t, f, spawn.ConvID, map[string]any{"implementation": "off"})
		require.Equalf(t, http.StatusOK, code, "assign body=%s", raw)
		assert.NotContains(t, raw, "sandbox_profile_tiers")
		shown := getSandboxAssign(t, f, spawn.ConvID)
		assert.True(t, shown.Omitted && shown.OmittedDerived)
		assert.Equal(t, "explicit-env", shown.Profile)
	}
}

// A profile that is gone isn't named as one that comes back.
func TestSandboxOmission_TheAssignmentNamesNoDeletedProfile(t *testing.T) {
	f := omissionFixture(t)
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "sandbox_implementation": "off", "sandbox_profile": "explicit-env"})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	_, err := db.DeleteSandboxProfile("explicit-env")
	require.NoError(t, err)
	shown := getSandboxAssign(t, f, spawn.ConvID)
	assert.True(t, shown.OmittedDerived)
	assert.Empty(t, shown.Profile)
}

// While the mode still cannot carry profiles, a derived omission stays, and
// stays derived.
func TestSandboxOmission_ADerivedOmissionStaysWhileTheModeStays(t *testing.T) {
	f := omissionFixture(t)
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "worker", "harness": "codex", "sandbox": "danger-full-access",
	})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)

	resumed := resumedSandbox(t, f, spawn)
	assert.True(t, resumed.ProfilesOmitted)
	assert.True(t, resumed.ProfilesOmittedDerived)
	assert.Empty(t, resumed.Applied)
}

// An omission the spawn asked for is the agent's own choice: no relaunch
// brings the group's or the global assignment back, whatever its mode.
func TestSandboxOmission_AnExplicitOmissionIsKept(t *testing.T) {
	f := omissionFixture(t)
	require.NoError(t, db.SetGlobalSandboxProfile("explicit-env"))
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "worker", "harness": "codex", "sandbox": "danger-full-access", "omit_sandbox_profiles": true,
	})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	born, err := db.AgentEffectiveSandboxConfigForConv(spawn.ConvID)
	require.NoError(t, err)
	require.NotNil(t, born)
	require.True(t, born.ProfilesOmitted)
	require.False(t, born.ProfilesOmittedDerived, "the spawn asked for this omission")

	setRelaunchMode(t, spawn.ConvID, "tclaude-agent")
	resumed := resumedSandbox(t, f, spawn)
	assert.True(t, resumed.ProfilesOmitted)
	assert.False(t, resumed.ProfilesOmittedDerived)
	assert.Empty(t, resumed.Applied)
}

// The omission meant a profile named at spawn was never resolved, so it may
// not exist. It does not make the agent unresumable once its mode changes:
// the group's profile still applies.
func TestSandboxOmission_AMissingNamedProfileDoesNotBlockTheResume(t *testing.T) {
	f := omissionFixture(t)
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "worker", "harness": "codex", "sandbox": "danger-full-access", "sandbox_profile": "never-made",
	})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)

	setRelaunchMode(t, spawn.ConvID, "tclaude-agent")
	resumed := resumedSandbox(t, f, spawn)
	assert.False(t, resumed.ProfilesOmitted)
	assert.Equal(t, []string{"group-env"}, appliedNames(resumed))
}
