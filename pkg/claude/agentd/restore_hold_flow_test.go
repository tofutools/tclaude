package agentd_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup/fleetbackuptest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: the daemon runs on a machine restored from a backup. It answers
// questions, but nothing leaves it and nothing starts, whichever way it is
// asked, until the hold is released.
func TestRestoreHold_NothingActsBeforeRelease(t *testing.T) {
	store := &fleetbackuptest.Store{}
	f := newBackupFlow(t, store)
	const conv = "held-1111-2222-3333-444444444444"
	f.HaveConvWithTitle(conv, "worker")
	enableBackup(t, true)
	job := &db.AgentCronJob{Name: "beat", OwnerConv: conv, TargetKind: db.CronTargetConv, TargetConv: conv, IntervalSeconds: 60, Body: "tick", Enabled: true}
	id, err := db.InsertAgentCronJob(job)
	require.NoError(t, err)
	lastRun := func() bool {
		j, err := db.GetAgentCronJob(id)
		require.NoError(t, err)
		return !j.LastRunAt.IsZero()
	}
	backups := func() int {
		snaps, err := store.Snapshots(t.Context(), fleetbackup.Tag)
		require.NoError(t, err)
		return len(snaps)
	}
	later := time.Now().Add(2 * time.Hour)
	require.NoError(t, restorehold.Write(config.DataDir(), restorehold.Info{Host: "old"}))
	// A record that cannot be read holds just the same.
	require.NoError(t, os.WriteFile(restorehold.Path(), []byte("{"), 0o600))

	agentd.RunCronTickForTest(later)
	assert.False(t, lastRun(), "no schedule fires")
	assert.False(t, agentd.SelfUpdateSchedulerRunsForTest(), "a held machine does not update itself")
	require.ErrorIs(t, agentd.SpawnDetachedTclaudeNew(clcommon.SpawnArgs{}), restorehold.ErrHeld)
	require.ErrorIs(t, agentd.SpawnDetachedTclaudeResume(clcommon.SpawnArgs{ConvID: conv}), restorehold.ErrHeld)
	require.ErrorIs(t, agentd.StartFederationForTest(&config.FederationConfig{Enabled: true, HubURL: "ws://127.0.0.1:1"}), restorehold.ErrHeld)
	agentd.RunFleetBackupTickForTest(later)
	assert.Zero(t, backups())

	ask := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		f.Mux.ServeHTTP(rec, agentd.AsHumanPeer(httptest.NewRequest(method, path, strings.NewReader("{}"))))
		return rec
	}
	rec := ask(http.MethodPost, "/v1/agent/"+conv+"/resume")
	assert.Equal(t, http.StatusLocked, rec.Code)
	assert.Contains(t, rec.Body.String(), "release-hold")
	assert.Equal(t, http.StatusLocked, ask(http.MethodPost, "/v1/groups").Code)
	assert.Equal(t, http.StatusOK, ask(http.MethodGet, "/v1/groups").Code)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	for _, path := range []string{"/api/group-term-ws/any", "/api/term-ws/" + conv, "/api/open-window-ws/x"} {
		r := testharness.JSONRequest(t, http.MethodGet, path, nil)
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Upgrade", "websocket")
		assert.Equal(t, http.StatusLocked, testharness.Serve(agentd.BuildDashboardHandlerForTest(), r).Code, "no terminal: "+path)
	}

	require.NoError(t, restorehold.Release())
	assert.True(t, agentd.SelfUpdateSchedulerRunsForTest())
	agentd.RunCronTickForTest(later)
	assert.True(t, lastRun(), "schedules run after the release")
	assert.NotEqual(t, http.StatusLocked, ask(http.MethodPost, "/v1/agent/"+conv+"/resume").Code)
}
