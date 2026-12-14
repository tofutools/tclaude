package agentd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// TestNewestBackgroundStamp: the bound a shared process snapshot must meet
// is the newest launch or re-stamp across both ledgers, except a websocket
// watch, which has no process to find.
func TestNewestBackgroundStamp(t *testing.T) {
	base := time.Unix(1_000, 0)
	shells := map[string]db.BgShellSeen{"a": {Seen: base}, "b": {Seen: base.Add(3 * time.Second)}}
	monitors := map[string]db.MonitorSeen{
		"m":  {Seen: base.Add(2 * time.Second)},
		"ws": {Seen: base.Add(time.Minute), WS: true},
	}
	assert.Equal(t, base.Add(3*time.Second), newestBackgroundStamp(shells, monitors))
	assert.Equal(t, base.Add(2*time.Second), newestBackgroundStamp(nil, monitors))
	assert.True(t, newestBackgroundStamp(nil, nil).IsZero())
}
