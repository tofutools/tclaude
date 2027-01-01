package db

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// saveCostSession seeds one sessions row with a recorded API cost,
// through the same write path production uses (SaveSession upsert +
// the statusline hook's UpdateSessionCost).
func saveCostSession(t *testing.T, id, status string, cost float64) {
	t.Helper()
	require.NoError(t, SaveSession(&SessionRow{
		ID:          id,
		TmuxSession: "tmux-" + id,
		ConvID:      "conv-" + id,
		Cwd:         "/tmp/" + id,
		Status:      status,
	}), "SaveSession %s", id)
	if cost > 0 {
		require.NoError(t, UpdateSessionCost(id, cost), "UpdateSessionCost %s", id)
	}
}

// dailyRowFor pulls one session's daily snapshot for a given day, or
// nil when absent.
func dailyRowFor(t *testing.T, rows []CostDailyRow, sessionID, day string) *CostDailyRow {
	t.Helper()
	for i := range rows {
		if rows[i].SessionID == sessionID && rows[i].Day == day {
			return &rows[i]
		}
	}
	return nil
}

// TestUpdateSessionCost_WritesDailySnapshot pins the statusline hook's
// sibling write: recording a session's cumulative cost also upserts
// today's session_cost_daily row — monotonic within the day (a stale,
// lower render never lowers it) and carrying the conv_id denormalised
// off the sessions row.
func TestUpdateSessionCost_WritesDailySnapshot(t *testing.T) {
	setupTestDB(t)
	today := time.Now().Format(costDayFormat)

	saveCostSession(t, "dcost-a", "idle", 1.00)
	require.NoError(t, UpdateSessionCost("dcost-a", 1.50), "second tick, higher cumulative")
	require.NoError(t, UpdateSessionCost("dcost-a", 1.25), "stale lower render must not lower the snapshot")

	rows, err := AllCostDailyRows()
	require.NoError(t, err, "AllCostDailyRows")
	row := dailyRowFor(t, rows, "dcost-a", today)
	require.NotNil(t, row, "today's daily row exists")
	assert.InDelta(t, 1.50, row.CostUSD, 1e-9, "daily snapshot keeps the day's maximum")
	assert.Equal(t, "conv-dcost-a", row.ConvID, "conv_id denormalised from the sessions row")
	assert.Equal(t, DefaultHarness, row.Harness, "default harness denormalised from the sessions row")
}

