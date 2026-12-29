package db

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorktreesMade(t *testing.T) {
	setupTestDB(t)
	made := WorktreeMade{Path: "/r-w", Repo: "/r", Branch: "w", Inode: math.MaxUint64, MadeBy: "agt_lead", MadeAt: time.Unix(5, 0)}
	require.NoError(t, RecordWorktreeMade(made))
	bind := func(inode uint64, by, agent string) bool {
		t.Helper()
		ok, err := BindWorktreeMade("/r-w", inode, by, agent)
		require.NoError(t, err)
		return ok
	}
	assert.False(t, bind(7, "agt_lead", "agt_a"), "another folder at the path")
	assert.False(t, bind(made.Inode, "", "agt_a"), "somebody else had it made")
	assert.True(t, bind(made.Inode, "agt_lead", "agt_a"))
	assert.False(t, bind(made.Inode, "agt_lead", "agt_b"), "the first one's")

	made.AgentID = "agt_a"
	of, err := WorktreesMadeFor("agt_a")
	require.NoError(t, err)
	assert.Equal(t, []WorktreeMade{made}, of)
	of, err = WorktreesMadeFor("")
	require.NoError(t, err)
	assert.Empty(t, of)

	// A new one at the same path is nobody's yet.
	again := WorktreeMade{Path: "/r-w", Repo: "/r", Branch: "x", Inode: 8, MadeAt: time.Unix(6, 0)}
	require.NoError(t, RecordWorktreeMade(again))
	require.NoError(t, ForgetWorktreeMade("/r-w", made.Inode))
	all, err := WorktreesMade()
	require.NoError(t, err)
	assert.Equal(t, []WorktreeMade{again}, all)
	require.NoError(t, ForgetWorktreeMade("/r-w", 8))
	at, err := WorktreeMadeAt("/r-w")
	require.NoError(t, err)
	assert.Nil(t, at)
}
