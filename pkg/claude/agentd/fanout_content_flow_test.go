package agentd_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// A group fan-out composes each recipient's message for that recipient, so a
// cron job can send every member something of its own (a wheel draw). A
// recipient whose message cannot be composed gets no row and is reported,
// and the others are still sent theirs.
func TestFanOut_ComposesEachRecipientsOwnMessage(t *testing.T) {
	f := newFlow(t)
	g := f.HaveGroup("crew")
	const owner = "foc1-ownr-aaaa-bbbb-cccc-000000000001"
	const ann = "foc1-anna-aaaa-bbbb-cccc-000000000002"
	const bob = "foc1-bobb-aaaa-bbbb-cccc-000000000003"
	const cid = "foc1-cidd-aaaa-bbbb-cccc-000000000004"
	for _, m := range []string{owner, ann, bob, cid} {
		f.HaveMember("crew", m)
	}

	var asked []string
	ids, errs, err := agentd.FanOutWithContent(g, owner, func(to string) (string, string, error) {
		asked = append(asked, to)
		if to == cid {
			return "", "", errors.New("wheel is empty")
		}
		return "nudge for " + to[:9], "body for " + to[:9], nil
	})
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{ann, bob, cid}, asked, "composed once per recipient, never for the sender")
	for _, m := range []string{ann, bob} {
		rows, err := db.ListAgentMessagesForConv(m, 10)
		require.NoError(t, err)
		require.Len(t, rows, 1, m)
		assert.Equal(t, ids[m], rows[0].ID, "the reported message id is the recipient's row")
		assert.Equal(t, "nudge for "+m[:9], rows[0].Subject)
		assert.Equal(t, "body for "+m[:9], rows[0].Body)
	}
	require.Contains(t, ids, cid, "a recipient whose message failed is still reported")
	assert.Zero(t, ids[cid], "no row for a recipient whose message failed")
	assert.Equal(t, "wheel is empty", errs[cid])
	assert.Zero(t, msgRowCount(t, cid))
}