func TestMaxRealCostForConvIncludesRetiredSessionGeneration(t *testing.T) {
	setupTestDB(t)
	saveCostSession(t, "current", "idle", 1)
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO session_cost_daily
		(session_id, day, conv_id, cost_usd) VALUES ('retired', '2026-07-31', 'conv-current', 3)`)
	require.NoError(t, err)

	cost, err := MaxRealCostForConv("conv-current")
	require.NoError(t, err)
	assert.InDelta(t, 3, cost, 1e-12)
	empty, err := MaxRealCostForConv("missing")
	require.NoError(t, err)
	assert.Zero(t, empty)
}

// TestUpdateSessionCost_DenormalisesHarness pins the harness sibling of conv_id
// and model: the Costs tab can filter historical spend by harness even after
// the live sessions row has been deleted.
func TestUpdateSessionCost_DenormalisesHarness(t *testing.T) {
	setupTestDB(t)
	today := time.Now().Format(costDayFormat)

	require.NoError(t, SaveSession(&SessionRow{
		ID: "hc-a", TmuxSession: "tmux-hc-a", ConvID: "conv-hc-a", Cwd: "/tmp/hc-a", Status: "idle", Harness: "codex",
	}), "SaveSession")
	require.NoError(t, UpdateSessionCost("hc-a", 1.00), "UpdateSessionCost")
	require.NoError(t, DeleteSession("hc-a"), "DeleteSession")

	rows, err := AllCostDailyRows()
	require.NoError(t, err, "AllCostDailyRows")
	row := dailyRowFor(t, rows, "hc-a", today)
	require.NotNil(t, row, "daily row survives the sessions row's deletion")
	assert.Equal(t, "codex", row.Harness, "harness denormalised onto cost history")
}

// TestUpdateSessionCost_StampsUpdatedAt pins the daily row's
// last-activity clock: the first spend stamps updated_at; a stale,
// lower render (which never raises the day's max) must leave the stamp
// alone — an idle session whose statusline keeps ticking does not read
// as fresh activity; a higher cumulative figure (real new spend) does
// refresh it.
func TestUpdateSessionCost_StampsUpdatedAt(t *testing.T) {
	setupTestDB(t)
	today := time.Now().Format(costDayFormat)

	saveCostSession(t, "ts-a", "idle", 1.00)
	rows, err := AllCostDailyRows()
	require.NoError(t, err)
	row := dailyRowFor(t, rows, "ts-a", today)
	require.NotNil(t, row)
	first := row.UpdatedAtNS
	require.NotEmpty(t, first, "first spend stamps updated_at")

	require.NoError(t, UpdateSessionCost("ts-a", 0.50), "stale lower render")
	rows, err = AllCostDailyRows()
	require.NoError(t, err)
	assert.Equal(t, first, dailyRowFor(t, rows, "ts-a", today).UpdatedAtNS,
		"a render that does not raise the day's spend must not bump the stamp")

	require.NoError(t, UpdateSessionCost("ts-a", 2.00), "real new spend")
	rows, err = AllCostDailyRows()
	require.NoError(t, err)
	bumped := dailyRowFor(t, rows, "ts-a", today).UpdatedAtNS
	assert.GreaterOrEqual(t, bumped, first,
		"a higher cumulative figure refreshes the stamp")
}

// TestCostDaily_SurvivesSessionDeletion is the retired-agent
// guarantee: deleting the sessions row (session kill, agent delete)
// must leave the daily cost history — and its conv attribution —
// intact for the Costs tab.
func TestCostDaily_SurvivesSessionDeletion(t *testing.T) {
	setupTestDB(t)
	today := time.Now().Format(costDayFormat)

	saveCostSession(t, "dcost-gone", "exited", 2.25)
	require.NoError(t, DeleteSession("dcost-gone"), "DeleteSession")

	rows, err := AllCostDailyRows()
	require.NoError(t, err, "AllCostDailyRows")
	row := dailyRowFor(t, rows, "dcost-gone", today)
	require.NotNil(t, row, "daily row survives the sessions row's deletion")
	assert.InDelta(t, 2.25, row.CostUSD, 1e-9, "cost preserved")
	assert.Equal(t, "conv-dcost-gone", row.ConvID, "conv attribution preserved")
}

// TestUpdateSessionCost_UnknownSessionWritesNothing pins the
// INSERT…SELECT guard: a cost write keyed to a session id with no
// sessions row (a stale hook, a pruned session) must not mint an
// orphan, attributionless daily row.
func TestUpdateSessionCost_UnknownSessionWritesNothing(t *testing.T) {
	setupTestDB(t)

	require.NoError(t, UpdateSessionCost("ghost", 1.23), "UpdateSessionCost on unknown session")

	rows, err := AllCostDailyRows()
	require.NoError(t, err, "AllCostDailyRows")
	assert.Empty(t, rows, "no daily row for a session that doesn't exist")
}

// TestUpdateSessionVirtualCost_WritesVirtualColumnOnly is the WHAT-IF
// sibling of TestUpdateSessionCost_WritesDailySnapshot: a subscription
// session's virtual cost lands on virtual_cost_usd (monotonic within the
// day, conv_id denormalised) and leaves the real cost_usd at 0, so the two
// figures never conflate.
func TestUpdateSessionVirtualCost_WritesVirtualColumnOnly(t *testing.T) {
	setupTestDB(t)
	today := time.Now().Format(costDayFormat)

	require.NoError(t, SaveSession(&SessionRow{
		ID: "vc-a", TmuxSession: "tmux-vc-a", ConvID: "conv-vc-a", Cwd: "/tmp/vc-a", Status: "idle",
	}), "SaveSession")
	require.NoError(t, UpdateSessionVirtualCost("vc-a", 1.00), "first virtual tick")
	require.NoError(t, UpdateSessionVirtualCost("vc-a", 1.50), "higher cumulative")
	require.NoError(t, UpdateSessionVirtualCost("vc-a", 1.25), "stale lower render must not lower the snapshot")

	rows, err := AllCostDailyRows()
	require.NoError(t, err, "AllCostDailyRows")
	row := dailyRowFor(t, rows, "vc-a", today)
	require.NotNil(t, row, "today's daily row exists")
	assert.InDelta(t, 1.50, row.VirtualCostUSD, 1e-9, "daily snapshot keeps the day's maximum virtual cost")
	assert.Zero(t, row.CostUSD, "real cost_usd stays 0 for a subscription session")
	assert.Equal(t, "conv-vc-a", row.ConvID, "conv_id denormalised from the sessions row")
	assert.Equal(t, DefaultHarness, row.Harness, "default harness denormalised from the sessions row")

	// And the real-cost surfaces ignore it: a subscription account still
	// reads as having no real spend.
	has, err := HasAnyRealCost()
	require.NoError(t, err, "HasAnyRealCost")
	assert.False(t, has, "virtual-only spend is not real cost")
	total, err := SumCostSinceDay(today)
	require.NoError(t, err, "SumCostSinceDay")
	assert.Zero(t, total, "month-to-date real spend ignores virtual cost")
}

func TestUpdateSessionVirtualCost_DenormalisesHarness(t *testing.T) {
	setupTestDB(t)
	today := time.Now().Format(costDayFormat)

	require.NoError(t, SaveSession(&SessionRow{
		ID: "vhc-a", TmuxSession: "tmux-vhc-a", ConvID: "conv-vhc-a", Cwd: "/tmp/vhc-a", Status: "idle", Harness: "codex",
	}), "SaveSession")
	require.NoError(t, UpdateSessionVirtualCost("vhc-a", 1.00), "UpdateSessionVirtualCost")
	require.NoError(t, DeleteSession("vhc-a"), "DeleteSession")

	rows, err := AllCostDailyRows()
	require.NoError(t, err, "AllCostDailyRows")
	row := dailyRowFor(t, rows, "vhc-a", today)
	require.NotNil(t, row, "daily row survives the sessions row's deletion")
	assert.Equal(t, "codex", row.Harness, "harness denormalised onto virtual cost history")
}

func TestUpdateSessionVirtualCostForGenerationGuardsReplacement(t *testing.T) {
	setupTestDB(t)
	createdAt := time.Now().UTC()
	require.NoError(t, SaveSession(&SessionRow{
		ID: "vc-generation", TmuxSession: "tmux-vc-generation", ConvID: "conv-vc-generation",
		Cwd: "/tmp/vc-generation", Status: "idle", Harness: "copilot", CreatedAt: createdAt,
	}), "SaveSession")

	saved, err := UpdateSessionVirtualCostForGeneration(
		"vc-generation", "conv-vc-generation", createdAt, 0.43)
	require.NoError(t, err)
	assert.True(t, saved)

	saved, err = UpdateSessionVirtualCostForGeneration(
		"vc-generation", "conv-replaced", createdAt, 0.99)
	require.NoError(t, err)
	assert.False(t, saved, "a stale generation must not write the virtual cost")

	snapshot, err := GetContextSnapshot("vc-generation")
	require.NoError(t, err)
	assert.InDelta(t, 0.43, snapshot.VirtualCostUSD, 1e-12)
	assert.Zero(t, snapshot.CostUSD, "virtual cost must not populate real cost_usd")
}

func TestReplaceSessionVirtualCostHistoryRedistributesAndClearsProjection(t *testing.T) {
	setupTestDB(t)
	today := time.Now().Format(costDayFormat)
	require.NoError(t, SaveSession(&SessionRow{
		ID: "vc-replace", TmuxSession: "tmux-vc-replace", ConvID: "conv-vc-replace",
		Cwd: "/tmp/vc-replace", Status: "idle", Harness: "opencode",
	}))
	yesterday := time.Now().AddDate(0, 0, -1).Format(costDayFormat)
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO session_cost_daily
		(session_id, day, conv_id, virtual_cost_usd, updated_at, harness)
		VALUES (?, ?, ?, ?, ?, ?)`,
		"vc-replace", yesterday, "conv-vc-replace", 4,
		dbTime(time.Now().AddDate(0, 0, -1)), "opencode")
	require.NoError(t, err)

	require.NoError(t, ReplaceSessionVirtualCostHistory("vc-replace", 1, []VirtualCostDailySnapshot{
		{Day: yesterday, CostUSD: 0.5, UpdatedAt: time.Now().AddDate(0, 0, -1), Model: "openai/gpt-old"},
		{Day: today, CostUSD: 1, UpdatedAt: time.Now(), Model: "openai/gpt-new"},
	}))
	snap, err := GetContextSnapshot("vc-replace")
	require.NoError(t, err)
	assert.InDelta(t, 1, snap.VirtualCostUSD, 1e-12)
	rows, err := AllCostDailyRows()
	require.NoError(t, err)
	yesterdayRow := dailyRowFor(t, rows, "vc-replace", yesterday)
	todayRow := dailyRowFor(t, rows, "vc-replace", today)
	assert.InDelta(t, 0.5, yesterdayRow.VirtualCostUSD, 1e-12)
	assert.Equal(t, "openai/gpt-old", yesterdayRow.Model,
		"rebuilding history retains the model active on the historical day")
	assert.InDelta(t, 1, todayRow.VirtualCostUSD, 1e-12,
		"the replayed timestamped history redistributes the correction exactly")
	assert.Equal(t, "openai/gpt-new", todayRow.Model)

	require.NoError(t, ReplaceSessionVirtualCostHistory("vc-replace", 0, nil))
	snap, err = GetContextSnapshot("vc-replace")
	require.NoError(t, err)
	assert.Zero(t, snap.VirtualCostUSD)
	rows, err = AllCostDailyRows()
	require.NoError(t, err)
	assert.Zero(t, dailyRowFor(t, rows, "vc-replace", yesterday).VirtualCostUSD,
		"real-cost discovery clears historical virtual prefixes too")
	assert.Zero(t, dailyRowFor(t, rows, "vc-replace", today).VirtualCostUSD,
		"missing pricing or real-cost discovery clears today's stale estimate")
}

func TestReplaceSessionVirtualCostHistoryPreservesRowsAfterSessionDeletion(t *testing.T) {
	setupTestDB(t)
	today := time.Now().Format(costDayFormat)
	require.NoError(t, SaveSession(&SessionRow{
		ID: "vc-retired", TmuxSession: "tmux-vc-retired", ConvID: "conv-vc-retired",
		Cwd: "/tmp/vc-retired", Status: "idle", Harness: "opencode",
	}))
	require.NoError(t, UpdateSessionVirtualCost("vc-retired", 4))
	require.NoError(t, DeleteSession("vc-retired"))

	require.NoError(t, ReplaceSessionVirtualCostHistory("vc-retired", 1, []VirtualCostDailySnapshot{{
		Day: today, CostUSD: 1, UpdatedAt: time.Now(), Model: "openai/gpt-new",
	}}))
	rows, err := AllCostDailyRows()
	require.NoError(t, err)
	assert.InDelta(t, 4, dailyRowFor(t, rows, "vc-retired", today).VirtualCostUSD, 1e-12,
		"a teardown race cannot erase denormalised retired-session history")
}

