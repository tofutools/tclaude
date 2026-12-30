package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Every restart that re-reads an agent's sandbox profile says when its sandbox profile could
// not be used and the agent goes on under its old rules, as a resume does.
func TestEveryRestartReportsTheResumesWarnings(t *testing.T) {
	restart := func(t *testing.T, agentID, path string, body map[string]any) (int, []string, string) {
		t.Helper()
		rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(),
			testharness.JSONRequest(t, http.MethodPost, "/api/agents/"+agentID+path, body))
		var response struct {
			Warnings []string `json:"warnings"`
		}
		if rec.Code == http.StatusOK {
			testharness.DecodeJSON(t, rec, &response)
		}
		return rec.Code, response.Warnings, rec.Body.String()
	}
	for _, tc := range []struct {
		name, path string
		body       map[string]any
		unlocked   bool
	}{
		{name: "restart", path: "/restart"},
		{name: "restart without sandbox", path: "/sandbox-restart", body: map[string]any{"action": "unlock"}},
		{name: "restore the sandbox", path: "/sandbox-restart", body: map[string]any{"action": "restore"}, unlocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
			f := newFlow(t)
			f.HaveGroup("crew")
			_, err := db.CreateSandboxProfile(&db.SandboxProfile{Name: "rules",
				Environment: []db.SandboxEnvironmentEntry{{Name: "RULES", Value: "v1"}}})
			require.NoError(t, err)
			spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "sandbox_profile": "rules"})
			require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
			f.SetSessionStatus(spawn.ConvID, session.StatusIdle)
			if tc.unlocked {
				code, warnings, body := restart(t, spawn.AgentID, "/sandbox-restart", map[string]any{"action": "unlock"})
				require.Equal(t, http.StatusOK, code, body)
				require.Empty(t, warnings, "the profile can still be used")
				f.SetSessionStatus(spawn.ConvID, session.StatusIdle)
			}
			_, err = db.DeleteSandboxProfile("rules")
			require.NoError(t, err)

			code, warnings, body := restart(t, spawn.AgentID, tc.path, tc.body)
			require.Equal(t, http.StatusOK, code, body)
			require.NotEmpty(t, warnings, body)
			assert.Contains(t, warnings[0], "relaunched under the sandbox policy stored at its last launch")
		})
	}
}

// An assignment refuses a profile that can't be used before it stops the
// agent; its restart reports what differs from the last launch.
func TestSandboxAssignmentReportsTheRestartsChanges(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	haveEnvProfile(t, "old-profile", "old")
	haveEnvProfile(t, "new-profile", "new")
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "sandbox_profile": "old-profile"})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	f.SetSessionStatus(spawn.ConvID, session.StatusIdle)

	_, code, body := postSandboxAssign(t, f, spawn.ConvID, map[string]any{"sandbox_profile": "new-profile", "restart": true})
	require.Equalf(t, http.StatusOK, code, "assign body=%s", body)
	var response struct {
		Restart string   `json:"restart"`
		Changes []string `json:"changes"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &response))
	assert.Equal(t, "resumed", response.Restart)
	require.NotEmpty(t, response.Changes, body)
	assert.Contains(t, response.Changes[0], "new-profile")
}

func TestProfileReapplyReportsTheRestartsWarnings(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	f.HaveGroup("crew")
	_, err := db.CreateSandboxProfile(&db.SandboxProfile{Name: "rules",
		Environment: []db.SandboxEnvironmentEntry{{Name: "RULES", Value: "v1"}}})
	require.NoError(t, err)
	created := createProfile(t, f, map[string]any{"name": "worker", "harness": "claude", "ask_user_question_timeout": "5m"})
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "idle", "profile": "worker", "sandbox_profile": "rules"})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	f.SetSessionStatus(spawn.ConvID, session.StatusIdle)
	rec := humanReq(t, f, http.MethodPatch, "/v1/spawn-profiles/worker",
		map[string]any{"name": "worker", "harness": "claude", "ask_user_question_timeout": "10m"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	_, err = db.DeleteSandboxProfile("rules")
	require.NoError(t, err)

	code, res, raw := postReapply(t, f, "worker", spawn.AgentID)
	require.Equal(t, http.StatusOK, code, raw)
	assert.Equal(t, "applied_restarted", res.Outcome)
	assert.Contains(t, raw, "relaunched under the sandbox policy stored at its last launch")
}
