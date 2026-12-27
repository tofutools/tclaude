package agentd_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testharness"
)

// trustedMachineQueues has a linked machine with unrestricted trust ask for a spawn, as its
// dialog does, while this machine is full. It returns the agent that holds the place.
func trustedMachineQueues(t *testing.T, fh *fedHarness) (occupant string) {
	t.Helper()
	fh.f.HaveGroup("crew")
	setFedTrustLevel(t, fh, db.FederationTrustUnrestricted)
	_, err := config.Update(func(c *config.Config, e error) error {
		c.Features = &config.FeaturesConfig{Chat: true}
		return e
	})
	require.NoError(t, err)
	setCapacity(t, config.CapacityConfig{MaxLiveAgents: 1, WhenFull: config.CapacityWhenFullQueue})
	first := fh.f.AsHuman().Spawn("crew", "first")
	rec := testharness.Serve(agentd.PeerViewHandler(fh.peer.id.ID()), testharness.JSONRequest(t, http.MethodPost,
		"/api/groups/crew/spawn?as=local", map[string]any{"name": "waiter", "initial_message": "Paint the shed", "auto_focus": false}))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	return first.TmuxSession
}

func queueOutcome(t *testing.T) *db.SpawnQueueEntry {
	t.Helper()
	all, err := db.ListSpawnQueue(true)
	require.NoError(t, err)
	require.Len(t, all, 1)
	return all[0]
}

// Scenario: the operator of a trusted machine asks for a spawn that has to wait. It stays that
// operator's: in the queue's list, in the audit log when it launches, and nothing is posted in
// the chat in the name of the operator here.
func TestSpawnQueue_ATrustedMachinesSpawnStaysItsOwn(t *testing.T) {
	fh := newFedHarness(t)
	occupant := trustedMachineQueues(t, fh)
	machine := fh.peer.id.ID()

	list, _ := spawnQueueList(t, fh.f, "")
	require.Len(t, list.Entries, 1)
	assert.Equal(t, db.SpawnRequesterPeer, list.Entries[0].RequesterKind)
	assert.Contains(t, list.Entries[0].RequestedBy, "operator of linked node ")

	fh.f.MarkOffline(occupant)
	agentd.RunSpawnQueueForTest()
	e := queueOutcome(t)
	require.Equal(t, db.SpawnQueueLaunched, e.State, e.Reason)
	assert.Equal(t, machine, e.RequesterPeer)

	mail := queueMailToMachine(t, fh)
	assert.Equal(t, "Queued spawn launched", mail.Subject)
	assert.Contains(t, mail.Body, `The spawn ("waiter") that you asked for in group "crew"`)
	assert.Contains(t, mail.Body, "is through: launched as ")
	assert.Contains(t, mail.Body, "agt_")

	rows, err := db.ListAuditLog(db.AuditLogFilter{Limit: 100})
	require.NoError(t, err)
	launched := 0
	for _, row := range rows {
		if row.Verb == "spawn.queue.launched" {
			launched++
			assert.Equal(t, "remote:operator@"+machine, row.ActorLabel)
			assert.NotEqual(t, db.AuditActorHuman, row.ActorKind)
			assert.Equal(t, "federation", row.Source)
		}
	}
	assert.Equal(t, 1, launched)

	g, err := db.GetAgentGroupByName("crew")
	require.NoError(t, err)
	main, err := db.ChatMainChannel(g.ID)
	require.NoError(t, err)
	posts, err := db.ListChatPosts(main.ID, db.ChatPostPage{Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, posts, "no link lets that machine post here")
	assert.Zero(t, main.LastSeq, "nor was there a post")
	started := false
	for _, m := range fh.f.ListGroupMembers("crew") {
		if m.Title == "waiter" {
			started = true
			fh.f.AssertSpawnInitialPrompt(m.ConvID, "Paint the shed", 10*time.Second)
		}
	}
	assert.True(t, started, "the agent has its task itself")
}

// Scenario: the trust is lowered, or the link removed, while the spawn waits. It does not
// launch, and the entry says why.
func TestSpawnQueue_AMachineWithoutTrustLaunchesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		change func(t *testing.T, fh *fedHarness)
		reason string
	}{
		"lowered": {func(t *testing.T, fh *fedHarness) { setFedTrustLevel(t, fh, db.FederationTrustRestricted) }, "lost its unrestricted trust"},
		"unlinked": {func(t *testing.T, fh *fedHarness) {
			rec := fedHuman(t, fh.f, http.MethodPost, "/v1/federation/peers/untrust", map[string]any{"instance": "bob"})
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, db.SpawnQueueFailed, queueOutcome(t).State, "at once")
		}, "was unlinked"},
		"federation off": {func(t *testing.T, _ *fedHarness) {
			_, err := config.Update(func(c *config.Config, e error) error {
				c.Federation.Enabled = false
				return e
			})
			require.NoError(t, err)
		}, "federation was off"},
	} {
		t.Run(name, func(t *testing.T) {
			fh := newFedHarness(t)
			occupant := trustedMachineQueues(t, fh)
			c.change(t, fh)
			fh.f.MarkOffline(occupant)
			agentd.RunSpawnQueueForTest()
			e := queueOutcome(t)
			assert.Equal(t, db.SpawnQueueFailed, e.State)
			assert.Contains(t, e.Reason, c.reason)
			told, err := db.ListHumanMessagesPage(db.HumanMessageFilter{}, 0, 50)
			require.NoError(t, err)
			notices := 0
			for _, m := range told {
				if m.Subject == "Queued spawn failed" {
					notices++
					assert.Contains(t, m.Body, "of the operator of linked node bob")
					assert.Contains(t, m.Body, c.reason)
				}
			}
			assert.Equal(t, 1, notices)
			outbox, err := db.ListFederationOutbox(50)
			require.NoError(t, err)
			mails := 0
			for _, row := range outbox {
				if row.Kind == proto.KindOperatorMail {
					mails++
				}
			}
			assert.Equal(t, map[bool]int{true: 0, false: 1}[name == "unlinked"], mails, "their operator is told while there is a link")
			rows, err := db.ListAuditLog(db.AuditLogFilter{Limit: 100})
			require.NoError(t, err)
			assert.True(t, slices.ContainsFunc(rows, func(row db.AuditLogEntry) bool {
				return row.Verb == "spawn.queue.failed" && row.ActorLabel == "remote:operator@"+fh.peer.id.ID()
			}))
			for _, m := range fh.f.ListGroupMembers("crew") {
				assert.NotEqual(t, "waiter", m.Title)
			}
		})
	}
}

