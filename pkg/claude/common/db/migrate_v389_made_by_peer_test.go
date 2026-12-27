package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What is from before the migration names no machine and says that it is from before, until the
// operator decides on it; what is made afterwards doesn't say so.
func TestMigrateV389_WhatIsFromBeforeSaysSo(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	older := func() bool {
		t.Helper()
		on, err := OlderSetupsGoOn()
		require.NoError(t, err)
		return on
	}
	id, err := InsertAgentCronJob(&AgentCronJob{Name: "old", OwnerConv: "c", TargetConv: "c", IntervalSeconds: 60, Body: "x", Enabled: true})
	require.NoError(t, err)
	require.False(t, older())

	for _, table := range []string{"agent_cron_jobs", "trigger_rules", "agent_standing_orders", "process_runs"} {
		for _, column := range []string{"made_by_peer", "made_by_act"} {
			_, err := d.Exec(`ALTER TABLE ` + table + ` DROP COLUMN ` + column)
			require.NoError(t, err)
		}
	}
	for _, drop := range []string{"trigger_rules DROP COLUMN disabled_reason", "group_wave_choreography DROP COLUMN made_by_peer", "pending_spawns DROP COLUMN made_by_peer"} {
		_, err := d.Exec(`ALTER TABLE ` + drop)
		require.NoError(t, err)
	}
	_, err = d.Exec(`UPDATE schema_version SET version=388`)
	require.NoError(t, err)
	require.NoError(t, migrateV388toV389(d))

	var version int
	require.NoError(t, d.QueryRow(`SELECT version FROM schema_version`).Scan(&version))
	assert.Equal(t, 389, version)
	assert.True(t, older())
	require.NoError(t, SetAgentCronJobEnabledBy(id, false, ChangeBy{Operator: true}))
	assert.False(t, older(), "it is off")
	require.NoError(t, SetAgentCronJobEnabledBy(id, true, ChangeBy{Operator: true}))
	assert.False(t, older(), "the operator switched it on: it is theirs")
}

// The pause and the lowered trust are one step: when the pause fails, the trust stays as it is.
func TestPeerSetups_NoPauseNoLoweredTrust(t *testing.T) {
	setupTestDB(t)
	const peer = "machine-x"
	require.NoError(t, TrustFederationPeer(FederationPeer{InstanceID: peer, PubKey: []byte("k"), Label: "x", TrustLevel: FederationTrustUnrestricted}))
	id, err := InsertAgentCronJob(&AgentCronJob{Name: "theirs", OwnerConv: "c", TargetConv: "c", IntervalSeconds: 60, Body: "x", Enabled: true,
		By: ChangeBy{Peer: peer, Full: true}})
	require.NoError(t, err)
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`CREATE TRIGGER no_pause BEFORE UPDATE ON agent_cron_jobs BEGIN SELECT RAISE(ABORT, 'disk'); END`)
	require.NoError(t, err)
	_, err = TrustFederationPeerPausing(FederationPeer{InstanceID: peer, PubKey: []byte("k"), Label: "x", TrustLevel: FederationTrustRestricted})
	require.Error(t, err)
	_, _, err = UntrustFederationPeerPausing(peer)
	require.Error(t, err)
	p, err := GetFederationPeer(peer)
	require.NoError(t, err)
	assert.Equal(t, FederationTrustUnrestricted, p.TrustLevel)
	job, err := GetAgentCronJob(id)
	require.NoError(t, err)
	assert.True(t, job.Enabled)
}
