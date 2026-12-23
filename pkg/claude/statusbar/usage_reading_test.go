package statusbar

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/usageapi"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// usageRender is one status line callback, as far as usage is concerned.
type usageRender struct {
	session, conv string
	apiMs         float64 // 0 omits it, as older Claude Code does
	limits        map[string]any
}

func (r usageRender) payload(t *testing.T) string {
	t.Helper()
	cost := map[string]any{"total_cost_usd": 1.5}
	if r.apiMs > 0 {
		cost["total_api_duration_ms"] = r.apiMs
	}
	doc := map[string]any{
		"session_id": r.conv,
		"model":      map[string]any{"id": "claude-opus-5", "display_name": "Opus 5"},
		"workspace":  map[string]any{"current_dir": "/repo"},
		"cost":       cost,
	}
	if r.limits != nil {
		doc["rate_limits"] = r.limits
	}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	return string(raw)
}

var (
	weekEnd     = time.Now().Add(72 * time.Hour).Unix()
	nextWeekEnd = time.Now().Add(150 * time.Hour).Unix()
	hoursEnd    = time.Now().Add(2 * time.Hour).Unix()
)

func window(pct float64, resetsAt int64) map[string]any {
	return map[string]any{"used_percentage": pct, "resets_at": resetsAt}
}

func week(pct float64) map[string]any {
	return map[string]any{"seven_day": window(pct, weekEnd)}
}

func usageReadingWorld(t *testing.T) {
	t.Helper()
	t.Setenv(session.HookBrokerEnvVar, "")
	t.Setenv("TCLAUDE_IGNORE_HOOKS", "")
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	t.Setenv(harness.AutoCompactWindowEnvVar, "")
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	require.NoError(t, db.SaveSession(&db.SessionRow{ID: "sess-a", ConvID: "conv-a"}))
	require.NoError(t, db.SaveSession(&db.SessionRow{ID: "sess-b", ConvID: "conv-b"}))
}

func renderDirect(t *testing.T, r usageRender) {
	t.Helper()
	t.Setenv("TCLAUDE_SESSION_ID", r.session)
	renderStatusline(t, r.payload(t))
}

func renderBrokered(t *testing.T, r usageRender) {
	t.Helper()
	_, err := ApplyBrokeredRender(BrokeredRenderRequest{
		RenderConvID: r.conv, Payload: []byte(r.payload(t)), ApplyWrites: true,
	}, r.session, r.conv)
	require.NoError(t, err)
}

func eachTransport(t *testing.T, test func(t *testing.T, render func(*testing.T, usageRender))) {
	t.Run("direct", func(t *testing.T) { usageReadingWorld(t); test(t, renderDirect) })
	t.Run("brokered", func(t *testing.T) { usageReadingWorld(t); test(t, renderBrokered) })
}

// recordedWeek returns the 7-day percentage in the cache, after checking that
// the newest history point agrees, and when it was observed.
func recordedWeek(t *testing.T) (float64, time.Time) {
	t.Helper()
	cached := usageapi.Peek()
	require.NotNil(t, cached)
	require.NotNil(t, cached.SevenDay)
	d, err := db.Open()
	require.NoError(t, err)
	var pct float64
	require.NoError(t, d.QueryRow(`SELECT used_percent FROM subscription_usage_windows
		WHERE window_name = 'seven_day' ORDER BY observed_at DESC LIMIT 1`).Scan(&pct))
	require.Equal(t, cached.SevenDay.Pct, pct, "cache and history must agree")
	return pct, cached.FetchedAt
}

func assertWeek(t *testing.T, want float64, why string) {
	t.Helper()
	got, _ := recordedWeek(t)
	assert.Equal(t, want, got, why)
}