// Scenario: the machine is unlinked while its spawn waits, and linked anew before its turn. What
// it asked for under the old link does not launch.
func TestSpawnQueue_ANewLinkStartsNothingOfTheOldOne(t *testing.T) {
	fh := newFedHarness(t)
	occupant := trustedMachineQueues(t, fh)
	p, err := db.GetFederationPeer(fh.peer.id.ID())
	require.NoError(t, err)
	_, err = db.UntrustFederationPeer(p.InstanceID)
	require.NoError(t, err)
	require.NoError(t, db.TrustFederationPeer(*p))
	fh.f.MarkOffline(occupant)
	agentd.RunSpawnQueueForTest()
	e := queueOutcome(t)
	assert.Equal(t, db.SpawnQueueFailed, e.State)
	assert.Equal(t, db.SpawnQueuePeerUnlinked, e.Reason)
}

// Scenario: the spawn carries the other operator's Claude subscription. The token is never
// stored, so the spawn does not wait without it.
func TestSpawnQueue_ASpawnWithASubscriptionDoesNotWait(t *testing.T) {
	fh := newFedHarness(t)
	trustedMachineQueues(t, fh)
	rec := testharness.Serve(agentd.PeerViewHandler(fh.peer.id.ID()), testharness.JSONRequest(t, http.MethodPost,
		"/api/groups/crew/spawn?as=local", map[string]any{"name": "other", "auto_focus": false, "claude_subscription_token": fakeSubscriptionToken}))
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "never stored")
	assert.NotContains(t, rec.Body.String(), fakeSubscriptionToken)
}

// queueMailToMachine waits for the one mail to the other machine's operator.
func queueMailToMachine(t *testing.T, fh *fedHarness) (mail proto.MailPayload) {
	t.Helper()
	fedEventually(t, "mail to the operator who asked", func() bool {
		agentd.FlushFederationOutboxForTest()
		got := fh.peer.envelopes(proto.KindOperatorMail)
		if len(got) == 0 {
			return false
		}
		require.Len(t, got, 1)
		assert.Empty(t, got[0].From.Agent)
		require.NoError(t, got[0].DecodePayload(&mail))
		return true
	})
	return mail
}

// Scenario: the operator here cancels a spawn that the other machine's operator asked for, and
// that one reads it.
func TestSpawnQueue_ACancelledSpawnIsToldToItsMachine(t *testing.T) {
	fh := newFedHarness(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	trustedMachineQueues(t, fh)
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), testharness.JSONRequest(t, http.MethodDelete,
		fmt.Sprintf("/api/spawn-queue/%d", queueOutcome(t).ID), nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	mail := queueMailToMachine(t, fh)
	assert.Equal(t, "Queued spawn cancelled", mail.Subject)
	assert.Contains(t, mail.Body, "was cancelled here and will not launch")
}

// Scenario: this daemon restarts while it launches a spawn of a linked machine's operator, and no
// agent comes up. That operator is told, as of a refusal.
func TestSpawnQueue_ARestartIsToldToTheMachineThatAsked(t *testing.T) {
	fh := newFedHarness(t)
	trustedMachineQueues(t, fh)
	e := queueOutcome(t)
	reserved := db.NewAgentID()
	ok, err := db.ClaimSpawnQueueEntry(e.ID, reserved)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, db.InsertPendingSpawn(&db.PendingSpawn{Label: "spwn-cut", AgentID: reserved, GroupID: e.GroupID, Launching: true, CapacityReserved: true}))
	for _, later := range []time.Duration{time.Hour, 2 * time.Hour} {
		agentd.ReconcileSpawnQueueAtForTest(time.Now().Add(later))
	}
	mail := queueMailToMachine(t, fh)
	assert.Equal(t, "Queued spawn failed", mail.Subject)
	assert.Contains(t, mail.Body, "restart")
}
