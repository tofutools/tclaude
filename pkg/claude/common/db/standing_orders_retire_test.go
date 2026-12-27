package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/hookevents"
)

// Retiring an agent must take its standing orders with it, in the same
// transaction that revokes its grants. An order is durable guidance that keeps
// arriving on every boundary; a retired agent whose orders kept firing would
// keep instructing live agents after it lost the authority to instruct anyone.
func TestStandingOrder_RetireOwnerDisablesOrders(t *testing.T) {
	setupTestDB(t)
	const owner = "standing-retire-owner"
	agentID, _, err := EnsureAgentForConv(owner, "test")
	require.NoError(t, err)
	require.NotEmpty(t, agentID)

	o := sampleOrder("owned-by-retiree")
	o.OwnerAgent = agentID
	o.OwnerConv = owner
	id, err := InsertStandingOrder(o)
	require.NoError(t, err)
	before, err := GetStandingOrder(id)
	require.NoError(t, err)
	require.NotNil(t, before)

	out, err := RetireAgentAuthorizationByConv(owner, "human", "test")
	require.NoError(t, err)
	require.True(t, out.Retired)
	assert.Equal(t, int64(1), out.StandingOrdersDisabled,
		"the retire outcome reports what it disabled, so the caller can tell the operator")

	got, err := GetStandingOrder(id)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.False(t, got.Enabled)
	assert.Equal(t, before.Revision, got.Revision,
		"retirement must not re-arm the delivery cadence")
	assert.Equal(t, before.RowVersion+1, got.RowVersion,
		"retirement must invalidate stale dashboard writers")
	assert.NotEqual(t, before.UpdatedAt, got.UpdatedAt,
		"retirement keeps its audit timestamp current")
	assert.Equal(t, StandingDisabledReasonAgentRetired, got.DisabledReason,
		"the marker records WHY, so a later reinstate can tell this apart from a hand-disabled order")
}

// Reinstating an agent must not resurrect its orders.
//
// This is the asymmetry that matters: retirement is a judgement about the
// agent, and undoing it restores the agent's ability to act, not automatically
// everything it had previously set running. Guidance that starts re-injecting
// itself into other agents' turns because an unrelated reinstate happened is a
// silent re-authorization nobody asked for; the operator re-enables what they
// still want.
func TestStandingOrder_ReinstateDoesNotResurrectOrders(t *testing.T) {
	setupTestDB(t)
	const owner = "standing-reinstate-owner"
	agentID, _, err := EnsureAgentForConv(owner, "test")
	require.NoError(t, err)

	o := sampleOrder("survives-reinstate")
	o.OwnerAgent = agentID
	o.OwnerConv = owner
	id, err := InsertStandingOrder(o)
	require.NoError(t, err)

	_, err = RetireAgentAuthorizationByConv(owner, "human", "test")
	require.NoError(t, err)
	reinstated, err := ReinstateAgentByID(agentID)
	require.NoError(t, err)
	require.True(t, reinstated)

	got, err := GetStandingOrder(id)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.False(t, got.Enabled, "reinstate restores the agent, not its standing orders")
	assert.Equal(t, StandingDisabledReasonAgentRetired, got.DisabledReason)

	// The read path the hook uses agrees with the stored row. A resurrection
	// bug that only showed up here — an enabled row the ledger then acts on —
	// is the one that would actually deliver text to a live agent.
	live, err := ListEnabledStandingOrdersForEvent(StandingTriggerSessionStart)
	require.NoError(t, err)
	for _, l := range live {
		assert.NotEqual(t, id, l.ID, "a retired owner's order must not appear in the delivery read path")
	}
}

// Retiring twice must not inflate the count. The UPDATE is guarded on the row
// not already being in the target state, so a repeat retire reports zero.
func TestStandingOrder_RetireIsIdempotent(t *testing.T) {
	setupTestDB(t)
	const owner = "standing-retire-twice"
	agentID, _, err := EnsureAgentForConv(owner, "test")
	require.NoError(t, err)

	o := sampleOrder("retire-twice")
	o.OwnerAgent = agentID
	o.OwnerConv = owner
	_, err = InsertStandingOrder(o)
	require.NoError(t, err)

	first, err := RetireAgentAuthorizationByConv(owner, "human", "test")
	require.NoError(t, err)
	require.Equal(t, int64(1), first.StandingOrdersDisabled)

	reinstated, err := ReinstateAgentByID(agentID)
	require.NoError(t, err)
	require.True(t, reinstated)

	second, err := RetireAgentAuthorizationByConv(owner, "human", "test")
	require.NoError(t, err)
	assert.Zero(t, second.StandingOrdersDisabled,
		"the order was already disabled with this reason; re-retiring changes nothing")
}