func TestReplaceSessionVirtualCostHistoryFollowsConversationAcrossResume(t *testing.T) {
	setupTestDB(t)
	yesterdayAt := time.Now().AddDate(0, 0, -1)
	yesterday := yesterdayAt.Format(costDayFormat)
	todayAt := time.Now()
	today := todayAt.Format(costDayFormat)
	const convID = "conv-vc-resume"
	require.NoError(t, SaveSession(&SessionRow{
		ID: "vc-spawn", TmuxSession: "tmux-vc-spawn", ConvID: convID,
		Cwd: "/tmp/vc-resume", Status: "idle", Harness: "opencode",
	}))
	require.NoError(t, ReplaceSessionVirtualCostHistory("vc-spawn", 3, []VirtualCostDailySnapshot{
		{Day: yesterday, CostUSD: 1, UpdatedAt: yesterdayAt, Model: "openai/gpt-a"},
		{Day: today, CostUSD: 3, UpdatedAt: todayAt, Model: "openai/gpt-a"},
	}))
	require.NoError(t, DeleteSession("vc-spawn"))
	require.NoError(t, SaveSession(&SessionRow{
		ID: "vc-resume", TmuxSession: "tmux-vc-resume", ConvID: convID,
		Cwd: "/tmp/vc-resume", Status: "idle", Harness: "opencode",
	}))
	require.NoError(t, ReplaceSessionVirtualCostHistory("vc-resume", 2, []VirtualCostDailySnapshot{
		{Day: yesterday, CostUSD: 1, UpdatedAt: yesterdayAt, Model: "openai/gpt-a"},
		{Day: today, CostUSD: 2, UpdatedAt: todayAt, Model: "openai/gpt-a"},
	}))

	rows, err := AllCostDailyRows()
	require.NoError(t, err)
	assert.Zero(t, dailyRowFor(t, rows, "vc-spawn", yesterday).VirtualCostUSD,
		"authoritative resume correction clears the prior local session row")
	assert.InDelta(t, 1, dailyRowFor(t, rows, "vc-resume", yesterday).VirtualCostUSD, 1e-12)
	assert.Zero(t, dailyRowFor(t, rows, "vc-spawn", today).VirtualCostUSD)
	assert.InDelta(t, 2, dailyRowFor(t, rows, "vc-resume", today).VirtualCostUSD, 1e-12)
	deltas := MixedCostDeltas(rows)
	var total float64
	for _, delta := range deltas {
		if delta.ConvID == convID {
			total += delta.USD
		}
	}
	assert.InDelta(t, 2, total, 1e-12,
		"zeroed multi-day spawn rows do not reset or duplicate the resumed prefix")
}

func TestUpdateSessionCostClearsConversationVirtualHistory(t *testing.T) {
	setupTestDB(t)
	today := time.Now().Format(costDayFormat)
	const convID = "conv-real-resume"
	require.NoError(t, SaveSession(&SessionRow{
		ID: "real-spawn", TmuxSession: "tmux-real-spawn", ConvID: convID,
		Cwd: "/tmp/real-resume", Status: "idle", Harness: "opencode",
	}))
	require.NoError(t, UpdateSessionVirtualCost("real-spawn", 4))
	require.NoError(t, DeleteSession("real-spawn"))
	require.NoError(t, SaveSession(&SessionRow{
		ID: "real-resume", TmuxSession: "tmux-real-resume", ConvID: convID,
		Cwd: "/tmp/real-resume", Status: "idle", Harness: "opencode",
	}))
	require.NoError(t, UpdateSessionCost("real-resume", 5))

	rows, err := AllCostDailyRows()
	require.NoError(t, err)
	assert.Zero(t, dailyRowFor(t, rows, "real-spawn", today).VirtualCostUSD)
	assert.InDelta(t, 5, dailyRowFor(t, rows, "real-resume", today).CostUSD, 1e-12,
		"real spend replaces prior conversation WHAT-IF history")
}

// TestUpdateSessionCost_PrefersPersistedAgentID pins JOH-288: the daily
// snapshot's agent_id is taken from the session's PERSISTED agent_id column
// first, falling back to the live agent_conversations lookup only when that
// column is empty. A /clear or clone can move the conv's actor mapping out from
// under the live lookup while the persisted column still names the owning actor
// — the snapshot must keep that attribution rather than blanking it.
func TestUpdateSessionCost_PrefersPersistedAgentID(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err, "open db")

	// A session whose conv has NO agent_conversations mapping (the live lookup
	// yields ''), but whose persisted agent_id names the owning actor.
	require.NoError(t, SaveSession(&SessionRow{
		ID: "j288", TmuxSession: "tmux-j288", ConvID: "conv-j288", Cwd: "/tmp/j288", Status: "idle",
	}), "SaveSession")
	_, err = d.Exec(`UPDATE sessions SET agent_id = 'agt_persisted' WHERE id = 'j288'`)
	require.NoError(t, err, "stamp persisted agent_id")

	require.NoError(t, UpdateSessionCost("j288", 1.00), "UpdateSessionCost")

	var agentID string
	require.NoError(t, d.QueryRow(
		`SELECT agent_id FROM session_cost_daily WHERE session_id = 'j288'`).Scan(&agentID),
		"read daily agent_id")
	assert.Equal(t, "agt_persisted", agentID,
		"daily snapshot prefers the session's persisted agent_id over the empty conv lookup")
}

// TestUpdateSessionCost_FallsBackToConvLookupForAgentID is the other half of
// JOH-288: when the session carries no persisted agent_id, the snapshot still
// derives it from agent_conversations, preserving the pre-fix behaviour.
func TestUpdateSessionCost_FallsBackToConvLookupForAgentID(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err, "open db")

	// Map the conv to an actor, then blank the session's persisted column so the
	// only path to a non-empty agent_id is the agent_conversations fallback.
	agentID, _, err := EnsureAgentForConv("conv-j288b", "test")
	require.NoError(t, err, "EnsureAgentForConv")
	require.NoError(t, SaveSession(&SessionRow{
		ID: "j288b", TmuxSession: "tmux-j288b", ConvID: "conv-j288b", Cwd: "/tmp/j288b", Status: "idle",
	}), "SaveSession")
	_, err = d.Exec(`UPDATE sessions SET agent_id = '' WHERE id = 'j288b'`)
	require.NoError(t, err, "blank persisted agent_id")

	require.NoError(t, UpdateSessionCost("j288b", 1.00), "UpdateSessionCost")

	var got string
	require.NoError(t, d.QueryRow(
		`SELECT agent_id FROM session_cost_daily WHERE session_id = 'j288b'`).Scan(&got),
		"read daily agent_id")
	assert.Equal(t, agentID, got,
		"falls back to the agent_conversations lookup when the persisted column is empty")
}

