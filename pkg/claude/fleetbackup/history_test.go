package fleetbackup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBackupHistory_PagesAndNewerArrival(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	require.NoError(t, os.MkdirAll(filepath.Dir(historyFile(home)), 0o700))
	for i := 1; i <= 15; i++ {
		require.NoError(t, appendHistory(home, History{Destination: fmt.Sprint(i)}))
	}
	rows, more, err := PastRuns(0, 3)
	require.NoError(t, err)
	require.True(t, more)
	require.Len(t, rows, 3)
	require.Equal(t, "15", rows[0].Destination)
	require.NoError(t, appendHistory(home, History{Destination: "new"}))
	rows, more, err = PastRuns(rows[2].ID, 10)
	require.NoError(t, err)
	require.True(t, more)
	require.Len(t, rows, 10)
	require.Equal(t, "12", rows[0].Destination)
	rows, more, err = PastRuns(rows[9].ID, 10)
	require.NoError(t, err)
	require.False(t, more)
	require.Len(t, rows, 2)
	require.Equal(t, "1", rows[1].Destination)
}

func TestBackupHistory_OnlySafeSummary(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Dir(historyFile(home)), 0o700))
	repository := "rest:https://owner:secret@backup.example/signedpath?sig=private"
	state := State{Files: 45, Bytes: 5000, Added: 900, Snapshot: "good", Warnings: []string{"extra folder /private/person inaccessible"}, harnesses: []string{"claude"}, extra: 2}
	remember(Scheduled(t.Context()), home, Encrypted, repository, time.Now(), state, nil)
	remember(t.Context(), home, Encrypted, repository, time.Now(), state, errors.New("auth: secret in /private/person"))
	rows, err := loadHistory(home)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "manual", rows[0].Source)
	require.Empty(t, rows[0].Snapshot, "do not attribute an old success to the failure")
	require.NotEmpty(t, rows[0].Problem)
	require.Equal(t, "scheduled", rows[1].Source)
	require.Equal(t, 2, rows[1].Extra)
	require.Equal(t, []string{"claude"}, rows[1].Harnesses)
	require.Contains(t, rows[1].Destination, "backup.example")
	require.NotEmpty(t, rows[1].Warnings)
	raw, err := json.Marshal(rows)
	require.NoError(t, err)
	for _, private := range []string{"private", "owner", "secret", "signedpath", "person"} {
		require.NotContains(t, string(raw), private)
	}
	require.Equal(t, "rclone", historyDestination("rclone::sftp,host=h,pass=secret:path"))
	require.NotEmpty(t, problemCategory(context.Canceled))
}
