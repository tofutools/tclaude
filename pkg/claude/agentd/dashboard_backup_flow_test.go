package agentd_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup/fleetbackuptest"
	"github.com/tofutools/tclaude/pkg/testharness"
)

type backupStatus struct {
	State string
	About string
	Held  *struct{ Host string }
	Git   struct{ On bool }

	Encrypted struct {
		On       bool
		Address  string
		Error    string
		Failures int
		Files    int
	}
}

func readBackupStatus(t *testing.T) (backupStatus, string) {
	t.Helper()
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ Backup backupStatus }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Backup, rec.Body.String()
}

// Scenario: the dashboard follows the backups from off, over a first failure
// and a good one, to three failures in a row, and never shows the login in the
// repository's address.
func TestDashboardBackup_FollowsTheRecord(t *testing.T) {
	store := &fleetbackuptest.Store{}
	f := newBackupFlow(t, store)
	f.HaveConvWithTitle("bkst-1111-2222-3333-444444444444", "worker")
	s, _ := readBackupStatus(t)
	assert.Equal(t, "off", s.State)

	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Backup = &config.BackupConfig{Enabled: true, Repository: "rest:https://me:hunter2@backup.example/x", PasswordFile: "/made-up/pw"}
	require.NoError(t, config.Save(cfg))
	s, body := readBackupStatus(t)
	assert.Equal(t, "never", s.State)
	assert.Equal(t, "rest:https://backup.example/x", s.Encrypted.Address)
	assert.NotContains(t, body, "hunter2")

	now := time.Now()
	agentd.RunFleetBackupTickForTest(now)
	s, _ = readBackupStatus(t)
	assert.Equal(t, "ok", s.State)
	assert.Equal(t, "encrypted", s.About)
	assert.Positive(t, s.Encrypted.Files)

	store.Err = errors.New(`Get "https://me:hunter2@backup.example/x": refused`)
	for i := 1; i <= 3; i++ {
		agentd.RunFleetBackupTickForTest(now.Add(time.Duration(i) * 2 * time.Hour))
	}
	s, body = readBackupStatus(t)
	assert.Equal(t, "warn", s.State)
	assert.Equal(t, 3, s.Encrypted.Failures)
	assert.Contains(t, s.Encrypted.Error, `https://backup.example/x`)
	assert.False(t, s.Git.On)
	assert.NotContains(t, s.Encrypted.Error, "hunter2")

	// A peer with full trust sees how they are doing, not where they go.
	rec := httptest.NewRecorder()
	agentd.ServePeerDashboardSnapshotForTest(rec, httptest.NewRequest(http.MethodGet, "/api/snapshot", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"backup":{"state":"warn"`)
	assert.NotContains(t, rec.Body.String(), "backup.example")
}

// Scenario: a restored machine says that it is held, with backups off as well.
func TestDashboardBackup_HeldShowsWithBackupsOff(t *testing.T) {
	newBackupFlow(t, &fleetbackuptest.Store{}).HaveGroup("held")
	require.NoError(t, restorehold.Write(config.DataDir(), restorehold.Info{Host: "old-box", BackupTime: time.Now()}))
	s, _ := readBackupStatus(t)
	assert.Equal(t, "held", s.State)
	require.NotNil(t, s.Held)
	assert.Equal(t, "old-box", s.Held.Host)
}