// TestUpdateSessionVirtualCost_UnknownSessionWritesNothing mirrors the
// real-cost INSERT…SELECT guard: a virtual cost write keyed to a session id
// with no sessions row must not mint an orphan daily row.
func TestUpdateSessionVirtualCost_UnknownSessionWritesNothing(t *testing.T) {
	setupTestDB(t)
	require.NoError(t, UpdateSessionVirtualCost("ghost", 1.23), "UpdateSessionVirtualCost on unknown session")
	rows, err := AllCostDailyRows()
	require.NoError(t, err, "AllCostDailyRows")
	assert.Empty(t, rows, "no daily row for a session that doesn't exist")
}

// TestHasAnyRealCost pins the Costs-tab auto-hide signal: an empty DB and a
// virtual-only (subscription) account both read false; any real pay-per-token
// spend flips it true.
func TestHasAnyRealCost(t *testing.T) {
	setupTestDB(t)

	has, err := HasAnyRealCost()
	require.NoError(t, err, "HasAnyRealCost on empty DB")
	assert.False(t, has, "fresh DB has no real cost")

	// A subscription session records only virtual cost → still no real cost.
	require.NoError(t, SaveSession(&SessionRow{
		ID: "sub-1", TmuxSession: "tmux-sub-1", ConvID: "conv-sub-1", Cwd: "/tmp/sub-1", Status: "idle",
	}), "SaveSession sub")
	require.NoError(t, UpdateSessionVirtualCost("sub-1", 5.00), "virtual spend")
	has, err = HasAnyRealCost()
	require.NoError(t, err)
	assert.False(t, has, "virtual-only account reads as no real cost")

	// A pay-per-token session records real cost → flips true.
	saveCostSession(t, "ppt-1", "idle", 0.01)
	has, err = HasAnyRealCost()
	require.NoError(t, err)
	assert.True(t, has, "any real pay-per-token spend flips the signal true")
}

// TestSumCostSinceDay pins the DB-side windowed aggregate (the top
// bar's month-to-date read) to the SAME fixture and totals as agentd's
// TestCostDeltasFromRows — the SQL closed form (windowed peak minus
// prior high-water, clamped at zero) and the Go day-by-day delta walk
// must agree, or the top-bar headline drifts from the Costs tab. The
// aggregate groups PER CONVERSATION, so a conv resumed under a new
// session id is not double-counted.
func TestSumCostSinceDay(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err, "open db")
	for _, r := range []CostDailyRow{
		// conv-1: grows under session a1, resumed the NEXT day under a new
		// session whose cumulative carries forward (includes the 2.50).
		{SessionID: "sess-a1", Day: "2026-06-01", ConvID: "conv-1", CostUSD: 1.00},
		{SessionID: "sess-a1", Day: "2026-06-02", ConvID: "conv-1", CostUSD: 1.00}, // ticked, spent nothing
		{SessionID: "sess-a1", Day: "2026-06-03", ConvID: "conv-1", CostUSD: 2.50},
		{SessionID: "sess-a2", Day: "2026-06-04", ConvID: "conv-1", CostUSD: 4.00}, // resume — cumulative continues
		// conv-2: resumed twice the SAME day under a new session.
		{SessionID: "sess-b1", Day: "2026-06-03", ConvID: "conv-2", CostUSD: 2.00},
		{SessionID: "sess-b2", Day: "2026-06-03", ConvID: "conv-2", CostUSD: 5.00},
		// conv-3: dips, then recovers past the max.
		{SessionID: "sess-c1", Day: "2026-06-01", ConvID: "conv-3", CostUSD: 3.00},
		{SessionID: "sess-c1", Day: "2026-06-02", ConvID: "conv-3", CostUSD: 1.00}, // dip — never negative
		{SessionID: "sess-c1", Day: "2026-06-03", ConvID: "conv-3", CostUSD: 3.50}, // only the rise above 3.00 counts
	} {
		_, err := d.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd)
			VALUES (?, ?, ?, ?)`, r.SessionID, r.Day, r.ConvID, r.CostUSD)
		require.NoError(t, err, "seed %s/%s", r.SessionID, r.Day)
	}

	total, err := SumCostSinceDay("2026-06-01")
	require.NoError(t, err)
	assert.InDelta(t, 12.50, total, 1e-9, "whole history — matches sumCostDeltas unbounded")

	total, err = SumCostSinceDay("2026-06-03")
	require.NoError(t, err)
	assert.InDelta(t, 8.50, total, 1e-9,
		"windowed: conv-1 rises 1.50+1.50, conv-2's same-day resume counts 5.00 once, conv-3 clamps to 0.50")

	total, err = SumCostSinceDay("2026-06-04")
	require.NoError(t, err)
	assert.InDelta(t, 1.50, total, 1e-9,
		"conv-1's resume day counts only its rise over the prior high-water (4.00 - 2.50)")

	total, err = SumCostSinceDay("2026-06-05")
	require.NoError(t, err)
	assert.Zero(t, total, "no snapshots in window sums to 0")
}

// TestSumCostSinceDay_SessionResetAcrossExit pins the cross-month bug fix
// on the top-bar surface, to the SAME fixture and totals as agentd's
// TestCostDeltasFromRows_SessionResetAcrossExit — a conversation whose
// spawn session peaked at 8.42 one day, exited, then resumed the next day
// under a new session whose per-session counter started fresh at 2.28.
// Both independent counters must sum; a window opening on the resume day
// must still see the 2.28 rather than clamping it to the prior 8.42 peak
// (which had the agent vanishing from the current month while still
// showing in the previous).
func TestSumCostSinceDay_SessionResetAcrossExit(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err, "open db")
	for _, r := range []CostDailyRow{
		{SessionID: "spwn-x", Day: "2026-06-30", ConvID: "conv-r", CostUSD: 8.42},
		{SessionID: "conv-r", Day: "2026-07-01", ConvID: "conv-r", CostUSD: 2.28},
	} {
		_, err := d.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd)
			VALUES (?, ?, ?, ?)`, r.SessionID, r.Day, r.ConvID, r.CostUSD)
		require.NoError(t, err, "seed %s/%s", r.SessionID, r.Day)
	}

	total, err := SumCostSinceDay("2026-06-30")
	require.NoError(t, err)
	assert.InDelta(t, 10.70, total, 1e-9, "both independent per-session counters sum (8.42 + 2.28)")

	total, err = SumCostSinceDay("2026-07-01")
	require.NoError(t, err)
	assert.InDelta(t, 2.28, total, 1e-9,
		"a window opening on the resume day sees the resumed session's spend, not 0")
}