func TestUsageReading_IdleResendIsNotRecorded(t *testing.T) {
	eachTransport(t, func(t *testing.T, render func(*testing.T, usageRender)) {
		idle := usageRender{"sess-a", "conv-a", 1000, week(18)}
		render(t, idle)
		assertWeek(t, 18, "a session's first reading is recorded")
		render(t, usageRender{"sess-b", "conv-b", 700, week(23)})
		_, before := recordedWeek(t)

		render(t, idle)
		render(t, idle)
		pct, after := recordedWeek(t)
		assert.Equal(t, 23.0, pct, "an idle session resending 18 must not undo 23")
		assert.Equal(t, before, after, "a resend is not an observation")

		// B's real response leaves the percentage where it was.
		render(t, usageRender{"sess-b", "conv-b", 900, week(23)})
		pct, after = recordedWeek(t)
		assert.Equal(t, 23.0, pct)
		assert.True(t, after.After(before), "a new response is a fresh observation")

		render(t, usageRender{"sess-a", "conv-a", 1400, week(24)})
		assertWeek(t, 24, "A's next response is recorded")
	})
}

func TestUsageReading_SkippedRenderStillRecordsTheRest(t *testing.T) {
	eachTransport(t, func(t *testing.T, render func(*testing.T, usageRender)) {
		idle := usageRender{"sess-a", "conv-a", 1000, week(18)}
		render(t, idle)
		d, err := db.Open()
		require.NoError(t, err)
		_, err = d.Exec(`UPDATE sessions SET model = '', virtual_cost_usd = 0 WHERE id = 'sess-a'`)
		require.NoError(t, err)

		render(t, idle)
		snap, err := db.GetContextSnapshot("sess-a")
		require.NoError(t, err)
		assert.Equal(t, "Opus 5", snap.Model)
		assert.Equal(t, 1.5, snap.VirtualCostUSD, "still a subscription session")
		assert.Zero(t, snap.CostUSD, "its cost must not turn into a real charge")
	})
}

func TestUsageReading_OldHighNumberAfterAnEarlyReset(t *testing.T) {
	eachTransport(t, func(t *testing.T, render func(*testing.T, usageRender)) {
		idle := usageRender{"sess-a", "conv-a", 1000, week(80)}
		render(t, idle)
		render(t, usageRender{"sess-b", "conv-b", 700,
			map[string]any{"seven_day": window(1, nextWeekEnd)}})
		render(t, idle)
		assertWeek(t, 1, "a number from before the reset must not come back")
	})
}

// After exit and --resume, rate_limits is absent until the next response and
// the API time carries on from its old value.
func TestUsageReading_Resume(t *testing.T) {
	eachTransport(t, func(t *testing.T, render func(*testing.T, usageRender)) {
		render(t, usageRender{"sess-a", "conv-a", 1000, week(18)})
		render(t, usageRender{"sess-b", "conv-b", 700, week(23)})

		render(t, usageRender{"sess-a", "conv-a", 1000, nil})
		assertWeek(t, 23, "a resumed session has nothing to report yet")
		render(t, usageRender{"sess-a", "conv-a", 1000, week(18)})
		assertWeek(t, 23, "and its first render does not make the old reading new again")

		_, before := recordedWeek(t)
		render(t, usageRender{"sess-a", "conv-a", 1200, week(23)})
		_, after := recordedWeek(t)
		assert.True(t, after.After(before), "its first response is recorded")
	})
}

// A window that disappears once its reset has passed changes the block without
// any news in it.
func TestUsageReading_DroppedWindowIsNotNews(t *testing.T) {
	eachTransport(t, func(t *testing.T, render func(*testing.T, usageRender)) {
		render(t, usageRender{"sess-a", "conv-a", 1000, map[string]any{
			"five_hour": window(40, hoursEnd), "seven_day": window(18, weekEnd)}})
		render(t, usageRender{"sess-b", "conv-b", 700, week(23)})
		render(t, usageRender{"sess-a", "conv-a", 1000, week(18)})
		assertWeek(t, 23, "the remaining window is still the old one")
	})
}

// The API time belongs to a conversation, so a change of conversation in the
// pane must not make the old limits look new.
func TestUsageReading_ConversationChange(t *testing.T) {
	eachTransport(t, func(t *testing.T, render func(*testing.T, usageRender)) {
		render(t, usageRender{"sess-a", "conv-a", 1000, week(18)})
		render(t, usageRender{"sess-b", "conv-b", 700, week(23)})

		// Before the row has learned the new conversation, then after.
		cleared := usageRender{"sess-a", "conv-a2", 5, week(18)}
		render(t, cleared)
		assertWeek(t, 23, "the pane's old limits under an unknown conversation")
		require.NoError(t, db.SaveSession(&db.SessionRow{ID: "sess-a", ConvID: "conv-a2"}))
		render(t, cleared)
		assertWeek(t, 23, "the pane's old limits under its new conversation")

		render(t, usageRender{"sess-a", "conv-a2", 90, week(24)})
		assertWeek(t, 24, "the new conversation's first response")
	})
}