// Retirement is scoped to the retiree. Another agent's orders — including ones
// aimed at the same group — are untouched.
func TestStandingOrder_RetireLeavesOtherOwnersAlone(t *testing.T) {
	setupTestDB(t)
	const retiree = "standing-retire-scope-a"
	const bystander = "standing-retire-scope-b"
	retireeID, _, err := EnsureAgentForConv(retiree, "test")
	require.NoError(t, err)
	bystanderID, _, err := EnsureAgentForConv(bystander, "test")
	require.NoError(t, err)

	a := sampleOrder("scope-retiree")
	a.OwnerAgent, a.OwnerConv = retireeID, retiree
	_, err = InsertStandingOrder(a)
	require.NoError(t, err)

	b := sampleOrder("scope-bystander")
	b.OwnerAgent, b.OwnerConv = bystanderID, bystander
	otherID, err := InsertStandingOrder(b)
	require.NoError(t, err)

	out, err := RetireAgentAuthorizationByConv(retiree, "human", "test")
	require.NoError(t, err)
	assert.Equal(t, int64(1), out.StandingOrdersDisabled)

	got, err := GetStandingOrder(otherID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.True(t, got.Enabled, "a bystander's order is not collateral of someone else's retirement")
}

// Deleting a group must sweep the orders that targeted it, and their ledger
// rows with them. Leaving them behind would strand rows pointing at a group id
// that no longer exists — and a later group reusing that id would inherit
// somebody else's guidance.
func TestStandingOrder_DeleteGroupSweepsOrdersAndLedger(t *testing.T) {
	setupTestDB(t)
	gID, err := CreateAgentGroup("standing-sweep-group", "")
	require.NoError(t, err)

	o := sampleOrder("group-scoped")
	o.TargetKind = StandingTargetGroup
	o.GroupID = gID
	id, err := InsertStandingOrder(o)
	require.NoError(t, err)
	_, err = RecordStandingDelivery(&StandingDelivery{
		OrderID: id, OrderRevision: 1, TargetConv: "someone",
		Epoch: "e1", Outcome: StandingOutcomeDelivered,
		Transport: StandingTransportHookContext, Harness: DefaultHarness,
	})
	require.NoError(t, err)

	require.NoError(t, DeleteAgentGroup("standing-sweep-group"))

	got, err := GetStandingOrder(id)
	require.NoError(t, err)
	assert.Nil(t, got, "a group-targeted order does not outlive its group")

	deliveries, err := ListStandingDeliveries(id, 10)
	require.NoError(t, err)
	assert.Empty(t, deliveries, "the ledger rows go with the order they describe")
}

func TestStandingOrder_DeletePrimaryGroupPromotesReusableScope(t *testing.T) {
	setupTestDB(t)
	primaryID, err := CreateAgentGroup("standing-primary-group", "")
	require.NoError(t, err)
	secondaryID, err := CreateAgentGroup("standing-secondary-group", "")
	require.NoError(t, err)

	o := sampleOrder("reusable-group-order")
	o.GroupID = primaryID
	o.TargetRole = "reviewer"
	id, err := InsertStandingOrder(o)
	require.NoError(t, err)
	current, err := GetStandingOrder(id)
	require.NoError(t, err)
	current, err = SetStandingOrderGroupScope(
		id, secondaryID, current.RowVersion, true, ChangeBy{Operator: true})
	require.NoError(t, err)
	_, err = RecordStandingDelivery(&StandingDelivery{
		OrderID: id, OrderRevision: current.Revision, TargetConv: "someone",
		Epoch: "e1", Outcome: StandingOutcomeDelivered,
		Transport: StandingTransportHookContext, Harness: DefaultHarness,
	})
	require.NoError(t, err)

	require.NoError(t, DeleteAgentGroup("standing-primary-group"))

	got, err := GetStandingOrder(id)
	require.NoError(t, err)
	require.NotNil(t, got, "an order activated on another group remains reusable")
	assert.Equal(t, StandingTargetGroup, got.TargetKind)
	assert.Equal(t, secondaryID, got.GroupID)
	assert.Empty(t, got.TargetRole,
		"an additional whole-group activation becomes a whole-group primary target")
	assert.Empty(t, got.AdditionalGroupIDs,
		"the promoted activation is not also retained as an additional scope")
	assert.Equal(t, current.Revision, got.Revision,
		"target administration does not re-arm existing recipients")
	assert.Equal(t, current.RowVersion+1, got.RowVersion,
		"promotion invalidates stale dashboard writers")

	deliveries, err := ListStandingDeliveries(id, 10)
	require.NoError(t, err)
	assert.Len(t, deliveries, 1,
		"the delivery history remains attached to the surviving definition")
}

func TestStandingOrder_DeleteAdditionalGroupInvalidatesEditors(t *testing.T) {
	setupTestDB(t)
	primaryID, err := CreateAgentGroup("standing-keep-primary", "")
	require.NoError(t, err)
	additionalID, err := CreateAgentGroup("standing-delete-additional", "")
	require.NoError(t, err)

	o := sampleOrder("additional-group-removal")
	o.GroupID = primaryID
	id, err := InsertStandingOrder(o)
	require.NoError(t, err)
	current, err := GetStandingOrder(id)
	require.NoError(t, err)
	current, err = SetStandingOrderGroupScope(
		id, additionalID, current.RowVersion, true, ChangeBy{Operator: true})
	require.NoError(t, err)

	require.NoError(t, DeleteAgentGroup("standing-delete-additional"))

	got, err := GetStandingOrder(id)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, primaryID, got.GroupID)
	assert.Empty(t, got.AdditionalGroupIDs)
	assert.Equal(t, current.Revision, got.Revision,
		"removing recipients does not re-arm those who remain")
	assert.Equal(t, current.RowVersion+1, got.RowVersion,
		"the cascade removal invalidates stale Automations editors")
}