// TestSumCostSinceDay_ReinstateSameDayNoDoubleCount is the reinstate
// double-count regression, driven end-to-end through AllCostDailyRows' SQL
// ordering (not a hand-ordered slice) so it fails if the chronological
// tie-break is dropped. It reproduces the observed reinstate shape: an agent
// spawned under spwn-1692c2 spends up to 42.39, is reinstated the SAME day
// under a session whose id equals the conv id (43.27, a carry-forward that
// includes the 42.39). The resumed session's id sorts BEFORE the spwn- id
// lexically but AFTER it by updated_at; ordering by session_id would walk the
// resume first and read the earlier, lower original as a below-peak drop,
// resetting the baseline and counting 42.39 + 43.27 = 85.66 — the ~$95 the
// human saw for a conv that opened at $43. Chronological order telescopes it
// to the true 43.27.
func TestSumCostSinceDay_ReinstateSameDayNoDoubleCount(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err, "open db")
	for _, r := range []CostDailyRow{
		{SessionID: "spwn-1692c2", Day: "2026-07-02", ConvID: "conv-ws", CostUSD: 42.39,
			UpdatedAtNS: costStampNS(t, "2026-07-02T12:45:09+02:00")}, // original spawn, earlier
		{SessionID: "conv-ws", Day: "2026-07-02", ConvID: "conv-ws", CostUSD: 43.27,
			UpdatedAtNS: costStampNS(t, "2026-07-02T15:23:11+02:00")}, // reinstated, carry-forward, later
	} {
		_, err := d.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd, updated_at)
			VALUES (?, ?, ?, ?, ?)`, r.SessionID, r.Day, r.ConvID, r.CostUSD, r.UpdatedAtNS)
		require.NoError(t, err, "seed %s", r.SessionID)
	}

	total, err := SumCostSinceDay("2026-07-02")
	require.NoError(t, err)
	assert.InDelta(t, 43.27, total, 1e-9,
		"a same-day carry-forward reinstate telescopes to the resumed cumulative (43.27), not 42.39 + 43.27")
}

// TestCostDeltas pins the canonical delta walk both cost surfaces share
// (the Costs tab via agentd's costDeltasFromRows, the top bar via
// SumCostSinceDay): a carry-forward resume telescopes to the rise, a
// same-session dip-and-recover never goes negative, and a resume under a
// new session whose counter drops below the conversation's peak restarts
// the baseline so its spend is counted rather than swallowed.
func TestCostDeltas(t *testing.T) {
	rows := []CostDailyRow{
		// conv-1: grows, then a carry-forward resume under a new session
		// (higher cumulative) — counts only the rise.
		{SessionID: "s-a1", Day: "2026-06-01", ConvID: "conv-1", CostUSD: 1.00},
		{SessionID: "s-a1", Day: "2026-06-02", ConvID: "conv-1", CostUSD: 2.50},
		{SessionID: "s-a2", Day: "2026-06-03", ConvID: "conv-1", CostUSD: 4.00}, // carry-forward
		// conv-2: same session dips (stale render) then recovers — no reset,
		// only the rise above the running peak counts.
		{SessionID: "s-b1", Day: "2026-06-01", ConvID: "conv-2", CostUSD: 3.00},
		{SessionID: "s-b1", Day: "2026-06-02", ConvID: "conv-2", CostUSD: 1.00}, // dip within a session
		{SessionID: "s-b1", Day: "2026-06-03", ConvID: "conv-2", CostUSD: 3.50},
		// conv-3: resume-after-exit under a new session with a FRESH lower
		// counter — the baseline resets, so both counters are counted.
		{SessionID: "spwn-c", Day: "2026-06-30", ConvID: "conv-3", CostUSD: 8.42},
		{SessionID: "conv-3", Day: "2026-07-01", ConvID: "conv-3", CostUSD: 2.28},
	}

	byDayConv := map[string]float64{}
	for _, d := range CostDeltas(rows, false) {
		byDayConv[d.Day+"/"+d.ConvID] += d.USD
	}
	assert.InDelta(t, 1.00, byDayConv["2026-06-01/conv-1"], 1e-9, "first day carries the cumulative")
	assert.InDelta(t, 1.50, byDayConv["2026-06-02/conv-1"], 1e-9, "growth within a session")
	assert.InDelta(t, 1.50, byDayConv["2026-06-03/conv-1"], 1e-9, "carry-forward counts only the rise (4.00-2.50)")
	assert.InDelta(t, 3.00, byDayConv["2026-06-01/conv-2"], 1e-9)
	assert.NotContains(t, byDayConv, "2026-06-02/conv-2", "the same-session dip produces no delta")
	assert.InDelta(t, 0.50, byDayConv["2026-06-03/conv-2"], 1e-9, "only the rise above the running peak")
	assert.InDelta(t, 8.42, byDayConv["2026-06-30/conv-3"], 1e-9, "first session's peak")
	assert.InDelta(t, 2.28, byDayConv["2026-07-01/conv-3"], 1e-9,
		"resumed session's fresh counter is counted, not clamped to 8.42")
}

// TestCostDeltas_WhatIf pins the column switch: whatif reads
// virtual_cost_usd and the real walk sees nothing on the same
// subscription rows, and the session-reset logic applies to the virtual
// column identically.
func TestCostDeltas_WhatIf(t *testing.T) {
	rows := []CostDailyRow{
		{SessionID: "spwn-v", Day: "2026-06-30", ConvID: "conv-v", VirtualCostUSD: 6.00},
		{SessionID: "conv-v", Day: "2026-07-01", ConvID: "conv-v", VirtualCostUSD: 1.50}, // fresh counter
	}
	var whatif float64
	for _, d := range CostDeltas(rows, true) {
		whatif += d.USD
	}
	assert.InDelta(t, 7.50, whatif, 1e-9, "virtual counters reset the same way (6.00 + 1.50)")
	assert.Empty(t, CostDeltas(rows, false), "real walk sees nothing — these are subscription rows")
}

func TestMixedCostDeltasPrefersRealPerRowAndIncludesVirtualPeers(t *testing.T) {
	rows := []CostDailyRow{
		{SessionID: "real", Day: "2026-07-24", ConvID: "conv-real", CostUSD: 2, VirtualCostUSD: 99, Harness: "claude"},
		{SessionID: "virtual", Day: "2026-07-24", ConvID: "conv-virtual", VirtualCostUSD: 3, Harness: "opencode"},
	}
	deltas := MixedCostDeltas(rows)
	require.Len(t, deltas, 2)
	got := map[string]CostDelta{}
	for _, delta := range deltas {
		got[delta.SessionID] = delta
	}
	assert.InDelta(t, 2, got["real"].USD, 1e-12, "real wins instead of double-counting the virtual column")
	assert.Equal(t, "real", got["real"].Kind)
	assert.InDelta(t, 3, got["virtual"].USD, 1e-12)
	assert.Equal(t, "what_if", got["virtual"].Kind)
}

func TestMixedCostDeltasPreservesBaselineWhenKindChangesWithinSession(t *testing.T) {
	rows := []CostDailyRow{
		{SessionID: "flip", Day: "2026-07-23", ConvID: "conv-flip", VirtualCostUSD: 5},
		{SessionID: "flip", Day: "2026-07-24", ConvID: "conv-flip", CostUSD: 6, VirtualCostUSD: 5},
	}
	deltas := MixedCostDeltas(rows)
	require.Len(t, deltas, 2)
	assert.InDelta(t, 5, deltas[0].USD, 1e-12)
	assert.Equal(t, "what_if", deltas[0].Kind)
	assert.InDelta(t, 1, deltas[1].USD, 1e-12,
		"a real cumulative total continues from the same session baseline")
	assert.Equal(t, "real", deltas[1].Kind)
}

// TestSumCostSinceDay_EmptyDB pins the zero state: no rows at all must
// read back 0, not a NULL scan failure — this is every
// subscription-only install on the 2s snapshot tick.
func TestSumCostSinceDay_EmptyDB(t *testing.T) {
	setupTestDB(t)
	total, err := SumCostSinceDay("2026-06-01")
	require.NoError(t, err)
	assert.Zero(t, total)
}

// TestAllCostDailyRows_OrderAndEmpty pins the (conv-key, day, updated_at,
// session_id) ordering the delta aggregation depends on — all of a
// conversation's sessions grouped together so the per-day delta walk can carry
// one high-water baseline across a resume, and CHRONOLOGICALLY (by last-spend
// time) within a (conv, day) so a same-day resume is never processed before
// the session it continues — and the clean empty state (a subscription-only
// install has no daily rows at all).
func TestAllCostDailyRows_OrderAndEmpty(t *testing.T) {
	setupTestDB(t)

	rows, err := AllCostDailyRows()
	require.NoError(t, err, "AllCostDailyRows on empty DB")
	assert.Empty(t, rows, "no rows on a fresh DB")

	// Seed out of order: one conversation (c1) spread across two sessions
	// and two days, plus a second conversation (c2). Direct SQL — only the
	// day key matters, and UpdateSessionCost can only ever write "today".
	d, err := Open()
	require.NoError(t, err, "open db")
	for _, r := range []CostDailyRow{
		{SessionID: "s2", Day: "2026-06-02", ConvID: "c2", CostUSD: 1},
		{SessionID: "s1", Day: "2026-06-03", ConvID: "c1", CostUSD: 3}, // c1, later day
		{SessionID: "s3", Day: "2026-06-01", ConvID: "c1", CostUSD: 2}, // c1, earlier day, DIFFERENT session
	} {
		_, err := d.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd)
			VALUES (?, ?, ?, ?)`, r.SessionID, r.Day, r.ConvID, r.CostUSD)
		require.NoError(t, err, "seed %s/%s", r.SessionID, r.Day)
	}

	rows, err = AllCostDailyRows()
	require.NoError(t, err, "AllCostDailyRows")
	require.Len(t, rows, 3)
	assert.Equal(t, []string{"c1", "c1", "c2"}, []string{rows[0].ConvID, rows[1].ConvID, rows[2].ConvID},
		"a conversation's rows group together regardless of session id")
	assert.Equal(t, []string{"2026-06-01", "2026-06-03", "2026-06-02"}, []string{rows[0].Day, rows[1].Day, rows[2].Day},
		"day ascending within a conversation")
	assert.Equal(t, []string{"s3", "s1", "s2"}, []string{rows[0].SessionID, rows[1].SessionID, rows[2].SessionID},
		"c1's two sessions stay adjacent, ordered by day not session id")
}