// Without the API time a resend cannot be recognised, and losing a real
// reading is the worse mistake.
func TestUsageReading_WithoutAPITimeEverythingIsRecorded(t *testing.T) {
	eachTransport(t, func(t *testing.T, render func(*testing.T, usageRender)) {
		old := usageRender{"sess-a", "conv-a", 0, week(18)}
		render(t, old)
		_, before := recordedWeek(t)
		render(t, old)
		_, after := recordedWeek(t)
		assert.True(t, after.After(before))
	})
}

func TestUsageReading_FailedSaveIsRetried(t *testing.T) {
	for _, table := range []string{"usage_cache", "subscription_usage_samples"} {
		t.Run(table, func(t *testing.T) {
			eachTransport(t, func(t *testing.T, render func(*testing.T, usageRender)) {
				render(t, usageRender{"sess-a", "conv-a", 1000, week(18)})
				d, err := db.Open()
				require.NoError(t, err)
				_, err = d.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON ` + table + `
					BEGIN SELECT RAISE(ABORT, 'refused'); END`)
				require.NoError(t, err)

				next := usageRender{"sess-a", "conv-a", 1200, week(19)}
				render(t, next)
				_, err = d.Exec(`DROP TRIGGER refuse`)
				require.NoError(t, err)
				render(t, next)
				assertWeek(t, 19, "a reading that was not saved is still owed")
			})
		})
	}
}

func TestUsageReading_FailedSaveIsReportedToTheBroker(t *testing.T) {
	usageReadingWorld(t)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON usage_cache
		BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)
	r := usageRender{"sess-a", "conv-a", 1000, week(18)}
	resp, err := ApplyBrokeredRender(BrokeredRenderRequest{
		RenderConvID: r.conv, Payload: []byte(r.payload(t)), ApplyWrites: true,
	}, r.session, r.conv)
	require.NoError(t, err)
	assert.False(t, resp.Applied, "or the pane would never send the reading again")
}

// Claude Code started outside tclaude, and one nested in an agent's pane, have
// no session row, but their readings count on the same terms.
func TestUsageReading_RendersWithoutARow(t *testing.T) {
	for name, env := range map[string]string{"outside tclaude": "", "nested in a pane": "sess-a"} {
		t.Run(name, func(t *testing.T) {
			usageReadingWorld(t)
			idle := usageRender{env, "conv-x", 1000, week(18)}
			renderDirect(t, idle)
			assertWeek(t, 18, "first reading")
			renderDirect(t, usageRender{"sess-b", "conv-b", 700, week(23)})
			renderDirect(t, idle)
			assertWeek(t, 23, "a resend")
			_, before := recordedWeek(t)
			renderDirect(t, usageRender{env, "conv-x", 1300, week(23)})
			_, after := recordedWeek(t)
			assert.True(t, after.After(before), "the next response")
		})
	}
}

func TestUsageReading_BrokeredForeignRenderPublishesNothing(t *testing.T) {
	usageReadingWorld(t)
	renderBrokered(t, usageRender{"sess-a", "conv-a", 1000, week(23)})
	renderBrokered(t, usageRender{"sess-a", "conv-x", 400, week(18)})
	assertWeek(t, 23, "a nested session behind the broker has no reading to compare with")
}

// A window without a reset time is still a reading that can be taken.
func TestUsageReading_WindowWithoutResetTime(t *testing.T) {
	eachTransport(t, func(t *testing.T, render func(*testing.T, usageRender)) {
		idle := usageRender{"sess-a", "conv-a", 1000, map[string]any{
			"five_hour": map[string]any{"used_percentage": 0}, "seven_day": window(18, weekEnd)}}
		render(t, idle)
		assertWeek(t, 18, "first reading")
		render(t, usageRender{"sess-b", "conv-b", 700, week(23)})
		render(t, idle)
		assertWeek(t, 23, "a resend")
	})
}