func TestStandingOrder_RetiringPrimaryGroupLeavesReusableOrderEnabled(t *testing.T) {
	setupTestDB(t)
	primaryID, err := CreateAgentGroup("standing-retire-primary", "")
	require.NoError(t, err)
	secondaryID, err := CreateAgentGroup("standing-retire-secondary", "")
	require.NoError(t, err)

	o := sampleOrder("reusable-retire-order")
	o.GroupID = primaryID
	id, err := InsertStandingOrder(o)
	require.NoError(t, err)
	current, err := GetStandingOrder(id)
	require.NoError(t, err)
	current, err = SetStandingOrderGroupScope(
		id, secondaryID, current.RowVersion, true, ChangeBy{Operator: true})
	require.NoError(t, err)

	disabled, err := DisableGroupTargetStandingOrdersForRetire(primaryID)
	require.NoError(t, err)
	assert.Zero(t, disabled,
		"retiring one group must not pause guidance still active for another")

	got, err := GetStandingOrder(id)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.True(t, got.Enabled)
	assert.Equal(t, current.RowVersion, got.RowVersion,
		"a skipped retirement does not create a spurious write conflict")
}

// Deleting an agent removes its agents row rather than marking it retired, so
// the owner join reads no retired_at at all. That must not pass for a live
// owner: an order whose owner is gone stays silent on the hook path, in
// explain, and in the hook declarations.
func TestStandingOrder_DeletedOwnerDoesNotFire(t *testing.T) {
	setupTestDB(t)
	const owner = "standing-deleted-owner"
	agentID, _, err := EnsureAgentForConv(owner, "test")
	require.NoError(t, err)

	o := sampleOrder("owned-by-deleted")
	o.OwnerAgent = agentID
	o.OwnerConv = owner
	o.TriggerEvent = StandingTriggerHookEvent
	o.TriggerSources = nil
	o.HookSelectors = []hookevents.Selector{{Harness: hookevents.HarnessClaude, Event: "PostCompact"}}
	id, err := InsertStandingOrder(o)
	require.NoError(t, err)

	live, err := ListEnabledStandingOrdersForEvent(StandingTriggerHookEvent, hookevents.HarnessClaude, "PostCompact")
	require.NoError(t, err)
	require.Len(t, live, 1, "a live owner's order fires")

	_, err = DeleteAgentByConvID(owner)
	require.NoError(t, err)
	gone, err := GetAgent(agentID)
	require.NoError(t, err)
	require.Nil(t, gone, "the delete removed the agents row")
	still, err := GetStandingOrder(id)
	require.NoError(t, err)
	require.NotNil(t, still, "the order row is still there")

	fires, err := ListEnabledStandingOrdersForEvent(StandingTriggerHookEvent, hookevents.HarnessClaude, "PostCompact")
	require.NoError(t, err)
	assert.Empty(t, fires, "an order whose owner was deleted must not fire")
	explain, err := ListStandingOrdersForExplain()
	require.NoError(t, err)
	assert.Empty(t, explain, "explain must not predict a delivery the hot path will never make")
	events, err := EnabledStandingOrderHookEvents(hookevents.HarnessClaude)
	require.NoError(t, err)
	assert.Empty(t, events, "a dead order must not add hook declarations")
}
