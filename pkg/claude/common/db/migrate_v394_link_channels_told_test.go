package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Nobody was told of the links that exist, and the column can be dropped again. Then: the message
// and the marks are stored all or not at all, and once.
func TestMigrateV393toV394_LinkChannelsTold(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	g, err := CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	_, err = d.Exec(`ALTER TABLE federation_group_links DROP COLUMN channels_told; UPDATE schema_version SET version = 393`)
	require.NoError(t, err, "and so it can be migrated away from")
	for _, id := range []string{"one", "two"} {
		_, err = d.Exec(`INSERT INTO federation_group_links (id, local_group_id, peer, remote_group_id, remote_group_name, direction, mode, local_state, remote_state, proposal_id, item_id, created_at, updated_at)
			VALUES (?1, ?2, 'bob', 'theirs', 'beta', 'in', 'members->members', 'active', 'active', 'p', ?1, 1, 1)`, id, g)
		require.NoError(t, err)
	}
	require.NoError(t, migrateV393toV394(d))
	expect := func(one, two bool, messages int) {
		t.Helper()
		for id, want := range map[string]bool{"one": one, "two": two} {
			l, err := GetFederationGroupLink(id)
			require.NoError(t, err)
			assert.Equal(t, want, l.ChannelsTold, id)
		}
		var n int
		require.NoError(t, d.QueryRow(`SELECT count(*) FROM human_messages`).Scan(&n))
		assert.Equal(t, messages, n)
	}
	expect(false, false, 0)

	_, err = d.Exec(`CREATE TRIGGER no_message BEFORE INSERT ON human_messages BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
	require.NoError(t, err)
	_, err = TellOfLinkChannels([]string{"one"}, &HumanMessage{Subject: "links"})
	require.Error(t, err)
	expect(false, false, 0)
	_, err = d.Exec(`DROP TRIGGER no_message`)
	require.NoError(t, err)

	told, err := TellOfLinkChannels([]string{"one"}, &HumanMessage{Subject: "links"})
	require.NoError(t, err)
	assert.True(t, told)
	expect(true, false, 1)
	told, err = TellOfLinkChannels([]string{"one", "two"}, &HumanMessage{Subject: "links"})
	require.NoError(t, err)
	assert.False(t, told, "the text is about one that they know of")
	expect(true, false, 1)
	told, err = TellOfLinkChannels([]string{"one", "two"}, nil)
	require.NoError(t, err)
	assert.True(t, told, "they read it elsewhere")
	expect(true, true, 1)
}