// TestAllCostDailyRows_ChronologicalTieBreak pins the reinstate fix: two
// sessions of the SAME conversation on the SAME day must come back ordered by
// updated_at (last-spend time), NOT lexical session_id. The reinstated
// session's id equals the conv id ("conv-re…"), which sorts BEFORE the
// original "spwn-…" lexically but AFTER it in time; without the updated_at
// tie-break the walk would see the resume (higher cumulative) first and
// double-count the original as a below-peak drop.
func TestAllCostDailyRows_ChronologicalTieBreak(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err, "open db")

	// Same conv, same day; the resume (conv-id-named) session sorts first by
	// session_id but has the LATER updated_at, so chronological order must put
	// the original spwn- session first.
	for _, r := range []CostDailyRow{
		{SessionID: "conv-re", Day: "2026-07-02", ConvID: "conv-re", CostUSD: 43.27,
			UpdatedAtNS: costStampNS(t, "2026-07-02T15:23:11+02:00")}, // resume, later
		{SessionID: "spwn-1692c2", Day: "2026-07-02", ConvID: "conv-re", CostUSD: 42.39,
			UpdatedAtNS: costStampNS(t, "2026-07-02T12:45:09+02:00")}, // original, earlier
	} {
		_, err := d.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd, updated_at)
			VALUES (?, ?, ?, ?, ?)`, r.SessionID, r.Day, r.ConvID, r.CostUSD, r.UpdatedAtNS)
		require.NoError(t, err, "seed %s", r.SessionID)
	}

	rows, err := AllCostDailyRows()
	require.NoError(t, err, "AllCostDailyRows")
	require.Len(t, rows, 2)
	assert.Equal(t, []string{"spwn-1692c2", "conv-re"}, []string{rows[0].SessionID, rows[1].SessionID},
		"same conv+day rows order by updated_at (chronological), earliest first — not lexical session_id")
}

// A re-classified conversation moves its whole history between the real and
// WHAT-IF columns rather than counting it in both.
func TestReplaceSessionCostHistoryForGenerationReclassifies(t *testing.T) {
	setupTestDB(t)
	now := time.Now()
	today := now.Format(costDayFormat)
	require.NoError(t, SaveSession(&SessionRow{
		ID: "gc-1", TmuxSession: "tmux-gc-1", ConvID: "conv-gc",
		Cwd: "/tmp/gc", Status: "idle", Harness: "gemini",
	}))
	sess, err := LoadSession("gc-1")
	require.NoError(t, err)
	snaps := []VirtualCostDailySnapshot{{Day: today, CostUSD: 2, UpdatedAt: now, Model: "gemini-3.5-flash"}}

	updated, err := ReplaceSessionCostHistoryForGeneration("gc-1", "conv-gc", sess.CreatedAt, 2, snaps, true)
	require.NoError(t, err)
	require.True(t, updated)
	updated, err = ReplaceSessionCostHistoryForGeneration("gc-1", "conv-gc", sess.CreatedAt, 2, snaps, false)
	require.NoError(t, err)
	require.True(t, updated)

	rows, err := AllCostDailyRows()
	require.NoError(t, err)
	row := dailyRowFor(t, rows, "gc-1", today)
	assert.InDelta(t, 2, row.CostUSD, 1e-12)
	assert.Zero(t, row.VirtualCostUSD)

	updated, err = ReplaceSessionCostHistoryForGeneration("gc-1", "conv-gc", sess.CreatedAt, 2, snaps, true)
	require.NoError(t, err)
	require.True(t, updated)
	rows, err = AllCostDailyRows()
	require.NoError(t, err)
	row = dailyRowFor(t, rows, "gc-1", today)
	assert.Zero(t, row.CostUSD)
	assert.InDelta(t, 2, row.VirtualCostUSD, 1e-12)
}

// A resumed conversation whose real-cost history was replaced under the new
// session id leaves the old session's rows zeroed; they must not reset the
// real walk's baseline and count the earlier days twice.
func TestReplaceSessionCostHistoryForGenerationRealAcrossResume(t *testing.T) {
	setupTestDB(t)
	yesterdayAt := time.Now().AddDate(0, 0, -1)
	yesterday := yesterdayAt.Format(costDayFormat)
	todayAt := time.Now()
	today := todayAt.Format(costDayFormat)
	const convID = "conv-gr-resume"
	replace := func(id string, total float64, snaps []VirtualCostDailySnapshot) {
		t.Helper()
		require.NoError(t, SaveSession(&SessionRow{
			ID: id, TmuxSession: "tmux-" + id, ConvID: convID,
			Cwd: "/tmp/gr-resume", Status: "idle", Harness: "gemini",
		}))
		sess, err := LoadSession(id)
		require.NoError(t, err)
		updated, err := ReplaceSessionCostHistoryForGeneration(id, convID, sess.CreatedAt, total, snaps, false)
		require.NoError(t, err)
		require.True(t, updated)
	}
	// Both ids order the zeroed predecessor after its successor, the order
	// that used to reset the baseline.
	replace("gr-z-spawn", 3, []VirtualCostDailySnapshot{
		{Day: yesterday, CostUSD: 1, UpdatedAt: yesterdayAt},
		{Day: today, CostUSD: 3, UpdatedAt: todayAt},
	})
	replace("gr-a-resume", 4, []VirtualCostDailySnapshot{
		{Day: yesterday, CostUSD: 1, UpdatedAt: yesterdayAt},
		{Day: today, CostUSD: 4, UpdatedAt: todayAt},
	})
	rows, err := AllCostDailyRows()
	require.NoError(t, err)
	total := 0.0
	for _, delta := range CostDeltas(rows, false) {
		total += delta.USD
	}
	assert.InDelta(t, 4, total, 1e-12)
}

// TestCostDailyRowsForWalk_MatchesFullWalk pins the windowed read to the full
// walk on the histories that make the walk path-dependent: a /clear moving a
// session between conversations (carry), a resume across sessions (baseline),
// conversation-less rows and mixed billing. Every window start must produce the
// same deltas from its day on as walking the whole ledger.
func TestCostDailyRowsForWalk_MatchesFullWalk(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err, "open db")
	rng := rand.New(rand.NewPCG(7, 42))
	day := func(n int) string {
		return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, n).Format(costDayFormat)
	}
	const days = 40
	for s := range 30 {
		session := fmt.Sprintf("sess-%02d", s)
		cost := 0.0
		// A session starts in one conversation and may hop to neighbours.
		conv := fmt.Sprintf("conv-%02d", rng.IntN(12))
		for n := rng.IntN(days / 2); n < days; n += 1 + rng.IntN(6) {
			cost += rng.Float64() * 4
			switch rng.IntN(6) {
			case 0:
				conv = fmt.Sprintf("conv-%02d", rng.IntN(12))
			case 1:
				cost = rng.Float64() // A fresh process counter.
			}
			rowConv := conv
			if s%10 == 9 {
				rowConv = ""
			}
			realCost, virtual := cost, 0.0
			if s%5 == 4 {
				realCost, virtual = 0, cost
			}
			_, err := d.Exec(`INSERT OR REPLACE INTO session_cost_daily
				(session_id, day, conv_id, cost_usd, virtual_cost_usd, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
				session, day(n), rowConv, realCost, virtual, int64(n+1)*int64(time.Hour)+int64(s))
			require.NoError(t, err)
		}
	}
	all, err := AllCostDailyRows()
	require.NoError(t, err)

	since := func(deltas []CostDelta, from, to string) []CostDelta {
		out := []CostDelta{}
		for _, delta := range deltas {
			if delta.Day >= from && (to == "" || delta.Day <= to) {
				out = append(out, delta)
			}
		}
		return out
	}
	for start := range days + 2 {
		from := day(start)
		for _, to := range []string{"", day(start + 7)} {
			windowed, err := costDailyRowsForWalk(from, to, false)
			require.NoError(t, err)
			assert.LessOrEqual(t, len(windowed), len(all))
			assert.Equal(t, since(MixedCostDeltas(all), from, to), since(MixedCostDeltas(windowed), from, to), "mixed from %s to %q", from, to)
			assert.Equal(t, since(CostDeltas(all, false), from, to), since(CostDeltas(windowed, false), from, to), "real from %s to %q", from, to)
		}
	}
}

