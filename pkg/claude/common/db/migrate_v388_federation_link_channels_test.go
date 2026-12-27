package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The links between machines that exist open chat channels, but for one into a group here whose
// members are hidden: nobody here agreed to more than messages. A peer that may do everything
// here needs no such agreement.
func TestMigrateV387toV388_LinksThatExist(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	g, err := CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	_, err = d.Exec(`ALTER TABLE federation_group_links DROP COLUMN channels_off; UPDATE schema_version SET version = 387;
		INSERT INTO federation_peers (instance_id, pubkey, label, name, trusted_at, trust_level) VALUES ('other', x'01', 'other', '', 1, 'restricted'), ('own', x'02', 'own', '', 1, 'unrestricted')`)
	require.NoError(t, err)
	want := map[string]bool{}
	for _, l := range []struct {
		id, peer, direction string
		hidden, off         bool
	}{
		{"agreed", "other", "in", false, false},
		{"not agreed", "other", "in", true, true},
		{"ours", "other", "out", true, false},
		{"own machine", "own", "in", true, false},
	} {
		_, err = d.Exec(`INSERT INTO federation_group_links (id, local_group_id, peer, remote_group_id, remote_group_name, direction, mode, local_state, remote_state, proposal_id, item_id, created_at, updated_at, members_hidden)
			VALUES (?1, ?2, ?3, 'theirs', 'beta', ?4, 'members->members', 'active', 'active', 'p', ?1, 1, 1, ?5)`, l.id, g, l.peer, l.direction, l.hidden)
		require.NoError(t, err)
		want[l.id] = l.off
	}
	require.NoError(t, migrateV387toV388(d))
	links, err := ListFederationGroupLinks(g)
	require.NoError(t, err)
	got := map[string]bool{}
	for _, l := range links {
		got[l.ID] = l.ChannelsOff
	}
	assert.Equal(t, want, got)
}
