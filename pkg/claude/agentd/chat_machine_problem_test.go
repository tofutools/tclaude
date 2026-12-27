package agentd

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Two groups of a silent machine are one entry, with the channels of both and the older time.
func TestChatMachineProblem_TwoGroupsAreOne(t *testing.T) {
	setupTestDB(t)
	peer := &db.FederationPeer{InstanceID: "abc", Label: "laptop"}
	web, ops, dev := chatGroupThere{peer: peer, id: "1", name: "web"}, chatGroupThere{peer: peer, id: "2", name: "ops"}, chatGroupThere{peer: peer, id: "3", name: "dev"}
	silent := errors.New("silent")
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	all := addChatMachineProblem(nil, dev, silent, nil, time.Time{})
	all = addChatMachineProblem(all, web, silent, []chatChannelJSON{{ID: "a"}}, now)
	all = addChatMachineProblem(all, ops, silent, []chatChannelJSON{{ID: "b"}}, now.Add(-time.Hour))
	require.Len(t, all, 1)
	assert.Equal(t, []string{"dev", "web", "ops"}, all[0].Groups)
	assert.Len(t, all[0].Channels, 2)
	at, err := time.Parse(time.RFC3339, all[0].AsOf)
	require.NoError(t, err)
	assert.True(t, now.Add(-time.Hour).Equal(at), all[0].AsOf)
}
