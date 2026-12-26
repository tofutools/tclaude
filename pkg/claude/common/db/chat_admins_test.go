package db

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Who made a channel before there were admins is its first one, if they are in it.
func TestMigrateV370toV371_TheMakerIsAdmin(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	group, err := CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	mustExec(t, d, `INSERT INTO agent_group_members (group_id, agent_id, joined_at) VALUES (?, 'agt_in', 1)`, group)
	made := map[string]string{}
	for i, c := range []struct {
		by             string
		private, guest bool
	}{{by: "agt_in"}, {by: "agt_in", private: true}, {by: "agt_gone"}, {by: "agt_gone", private: true}, {by: "agt_guest", private: true, guest: true}, {by: ChatOperator}} {
		ch, err := CreateChatChannel(NewChatChannel{GroupID: group, Name: fmt.Sprint("c", i), CreatedBy: c.by, Private: c.private, Guest: c.guest})
		require.NoError(t, err)
		made[ch.ID] = c.by
	}
	_, err = ChatMainChannel(group)
	require.NoError(t, err)
	for _, trigger := range []string{"chat_member_joined_group", "chat_owner_joined_group", "chat_member_left_group", "chat_owner_left_group", "chat_steward_seated", "chat_steward_left", "chat_steward_moved"} {
		mustExec(t, d, `DROP TRIGGER `+trigger)
	}
	mustExec(t, d, `DROP TABLE chat_admins`)
	mustExec(t, d, `DROP TABLE chat_invitations`)
	mustExec(t, d, `ALTER TABLE chat_channels DROP COLUMN members_version`)
	require.NoError(t, migrateV370toV371(d))
	admins, err := ChatAdmins("")
	require.NoError(t, err)
	stored, err := queryRows(d, func(s rowScanner) (id string, err error) { return id, s.Scan(&id) }, `SELECT channel_id FROM chat_admins`)
	require.NoError(t, err)
	assert.Len(t, stored, 3)
	for id, by := range made {
		if by == "agt_in" || by == "agt_guest" {
			assert.Equal(t, []string{by}, admins[id])
		} else {
			assert.Empty(t, admins[id], by)
		}
	}
}
