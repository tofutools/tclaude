package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A database from before can be taken there, and back by dropping what is new. Then: of a thread
// one notice waits for each agent, the newest, and a question stays its own. The record of who
// wrote there ends by itself.
func TestMigrateV389toV390_ChatNoticesThere(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`DROP TABLE chat_threads_there; DROP TABLE chat_notices_there; UPDATE schema_version SET version = 389`)
	require.NoError(t, err, "and so it can be migrated away from")
	require.NoError(t, migrateV389toV390(d))
	require.NoError(t, migrateV395toV396(d)) // what is written now has its column

	now := time.Now()
	add := func(post, why, participant string) (int64, error) {
		return AddChatNoticeThere(ChatNoticeThere{Peer: "inst_a", Group: "grp_a", Channel: "ch_a", Thread: "po_root", Post: post, Participant: participant, Why: why, CreatedAt: now},
			"conv-ann", "env_"+post+participant, now.Add(time.Hour))
	}
	first, err := add("po_1", ChatWakeThread, "agt_ann")
	require.NoError(t, err)
	asked, err := add("po_2", ChatWakeAsked, "agt_ann")
	require.NoError(t, err)
	last, err := add("po_3", ChatWakeNamed, "agt_ann")
	require.NoError(t, err)
	_, err = add("po_3", ChatWakeNamed, "agt_ann")
	assert.ErrorIs(t, err, ErrFederationDuplicate)
	gone, err := ChatNoticeThereOf(first)
	require.NoError(t, err)
	assert.Nil(t, gone)
	n, err := ChatNoticeThereOf(last)
	require.NoError(t, err)
	assert.Equal(t, "po_3", n.Post)
	require.NoError(t, SettleChatNoticeThere("inst_a", "po_2", "agt_ann"))
	n, err = ChatNoticeThereOf(asked)
	require.NoError(t, err)
	assert.True(t, n.Settled)
	none, err := add("po_3", ChatWakeNamed, ChatOperator)
	require.NoError(t, err)
	assert.Zero(t, none, "the operator has no message")

	require.NoError(t, WroteInChatThere("inst_a", "po_root", "agt_ann", now))
	for after, want := range map[time.Duration]bool{0: true, ChatThreadThereKept + time.Hour: false} {
		wrote, err := ChatWroteThere("inst_a", "po_root", "agt_ann", now.Add(after))
		require.NoError(t, err)
		assert.Equal(t, want, wrote)
	}
	require.NoError(t, WroteInChatThere("inst_a", "po_other", "agt_ann", now.Add(ChatThreadThereKept+time.Hour)))
	wrote, err := ChatWroteThere("inst_a", "po_root", "agt_ann", now)
	require.NoError(t, err)
	assert.False(t, wrote)
}