// A long ledger must not ride along with a window that does not touch it: this
// is the point of the windowed read. An ignored conversation is the exception
// when asked for, because the Costs view names it from its whole history.
func TestCostDailyRowsForWalk_SkipsUntouchedHistory(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err, "open db")
	for _, r := range []CostDailyRow{
		{SessionID: "old", Day: "2026-01-01", ConvID: "conv-old", CostUSD: 1},
		{SessionID: "skipped", Day: "2026-01-01", ConvID: "conv-skipped", CostUSD: 1},
		{SessionID: "long", Day: "2026-01-01", ConvID: "conv-long", CostUSD: 1},
		{SessionID: "long", Day: "2026-06-02", ConvID: "conv-long", CostUSD: 2},
	} {
		_, err := d.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd) VALUES (?, ?, ?, ?)`,
			r.SessionID, r.Day, r.ConvID, r.CostUSD)
		require.NoError(t, err)
	}
	require.NoError(t, SetCostConvIgnored("conv-old", true))
	sessions := func(rows []CostDailyRow) []string {
		out := []string{}
		for _, r := range rows {
			out = append(out, r.SessionID+"@"+r.Day)
		}
		return out
	}

	rows, err := costDailyRowsForWalk("2026-06-01", "", false)
	require.NoError(t, err)
	assert.Equal(t, []string{"long@2026-01-01", "long@2026-06-02"}, sessions(rows), "whole history of the active conversation only")

	rows, err = costDailyRowsForWalk("2026-06-01", "", true)
	require.NoError(t, err)
	assert.Equal(t, []string{"long@2026-01-01", "long@2026-06-02", "old@2026-01-01"}, sessions(rows), "ignored conversation joins on request")
}

func TestFirstCountedCostDayAndRealCost(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err, "open db")
	day, err := FirstCountedCostDay(true)
	require.NoError(t, err)
	assert.Empty(t, day, "no spend, no first day")
	real, err := HasCountedRealCost()
	require.NoError(t, err)
	assert.False(t, real)

	for _, r := range []CostDailyRow{
		{SessionID: "ignored", Day: "2026-01-01", ConvID: "conv-ignored", CostUSD: 1},
		{SessionID: "what-if", Day: "2026-02-01", ConvID: "conv-what-if", VirtualCostUSD: 1},
		{SessionID: "zero", Day: "2026-02-02", ConvID: "conv-zero"},
	} {
		_, err := d.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd, virtual_cost_usd) VALUES (?, ?, ?, ?, ?)`,
			r.SessionID, r.Day, r.ConvID, r.CostUSD, r.VirtualCostUSD)
		require.NoError(t, err)
	}
	require.NoError(t, SetCostConvIgnored("conv-ignored", true))

	day, err = FirstCountedCostDay(true)
	require.NoError(t, err)
	assert.Equal(t, "2026-02-01", day, "ignored spend does not anchor the first day; estimates do when counted")
	day, err = FirstCountedCostDay(false)
	require.NoError(t, err)
	assert.Empty(t, day, "the real column alone has no counted spend")
	real, err = HasCountedRealCost()
	require.NoError(t, err)
	assert.False(t, real, "an ignored conversation's real spend does not count")

	require.NoError(t, SetCostConvIgnored("conv-ignored", false))
	real, err = HasCountedRealCost()
	require.NoError(t, err)
	assert.True(t, real)
	day, err = FirstCountedCostDay(false)
	require.NoError(t, err)
	assert.Equal(t, "2026-01-01", day)
}

