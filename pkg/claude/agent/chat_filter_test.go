package agent

import (
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --done-since is a time as for --since, and the command for another page has it too.
func TestChatFilterDoneSince(t *testing.T) {
	p := &chatHistoryParams{}
	p.DoneSince = "7d"
	q := url.Values{}
	require.NoError(t, p.set(q))
	at, err := time.Parse(time.RFC3339Nano, q.Get("done_since"))
	require.NoError(t, err)
	assert.InDelta(t, 7*24, time.Since(at).Hours(), 2, "days, also where a clock was changed")
	assert.Equal(t, " --done-since 7d", p.again())
	p.DoneSince = "soon"
	assert.ErrorContains(t, p.set(url.Values{}), "--done-since")
}
