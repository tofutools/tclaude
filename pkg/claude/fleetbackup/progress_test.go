package fleetbackup

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Restic writes a stream. A read may end mid-line, and some backups
// produce only a summary. Neither 100% nor a summary means success.
func TestResticProgress(t *testing.T) {
	var got []Progress
	w := &resticStatus{report: func(p Progress) { got = append(got, p) }}
	for _, piece := range []string{
		`{"message_type":"status","files_done":2,"bytes_done":10,"current_files":["/private"]}` + "\n",
		`{"message_type":"status","total_bytes":100,"bytes_done":`,
		`50,"files_done":3,"total_files":7}` + "\ninvalid\n" + `{"message_type":"status","total_bytes":100,"bytes_done":100}` + "\n",
		`{"message_type":"summary","total_bytes_processed":101,"total_files_processed":8}` + "\n",
	} {
		n, err := w.Write([]byte(piece))
		require.NoError(t, err)
		require.Equal(t, len(piece), n)
	}
	require.Equal(t, []Progress{
		{Phase: "copying", Bytes: 10, Files: 2},
		{Phase: "copying", Bytes: 50, TotalBytes: 100, Files: 3, TotalFiles: 7},
		{Phase: "finalizing", Bytes: 100, TotalBytes: 100},
		{Phase: "finalizing", Bytes: 101, Files: 8},
	}, got)
}