func TestSessionHarnessesByIDs(t *testing.T) {
	setupTestDB(t)
	saveCostSession(t, "harness-a", "idle", 0)
	saveCostSession(t, "harness-b", "idle", 0)
	got, err := SessionHarnessesByIDs([]string{"harness-a", "missing"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"harness-a": DefaultHarness}, got)
	got, err = SessionHarnessesByIDs(nil)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestUpdateSessionSpend_RecordsTokensAndMonotonicity(t *testing.T) {
	setupTestDB(t)
	today := time.Now().Format(costDayFormat)

	require.NoError(t, SaveSession(&SessionRow{
		ID: "pi-1", TmuxSession: "tmux-pi-1", ConvID: "conv-pi-1", Cwd: "/tmp/pi-1", Status: "idle", Harness: "pi",
	}))
	// Zero-cost provider still records token and call counts.
	require.NoError(t, UpdateSessionSpend("pi-1", SessionSpend{
		InputTokens: 1_000_000, OutputTokens: 20_000, Calls: 4, CacheReadTokens: 800_000, CacheWriteTokens: 50_000,
	}))
	rows, err := AllCostDailyRows()
	require.NoError(t, err)
	row := dailyRowFor(t, rows, "pi-1", today)
	require.NotNil(t, row)
	assert.Zero(t, row.CostUSD)
	assert.Equal(t, int64(1_000_000), row.InputTokens)
	assert.Equal(t, int64(20_000), row.OutputTokens)
	assert.Equal(t, int64(4), row.Calls)
	assert.Equal(t, int64(800_000), row.CacheReadTokens)
	assert.Equal(t, int64(50_000), row.CacheWriteTokens)
	firstTS := row.UpdatedAtNS
	require.NotZero(t, firstTS)

	// Stale lower report must not lower any counter or bump updated_at.
	require.NoError(t, UpdateSessionSpend("pi-1", SessionSpend{
		InputTokens: 500_000, OutputTokens: 10_000, Calls: 2, CacheReadTokens: 400_000, CacheWriteTokens: 25_000,
	}))
	rows, err = AllCostDailyRows()
	require.NoError(t, err)
	row = dailyRowFor(t, rows, "pi-1", today)
	require.NotNil(t, row)
	assert.Equal(t, int64(1_000_000), row.InputTokens)
	assert.Equal(t, int64(20_000), row.OutputTokens)
	assert.Equal(t, int64(4), row.Calls)
	assert.Equal(t, int64(800_000), row.CacheReadTokens)
	assert.Equal(t, int64(50_000), row.CacheWriteTokens)
	assert.Equal(t, firstTS, row.UpdatedAtNS)

	// Later turn with flat cost ($0) but higher tokens raises tokens and bumps updated_at.
	require.NoError(t, UpdateSessionSpend("pi-1", SessionSpend{
		CostUSD: 0.01, InputTokens: 2_500_000, OutputTokens: 45_000, Calls: 9,
	}))
	rows, err = AllCostDailyRows()
	require.NoError(t, err)
	row = dailyRowFor(t, rows, "pi-1", today)
	require.NotNil(t, row)
	assert.InDelta(t, 0.01, row.CostUSD, 1e-9)
	assert.Equal(t, int64(2_500_000), row.InputTokens)
	assert.Equal(t, int64(45_000), row.OutputTokens)
	assert.Equal(t, int64(9), row.Calls)
	assert.Greater(t, row.UpdatedAtNS, firstTS)

	// Older reporters omit the cache breakdown: zero must not erase it.
	assert.Equal(t, int64(800_000), row.CacheReadTokens)
	assert.Equal(t, int64(50_000), row.CacheWriteTokens)
	// The cache subsets can rise without changing the inclusive input total.
	require.NoError(t, UpdateSessionSpend("pi-1", SessionSpend{
		InputTokens: 2_500_000, CacheReadTokens: 2_000_000, CacheWriteTokens: 100_000,
	}))
	rows, err = AllCostDailyRows()
	require.NoError(t, err)
	row = dailyRowFor(t, rows, "pi-1", today)
	require.NotNil(t, row)
	assert.Equal(t, int64(2_500_000), row.InputTokens, "cache counters are subsets, not added input")
	assert.Equal(t, int64(2_000_000), row.CacheReadTokens)
	assert.Equal(t, int64(100_000), row.CacheWriteTokens)

	// Unknown session writes nothing.
	require.NoError(t, UpdateSessionSpend("missing", SessionSpend{InputTokens: 100, Calls: 1}))
	rows, err = AllCostDailyRows()
	require.NoError(t, err)
	assert.Nil(t, dailyRowFor(t, rows, "missing", today))
}

func TestTokenDeltas(t *testing.T) {
	rows := []CostDailyRow{
		// Multi-day growth + carry-forward resume under new session id.
		{SessionID: "s1", Day: "2026-06-01", ConvID: "c1", Harness: "pi", CostUSD: 0.01, InputTokens: 1_000, OutputTokens: 100, Calls: 2},
		{SessionID: "s1", Day: "2026-06-02", ConvID: "c1", Harness: "pi", CostUSD: 0.01, InputTokens: 3_000, OutputTokens: 250, Calls: 5},
		{SessionID: "s1", Day: "2026-06-03", ConvID: "c1", Harness: "pi", CostUSD: 0.01, InputTokens: 2_000, OutputTokens: 200, Calls: 4}, // stale dip clamped
		{SessionID: "s2", Day: "2026-06-04", ConvID: "c1", Harness: "pi", CostUSD: 0.02, InputTokens: 4_500, OutputTokens: 400, Calls: 8}, // carry-forward
		// Fresh counter after exit on a new session id.
		{SessionID: "s3", Day: "2026-06-05", ConvID: "c1", Harness: "pi", CostUSD: 0.00, InputTokens: 500, OutputTokens: 50, Calls: 1},
		// Subscription what-if row.
		{SessionID: "sub-1", Day: "2026-06-01", ConvID: "c-sub", Harness: "pi", VirtualCostUSD: 0.50, InputTokens: 800, OutputTokens: 80, Calls: 2},
		// Zero-token row is ignored.
		{SessionID: "claude-1", Day: "2026-06-01", ConvID: "c-claude", Harness: "claude", CostUSD: 5.00},
	}
	got := TokenDeltas(rows)
	require.Equal(t, []TokenDelta{
		{Day: "2026-06-01", ConvID: "c1", SessionID: "s1", InputTokens: 1_000, OutputTokens: 100, Calls: 2, Harness: "pi", Kind: "real"},
		{Day: "2026-06-02", ConvID: "c1", SessionID: "s1", InputTokens: 2_000, OutputTokens: 150, Calls: 3, Harness: "pi", Kind: "real"},
		{Day: "2026-06-04", ConvID: "c1", SessionID: "s2", InputTokens: 1_500, OutputTokens: 150, Calls: 3, Harness: "pi", Kind: "real"},
		{Day: "2026-06-05", ConvID: "c1", SessionID: "s3", InputTokens: 500, OutputTokens: 50, Calls: 1, Harness: "pi", Kind: ""},
		{Day: "2026-06-01", ConvID: "c-sub", SessionID: "sub-1", InputTokens: 800, OutputTokens: 80, Calls: 2, Harness: "pi", Kind: "what_if"},
	}, got)
}

// A total read from a conversation's own record must not reach the
// conversation that the session has moved to meanwhile (/clear).
func TestUpdateSessionSpendForConv_StaleTotalAfterClear(t *testing.T) {
	setupTestDB(t)
	row := &SessionRow{ID: "vibe-1", TmuxSession: "tmux-vibe-1", ConvID: "conv-old", Cwd: "/tmp/v", Status: "idle", Harness: "vibe"}
	require.NoError(t, SaveSession(row))
	total := SessionSpend{CostUSD: 5, Virtual: true, InputTokens: 1000, OutputTokens: 10}
	require.NoError(t, UpdateSessionSpendForConv(row.ID, "conv-old", total))
	require.NoError(t, UpdateSessionSpendForConv(row.ID, "conv-old", total), "the same total again adds nothing")

	row.ConvID = "conv-new"
	require.NoError(t, SaveSession(row))
	total.CostUSD, total.InputTokens = 9, 2000
	require.NoError(t, UpdateSessionSpendForConv(row.ID, "conv-old", total))
	rows, err := AllCostDailyRows()
	require.NoError(t, err)
	require.Len(t, rows, 1, "nothing for the new conversation")
	assert.Equal(t, "conv-old", rows[0].ConvID)
	assert.Equal(t, int64(1000), rows[0].InputTokens)
	assert.InDelta(t, 5, rows[0].VirtualCostUSD, 1e-9)
	require.Error(t, UpdateSessionSpendForConv(row.ID, "", total))
}
