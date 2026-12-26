package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The links that exist open channels, but for one that an owner of the group it comes from made
// with nothing to show for a say in the other.
func TestMigrateV380toV381_LinksThatExist(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	a, err := CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	want := map[int64]bool{}
	link := func(to, by string, channels bool, also ...string) {
		t.Helper()
		b, err := CreateAgentGroup(to, "")
		require.NoError(t, err)
		id, err := InsertAgentGroupLink(a, b, LinkModeMembersToMembers, "", true)
		require.NoError(t, err)
		_, err = d.Exec(`UPDATE agent_group_links SET by_agent = ? WHERE id = ?`, by, id)
		require.NoError(t, err)
		want[id] = channels
		for _, q := range also {
			_, err = d.Exec(q, b)
			require.NoError(t, err)
		}
	}
	owner := func(agent, group string) string {
		return `INSERT INTO agent_group_owners (group_id, agent_id, granted_at) VALUES (` + group + `, '` + agent + `', 1)`
	}
	own := func(agent string) {
		_, err := d.Exec(owner(agent, "?"), a)
		require.NoError(t, err)
	}
	for _, agent := range []string{"agt_only", "agt_both", "agt_grant", "agt_back", "agt_sudo"} {
		own(agent)
	}
	link("by-operator", "", true)
	link("not-known", "agt_gone", true)
	link("own-side-only", "agt_only", false)
	link("both-sides", "agt_both", true, owner("agt_both", "?"))
	link("granted", "agt_grant", true, `INSERT INTO agent_permissions (agent_id, slug, granted_at) SELECT 'agt_grant', 'groups.link.add', ?`)
	link("sudo", "agt_sudo", true, `INSERT INTO agent_sudo_grants (agent_id, slug, granted_at, expires_at, granted_by) SELECT 'agt_sudo', 'groups.link.add', 1, 2, ?`)
	link("with-its-reverse", "agt_back", true, `INSERT INTO agent_group_links (from_group_id, to_group_id, mode, created_at, by_agent) SELECT ?, id, 'members->members', 1, 'agt_back' FROM agent_groups WHERE name = 'alpha'`)

	_, err = d.Exec(`ALTER TABLE agent_group_links DROP COLUMN channels; UPDATE schema_version SET version = 380`)
	require.NoError(t, err, "and so it can be migrated away from")
	require.NoError(t, migrateV380toV381(d))
	for id, channels := range want {
		l, err := GetAgentGroupLinkByID(id)
		require.NoError(t, err)
		g, err := GetAgentGroupByID(l.ToGroupID)
		require.NoError(t, err)
		assert.Equal(t, channels, l.Channels, g.Name)
	}
}
