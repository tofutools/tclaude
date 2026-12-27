package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const setupsPeer = "machine-x"

func trustedSetupsPeer(t *testing.T) ChangeBy {
	t.Helper()
	setupTestDB(t)
	require.NoError(t, TrustFederationPeer(FederationPeer{InstanceID: setupsPeer, PubKey: []byte("k"), Label: "x", TrustLevel: FederationTrustUnrestricted}))
	return ChangeBy{Peer: setupsPeer, Full: true}
}

// A machine that changes its key keeps what it set up, and the runs that it owns: taking the trust
// from the new key pauses both.
func TestPeerSetups_FollowTheMachinesNewKey(t *testing.T) {
	by := trustedSetupsPeer(t)
	made := processRunFixture(t, "run_made", "running", []byte(`{}`))
	made.By = by
	require.NoError(t, CreateProcessRun(made))
	for id, owner := range map[string]string{"run_owned": "peer:" + setupsPeer, "run_agents": "peer:" + setupsPeer + "/agent:agt_1", "run_other": "peer:" + setupsPeer + "-2"} {
		run := processRunFixture(t, id, "running", []byte(`{}`))
		run.Scope.Owner = owner
		require.NoError(t, CreateProcessRun(run))
	}
	d, err := Open()
	require.NoError(t, err)
	tx, err := d.Begin()
	require.NoError(t, err)
	require.NoError(t, rebindFederationIdentityTx(tx, setupsPeer, "machine-y", []byte("k2"), []byte("k"), time.Now()))
	require.NoError(t, tx.Commit())

	_, stopped, err := UntrustFederationPeerPausing("machine-y")
	require.NoError(t, err)
	ids := []string{}
	for _, s := range stopped {
		ids = append(ids, s.ID)
	}
	assert.ElementsMatch(t, []string{"run_made", "run_owned", "run_agents"}, ids)
	run, err := GetProcessRun("run_agents")
	require.NoError(t, err)
	assert.Equal(t, "peer:machine-y/agent:agt_1", run.Scope.Owner)
	assert.Equal(t, ProcessRunPausedByTrust, run.Scope.PausedBy)
}

// Retiring the agent that owns a schedule keeps why it is off: once the agent is back, it still
// can't switch on what was paused with the trust.
func TestPeerSetups_RetiringTheOwnerKeepsThePause(t *testing.T) {
	by := trustedSetupsPeer(t)
	agentID, _, err := EnsureAgentForConv("conv-owner", "test")
	require.NoError(t, err)
	id, err := InsertAgentCronJob(&AgentCronJob{Name: "theirs", OwnerConv: "conv-owner", TargetConv: "conv-owner", IntervalSeconds: 60, Body: "x", Enabled: true, By: by})
	require.NoError(t, err)
	job, err := GetAgentCronJob(id)
	require.NoError(t, err)
	require.Equal(t, agentID, job.OwnerAgent)
	_, err = TrustFederationPeerPausing(FederationPeer{InstanceID: setupsPeer, PubKey: []byte("k"), Label: "x", TrustLevel: FederationTrustRestricted})
	require.NoError(t, err)
	_, err = RetireAgentAuthorizationByConv("conv-owner", "test", "")
	require.NoError(t, err)
	job, err = GetAgentCronJob(id)
	require.NoError(t, err)
	assert.False(t, job.Enabled)
	assert.Equal(t, DisabledReasonTrustEnded, job.DisabledReason)
}

// A restricted machine that hands over a step of a run doesn't take over whose the run is.
func TestPeerSetups_ARestrictedMachineTakesOverNothing(t *testing.T) {
	by := trustedSetupsPeer(t)
	require.NoError(t, TrustFederationPeer(FederationPeer{InstanceID: "machine-r", PubKey: []byte("r"), Label: "r", TrustLevel: FederationTrustRestricted}))
	run := processRunFixture(t, "run_theirs", "running", []byte(`{}`))
	run.By = by
	require.NoError(t, CreateProcessRun(run))
	require.NoError(t, MarkProcessRunChanged("run_theirs", ChangeBy{Peer: "machine-r"}))
	_, stopped, err := UntrustFederationPeerPausing(setupsPeer)
	require.NoError(t, err)
	require.Len(t, stopped, 1)
	assert.Equal(t, "run_theirs", stopped[0].ID)
}
