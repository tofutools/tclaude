package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// haveWorkerWithDeletedRules is an agent whose sandbox profile is gone, so its
// next relaunch keeps the rules of its last launch.
func haveWorkerWithDeletedRules(t *testing.T, f *testharness.Flow) testharness.SpawnResp {
	t.Helper()
	f.HaveGroup("crew")
	haveEnvProfile(t, "rules", "v1")
	spawn := spawnMorphWorker(t, f, "crew", "worker", map[string]any{"sandbox_profile": "rules"})
	_, err := db.DeleteSandboxProfile("rules")
	require.NoError(t, err)
	return spawn
}

// A power-on names each agent that runs under its old sandbox rules.
func TestPowerOnReportsTheResumesWarnings(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	for _, body := range []map[string]any{{"scope": "group", "group": "crew"}, {"scope": "all"}} {
		f := newFlow(t)
		spawn := haveWorkerWithDeletedRules(t, f)
		f.MarkOffline(spawn.TmuxSession)

		rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(),
			testharness.JSONRequest(t, http.MethodPost, "/api/power-on", body))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			Agents []struct {
				ConvID   string   `json:"conv_id"`
				Outcome  string   `json:"outcome"`
				Warnings []string `json:"warnings"`
			} `json:"agents"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		require.Len(t, out.Agents, 1)
		assert.Equal(t, spawn.ConvID, out.Agents[0].ConvID)
		assert.Equal(t, "resumed", out.Agents[0].Outcome)
		require.NotEmpty(t, out.Agents[0].Warnings, rec.Body.String())
		assert.Contains(t, out.Agents[0].Warnings[0], agentwire.RelaunchFallbackNote)
	}
}

// A morph reports the warnings of the resume it ends with: in its answer, or
// by message when it waited for the agent to go idle.
func TestMorphReportsTheResumesWarnings(t *testing.T) {
	for name, body := range map[string]map[string]any{
		"same harness":  {"model": "opus"},
		"cross harness": {"harness": "codex", "model": "gpt-5.4", "approval": "on-request"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(session.ResourceDelegationDirEnv, "")
			t.Setenv("CODEX_HOME", "")
			f := newFlow(t)
			spawn := haveWorkerWithDeletedRules(t, f)
			seedClaudeHistory(t, f, spawn.ConvID)
			f.SetSessionStatus(spawn.ConvID, session.StatusIdle)
			rec := f.AsHuman().Morph(spawn.AgentID, body)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var out struct {
				Result   string   `json:"result"`
				Warnings []string `json:"warnings"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
			assert.Equal(t, "morphed", out.Result)
			require.NotEmpty(t, out.Warnings, rec.Body.String())
			assert.Contains(t, out.Warnings[0], agentwire.RelaunchFallbackNote)
		})
	}
	t.Run("pending", func(t *testing.T) {
		t.Setenv(session.ResourceDelegationDirEnv, "")
		f := newFlow(t)
		spawn := haveWorkerWithDeletedRules(t, f)
		rec := f.AsHuman().Morph(spawn.AgentID, map[string]any{"model": "opus"})
		require.Equal(t, "pending", decodeMorph(t, rec.Code, rec.Body.Bytes()).Result)
		f.SetSessionStatus(spawn.ConvID, session.StatusIdle)
		agentd.SweepPendingMorphsForTest()
		messages, err := db.ListHumanMessagesPage(db.HumanMessageFilter{}, 0, db.MaxHumanMessagesPage)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Contains(t, messages[0].Subject, "old sandbox rules")
		assert.Contains(t, messages[0].Body, agentwire.RelaunchFallbackNote)
		notes := morphNotes(t, spawn.ConvID)
		require.Len(t, notes, 1)
		assert.Contains(t, notes[0].Body, "You run under your old sandbox rules", "the agent itself is told")
	})
}
