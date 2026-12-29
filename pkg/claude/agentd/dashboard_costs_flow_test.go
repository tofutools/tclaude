package agentd_test

import (
	"compress/gzip"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Wire-shape mirrors of agentd's /api/costs response — the Costs tab
// renders straight from these fields.
type costsResp struct {
	From               string          `json:"from"`
	To                 string          `json:"to"`
	FirstDay           string          `json:"first_day"`
	Days               []costsRespDay  `json:"days"`
	Agents             []costsRespConv `json:"agents"`
	TotalUSD           float64         `json:"total_usd"`
	RealTotalUSD       float64         `json:"real_total_usd"`
	WhatIfTotalUSD     float64         `json:"what_if_total_usd"`
	VirtualCostCredits float64         `json:"virtual_cost_credits"`
	InputTokens        int64           `json:"input_tokens"`
	OutputTokens       int64           `json:"output_tokens"`
	Calls              int64           `json:"calls"`
	CostKind           string          `json:"cost_kind"`
	Ignored            []struct {
		ConvID  string  `json:"conv_id"`
		Model   string  `json:"model"`
		Harness string  `json:"harness"`
		CostUSD float64 `json:"cost_usd"`
	} `json:"ignored"`
}
type costsRespDay struct {
	Day                string  `json:"day"`
	CostUSD            float64 `json:"cost_usd"`
	RealCostUSD        float64 `json:"real_cost_usd"`
	WhatIfCostUSD      float64 `json:"what_if_cost_usd"`
	VirtualCostCredits float64 `json:"virtual_cost_credits"`
	InputTokens        int64   `json:"input_tokens"`
	OutputTokens       int64   `json:"output_tokens"`
	Calls              int64   `json:"calls"`
	CostKind           string  `json:"cost_kind"`
}
type costsRespConv struct {
	ConvID             string  `json:"conv_id"`
	Title              string  `json:"title"`
	Day                string  `json:"day"`
	CostUSD            float64 `json:"cost_usd"`
	RealCostUSD        float64 `json:"real_cost_usd"`
	WhatIfCostUSD      float64 `json:"what_if_cost_usd"`
	VirtualCostCredits float64 `json:"virtual_cost_credits"`
	InputTokens        int64   `json:"input_tokens"`
	OutputTokens       int64   `json:"output_tokens"`
	Calls              int64   `json:"calls"`
	CostKind           string  `json:"cost_kind"`
	Continued          bool    `json:"continued"`
	LastDay            string  `json:"last_day"`
	LastActivity       string  `json:"last_activity"`
	Model              string  `json:"model"`
	Harness            string  `json:"harness"`
	Provider           string  `json:"provider"`
}

func TestDashboardCosts_MixesRealAndWhatIfAcrossThreeHarnesses(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)
	type fixture struct {
		session, conv, harness, model string
		real, whatif                  float64
	}
	fixtures := []fixture{
		{session: "mix-claude", conv: "conv-claude", harness: "claude", real: 1},
		{session: "mix-codex", conv: "conv-codex", harness: "codex", whatif: 2},
		{session: "mix-opencode", conv: "conv-opencode", harness: "opencode", model: "anthropic/claude-sonnet-4-5", whatif: 3},
	}
	for _, item := range fixtures {
		require.NoError(t, db.SaveSession(&db.SessionRow{
			ID: item.session, TmuxSession: "tmux-" + item.session, ConvID: item.conv,
			Cwd: "/tmp/" + item.session, Status: "idle", Harness: item.harness,
		}))
		if item.model != "" {
			require.NoError(t, db.UpdateSessionModel(item.session, item.model))
		}
		if item.real > 0 {
			require.NoError(t, db.UpdateSessionCost(item.session, item.real))
		} else {
			require.NoError(t, db.UpdateSessionVirtualCost(item.session, item.whatif))
		}
	}
	from := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	mux := agentd.BuildDashboardHandlerForTest()
	out := fetchCosts(t, mux, "?from="+from)
	assert.InDelta(t, 1, out.TotalUSD, 1e-12,
		"default-off preference keeps hypothetical peers out of mixed totals")
	assert.InDelta(t, 1, out.RealTotalUSD, 1e-12)
	assert.Zero(t, out.WhatIfTotalUSD)
	assert.Equal(t, "real", out.CostKind)
	require.Len(t, out.Agents, 1)
	assert.Equal(t, "claude", out.Agents[0].Harness)
	assert.Equal(t, "anthropic", out.Agents[0].Provider)

	require.NoError(t, config.Save(&config.Config{
		Cost: &config.CostConfig{ShowOnSubscription: true},
	}), "enable subscription estimates")
	out = fetchCosts(t, mux, "?from="+from)
	assert.InDelta(t, 6, out.TotalUSD, 1e-12)
	assert.InDelta(t, 1, out.RealTotalUSD, 1e-12)
	assert.InDelta(t, 5, out.WhatIfTotalUSD, 1e-12)
	assert.Equal(t, "mixed", out.CostKind)
	require.Len(t, out.Agents, 3)
	kinds := map[string]string{}
	providers := map[string]string{}
	for _, row := range out.Agents {
		kinds[row.Harness] = row.CostKind
		providers[row.Harness] = row.Provider
		if row.CostKind == "real" {
			assert.Zero(t, row.WhatIfCostUSD)
		} else {
			assert.Zero(t, row.RealCostUSD)
		}
	}
	assert.Equal(t, map[string]string{
		"claude": "real", "codex": "what_if", "opencode": "what_if",
	}, kinds, "harnesses remain dynamic while every row carries its own cost kind")
	assert.Equal(t, map[string]string{
		"claude": "anthropic", "codex": "openai", "opencode": "anthropic",
	}, providers, "provider attribution follows the billed route, not the client harness")
}

func TestDashboardCosts_CopilotCreditsSurfaced(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)

	const sessionID = "cost-copilot"
	const convID = "conv-cost-copilot"
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID: sessionID, TmuxSession: "tmux-" + sessionID, ConvID: convID,
		Cwd: "/tmp/" + sessionID, Status: "idle", Harness: "copilot",
	}))
	require.NoError(t, db.UpdateSessionVirtualCost(sessionID, 0.43))
	require.NoError(t, config.Save(&config.Config{
		Cost: &config.CostConfig{ShowOnSubscription: true},
	}), "enable subscription estimates")

	from := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	out := fetchCosts(t, agentd.BuildDashboardHandlerForTest(), "?from="+from)
	assert.InDelta(t, 43.0, out.VirtualCostCredits, 1e-12)
	require.Len(t, out.Agents, 1)
	assert.Equal(t, convID, out.Agents[0].ConvID)
	assert.InDelta(t, 43.0, out.Agents[0].VirtualCostCredits, 1e-12)
	assert.InDelta(t, 43.0, out.Days[len(out.Days)-1].VirtualCostCredits, 1e-12)
}

func fetchCosts(t *testing.T, mux http.Handler, query string) costsResp {
	t.Helper()
	r := testharness.JSONRequest(t, http.MethodGet, "/api/costs"+query, nil)
	rec := testharness.Serve(mux, r)
	require.Equal(t, http.StatusOK, rec.Code, "/api/costs body=%s", rec.Body.String())
	var out costsResp
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), "decode costs")
	return out
}

// Scenario: the Costs tab opens. Two agents have accrued API cost —
// one resumed within the same day under a second session, whose
// sessions row is already retired and deleted. Because Claude Code's
// cost is cumulative per conversation, the resume's snapshot includes
// the first session's spend, so the conversation's true cost is its
// high-water cumulative (1.25), NOT the per-session sum — and the
// retired session's surviving daily row is exactly what carries that
// high-water value. GET /api/costs must return a zero-filled daily
// series from the first of the month through today with today's bar
// carrying the combined spend, plus a per-conversation breakdown —
// retired history included, since session_cost_daily outlives the
// sessions rows.
func TestDashboardCosts_DailySeriesAndBreakdown(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)

	const convA = "wcsa-1111-2222-3333-4444"
	const convB = "wcsb-1111-2222-3333-4444"

	// Agent A: started under wcs-a1 (cumulative 1.00), resumed the same
	// day under wcs-a2 whose cumulative carries forward to 1.25. wcs-a2 —
	// the one holding the higher cumulative — is then retired and deleted;
	// its surviving daily row is what keeps A's cost at the full 1.25.
	seedAgentCostSession(t, "wcs-a1", convA, 1.00)
	seedAgentCostSession(t, "wcs-a2", convA, 1.25)
	require.NoError(t, db.DeleteSession("wcs-a2"), "retire the resume session that held the high-water cumulative")
	// Agent B: a single cheaper session.
	seedAgentCostSession(t, "wcs-b1", convB, 0.50)

	out := fetchCosts(t, agentd.BuildDashboardHandlerForTest(), "")

	now := time.Now()
	today := now.Format("2006-01-02")
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).Format("2006-01-02")
	assert.Equal(t, monthStart, out.From, "default span starts at the first of the month")
	assert.Equal(t, today, out.To, "span ends today")
	assert.Equal(t, today, out.FirstDay, "first-ever costed day is today — all seeded spend landed today")

	require.NotEmpty(t, out.Days, "zero-filled day series present")
	assert.Equal(t, monthStart, out.Days[0].Day, "series starts at from")
	last := out.Days[len(out.Days)-1]
	assert.Equal(t, today, last.Day, "series ends at to")
	assert.InDelta(t, 1.75, last.CostUSD, 1e-9, "today's bar carries all spend recorded today (A 1.25 + B 0.50)")
	assert.Equal(t, len(out.Days), daysInclusive(t, monthStart, today), "one point per calendar day, gaps zero-filled")

	// Both conversations spent only today, so each is a single breakdown
	// row. Look them up by conv: ordering is by last-activity time
	// (exercised by AgentOrderingAndModels), and this scenario is about
	// the sums — A's cost is its high-water cumulative, carried by the
	// deleted resume session's surviving daily row.
	require.Len(t, out.Agents, 2, "one breakdown row per conversation (each spent on a single day)")
	byConv := map[string]costsRespConv{}
	for _, a := range out.Agents {
		byConv[a.ConvID] = a
	}
	assert.InDelta(t, 1.25, byConv[convA].CostUSD, 1e-9, "A's high-water cumulative, NOT the per-session sum (1.00+1.25)")
	assert.False(t, byConv[convA].Continued, "a single-day conversation is not flagged continued")
	assert.Equal(t, today, byConv[convA].Day)
	assert.Equal(t, today, byConv[convA].LastDay)
	assert.NotEmpty(t, byConv[convA].LastActivity, "live session's spend carries a precise last-activity time")
	assert.InDelta(t, 0.50, byConv[convB].CostUSD, 1e-9)

	assert.InDelta(t, 1.75, out.TotalUSD, 1e-9, "span total matches the series")
}

// Scenario: a single conversation resumed across days — the shape that
// motivated this fix. It started yesterday (cumulative $16.44) and was
// resumed today under a new tclaude session id, whose snapshot carries
// the cumulative forward to $20.08. The per-session baseline
// double-counted this as $16.44 + $20.08 = $36.53; per-conversation
// baselining must instead report the true $20.08, split across two
// breakdown rows — $16.44 the day it started, $3.64 the day it was
// continued — with the earlier-day slice flagged Continued and the
// daily chart carrying the same per-day split.
func TestDashboardCosts_MultiDayResumeSplitsAndFlags(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)

	const conv = "wcmd-1111-2222-3333-4444"
	now := time.Now()
	day1 := now.AddDate(0, 0, -1)
	d1 := day1.Format("2006-01-02")
	d2 := now.Format("2006-01-02")

	// Two sessions of ONE conversation: yesterday's spawn (16.44) and
	// today's resume under a new session id, cumulative carried forward
	// (20.08). Seeded directly with explicit days/timestamps — the
	// production write path can only ever stamp "today".
	conn, err := db.Open()
	require.NoError(t, err)
	_, err = conn.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd, updated_at)
		VALUES (?, ?, ?, ?, ?), (?, ?, ?, ?, ?)`,
		"spwn-md1", d1, conv, 16.44, day1.UnixNano(),
		"md-resume", d2, conv, 20.08, now.UnixNano())
	require.NoError(t, err, "seed a two-day resume")

	from := now.AddDate(0, 0, -7).Format("2006-01-02")
	out := fetchCosts(t, agentd.BuildDashboardHandlerForTest(), "?from="+from)

	assert.InDelta(t, 20.08, out.TotalUSD, 1e-9,
		"conversation total is its final cumulative, not the per-session-doubled 36.53")

	// One row per day for the single conversation, newest first.
	require.Len(t, out.Agents, 2, "the conversation splits into one breakdown row per day")
	assert.Equal(t, conv, out.Agents[0].ConvID)
	assert.Equal(t, d2, out.Agents[0].Day, "today's slice leads (most recent activity)")
	assert.InDelta(t, 3.64, out.Agents[0].CostUSD, 1e-9, "today's slice is the rise only (20.08 - 16.44)")
	assert.False(t, out.Agents[0].Continued, "the latest-day slice is not flagged continued")
	assert.Equal(t, conv, out.Agents[1].ConvID)
	assert.Equal(t, d1, out.Agents[1].Day, "yesterday's slice follows")
	assert.InDelta(t, 16.44, out.Agents[1].CostUSD, 1e-9, "yesterday carries the day-one spend")
	assert.True(t, out.Agents[1].Continued, "the earlier-day slice is flagged as a continuation")

	// The daily chart gets the genuine per-day split too.
	byDay := map[string]float64{}
	for _, dp := range out.Days {
		byDay[dp.Day] = dp.CostUSD
	}
	assert.InDelta(t, 16.44, byDay[d1], 1e-9, "yesterday's bar")
	assert.InDelta(t, 3.64, byDay[d2], 1e-9, "today's bar is the rise only, not the full cumulative")
}

// Scenario: explicit spans. A from date in the past widens the series
// (still zero-filled); a malformed from is a 400, not a silent
// default.
func TestDashboardCosts_FromParam(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)
	mux := agentd.BuildDashboardHandlerForTest()

	from := time.Now().AddDate(0, 0, -29).Format("2006-01-02")
	out := fetchCosts(t, mux, "?from="+from)
	assert.Equal(t, from, out.From, "explicit from echoed")
	assert.Len(t, out.Days, 30, "last-30d span zero-fills 30 points")
	assert.Zero(t, out.TotalUSD, "no cost recorded")

	r := testharness.JSONRequest(t, http.MethodGet, "/api/costs?from=junk", nil)
	rec := testharness.Serve(mux, r)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "malformed from rejected")
}

// Scenario: the completed-month browser. An explicit to= bounds the span's
// upper edge to a past month's last day, so a whole prior month can be
// viewed without today's spend bleeding in and the series ends at the
// month boundary rather than today. A malformed to is a 400, mirroring
// from.
func TestDashboardCosts_ToParamBoundsCompletedMonth(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)
	mux := agentd.BuildDashboardHandlerForTest()

	now := time.Now()
	thisMonthFirst := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	lastMonthLast := thisMonthFirst.AddDate(0, 0, -1)
	lastMonthFirst := time.Date(lastMonthLast.Year(), lastMonthLast.Month(), 1, 0, 0, 0, 0, now.Location())
	// A day inside last month (its 15th is always a real day) plus today.
	midLast := time.Date(lastMonthLast.Year(), lastMonthLast.Month(), 15, 0, 0, 0, 0, now.Location())

	const convLast = "wcml-1111-2222-3333-4444"
	const convNow = "wcmn-1111-2222-3333-4444"
	conn, err := db.Open()
	require.NoError(t, err)
	_, err = conn.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd, updated_at)
		VALUES (?, ?, ?, ?, ?), (?, ?, ?, ?, ?)`,
		"spwn-last", midLast.Format("2006-01-02"), convLast, 4.20, midLast.UnixNano(),
		"spwn-now", now.Format("2006-01-02"), convNow, 9.99, now.UnixNano())
	require.NoError(t, err, "seed last-month + today spend")

	fromKey := lastMonthFirst.Format("2006-01-02")
	toKey := lastMonthLast.Format("2006-01-02")
	out := fetchCosts(t, mux, "?from="+fromKey+"&to="+toKey)

	assert.Equal(t, fromKey, out.From, "explicit from echoed")
	assert.Equal(t, toKey, out.To, "to bounds the upper edge at the month's last day, not today")
	assert.Equal(t, daysInclusive(t, fromKey, toKey), len(out.Days), "one point per day of the completed month")
	assert.Equal(t, toKey, out.Days[len(out.Days)-1].Day, "series ends at to, not today")
	assert.InDelta(t, 4.20, out.TotalUSD, 1e-9, "only last-month spend is in the window; today's is excluded")

	require.Len(t, out.Agents, 1, "only the last-month conversation falls in the window")
	assert.Equal(t, convLast, out.Agents[0].ConvID, "today's conversation is excluded by the to bound")

	r := testharness.JSONRequest(t, http.MethodGet, "/api/costs?to=junk", nil)
	rec := testharness.Serve(mux, r)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "malformed to rejected")
}

// Scenario: the per-agent breakdown's ordering and model column. Two
// agents spent today on different models; a third spent more, but
// days ago and its sessions row is long gone. Rows must come back
// latest-activity-first (cost only breaks same-day ties — recency
// outranks spend), and today's agents must carry the model their
// session reported. A and B set their model AFTER the cost write, so
// their daily row carries no denormalised model and they resolve via
// the live-sessions fallback. C is a raw historical row with neither a
// denormalised model nor a live session, so its model stays empty —
// the pre-v71 case the denormalisation now prevents going forward (see
// TestDashboardCosts_ModelSurvivesSessionDeletion).
func TestDashboardCosts_AgentOrderingAndModels(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)

	const convA = "wcoa-1111-2222-3333-4444"
	const convB = "wcob-1111-2222-3333-4444"
	const convC = "wcoc-1111-2222-3333-4444"

	seedAgentCostSession(t, "wco-a1", convA, 1.00)
	require.NoError(t, db.UpdateSessionModel("wco-a1", "Fable 5"), "model for A")
	seedAgentCostSession(t, "wco-b1", convB, 2.00)
	require.NoError(t, db.UpdateSessionModel("wco-b1", "Opus 4.8"), "model for B")

	// Agent C: the biggest spender, but days ago. The production write
	// path always stamps today, so its daily row is inserted directly —
	// exactly what history left behind by a deleted session looks like.
	oldDay := time.Now().AddDate(0, 0, -3).Format("2006-01-02")
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd)
		VALUES (?, ?, ?, ?)`, "wco-c1", oldDay, convC, 5.00)
	require.NoError(t, err, "seed C's historical daily row")

	from := time.Now().AddDate(0, 0, -9).Format("2006-01-02")
	out := fetchCosts(t, agentd.BuildDashboardHandlerForTest(), "?from="+from)

	assert.Equal(t, oldDay, out.FirstDay, "first-ever costed day is C's historical row, the earliest across all history")

	require.Len(t, out.Agents, 3, "one breakdown row per conv")
	assert.Equal(t, convB, out.Agents[0].ConvID, "today's agents first; B was costed last (and outspent A), so it leads")
	assert.Equal(t, "Opus 4.8", out.Agents[0].Model)
	assert.Equal(t, convA, out.Agents[1].ConvID)
	assert.Equal(t, "Fable 5", out.Agents[1].Model)
	assert.Equal(t, convC, out.Agents[2].ConvID, "older last-day sorts below today despite the larger spend")
	assert.Equal(t, oldDay, out.Agents[2].LastDay)
	assert.Empty(t, out.Agents[2].Model, "no denormalised model and no live session row → no model to show")
}

// Scenario: an agent reports its model, accrues cost, then its sessions
// row is deleted — retired/killed, or the conv resumed under a fresh
// session id. Before v71 the breakdown resolved the model with a LIVE
// lookup against the sessions row, so deleting it blanked the MODEL
// column even though the spend history survived (the "only the most
// recent agents show a model" bug). Now the model is denormalised onto
// session_cost_daily at cost-write time (the conv_id sibling), so a
// retired agent keeps naming what it ran on.
func TestDashboardCosts_ModelSurvivesSessionDeletion(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)

	const convID = "wcmd-1111-2222-3333-4444"
	const sessionID = "wcmd-s1"

	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID:          sessionID,
		TmuxSession: "tmux-" + sessionID,
		ConvID:      convID,
		Cwd:         "/tmp/" + sessionID,
		Status:      "idle",
	}), "SaveSession")
	// The statusbar hook records the model before cost on every tick, so
	// the model is on the sessions row when the cost write denormalises it
	// onto the daily snapshot.
	require.NoError(t, db.UpdateSessionModel(sessionID, "Opus 4.8 (1M context)"), "model")
	require.NoError(t, db.UpdateSessionCost(sessionID, 3.50), "cost")

	// Retire the agent: the sessions row is gone, but its cost history —
	// and now its model — lives on in session_cost_daily.
	require.NoError(t, db.DeleteSession(sessionID), "DeleteSession")

	from := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	out := fetchCosts(t, agentd.BuildDashboardHandlerForTest(), "?from="+from)

	require.Len(t, out.Agents, 1, "one breakdown row for the retired conv")
	assert.Equal(t, convID, out.Agents[0].ConvID)
	assert.InDelta(t, 3.50, out.Agents[0].CostUSD, 1e-9, "spend survives deletion")
	assert.Equal(t, "Opus 4.8 (1M context)", out.Agents[0].Model,
		"model denormalised onto cost history survives the session row's deletion")
}

// Scenario: the Costs tab's harness filter needs historical rows to stay
// attributable after the live sessions row is deleted. session_cost_daily now
// denormalises the harness at cost-write time, so /api/costs can still return
// "codex" for retired Codex spend.
func TestDashboardCosts_HarnessSurvivesSessionDeletion(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)

	const convID = "wchd-1111-2222-3333-4444"
	const sessionID = "wchd-s1"

	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID:          sessionID,
		TmuxSession: "tmux-" + sessionID,
		ConvID:      convID,
		Cwd:         "/tmp/" + sessionID,
		Status:      "idle",
		Harness:     "codex",
	}), "SaveSession")
	require.NoError(t, db.UpdateSessionVirtualCost(sessionID, 3.50), "virtual cost")
	require.NoError(t, db.DeleteSession(sessionID), "DeleteSession")
	require.NoError(t, config.Save(&config.Config{
		Cost: &config.CostConfig{ShowOnSubscription: true},
	}), "enable subscription estimates")

	from := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	out := fetchCosts(t, agentd.BuildDashboardHandlerForTest(), "?from="+from)

	require.Len(t, out.Agents, 1, "one breakdown row for the retired conv")
	assert.Equal(t, convID, out.Agents[0].ConvID)
	assert.InDelta(t, 3.50, out.Agents[0].CostUSD, 1e-9, "virtual spend survives deletion")
	assert.Equal(t, "codex", out.Agents[0].Harness,
		"harness denormalised onto cost history survives the session row's deletion")
}

// Scenario: within a single day, the precise last-activity timestamp
// orders the breakdown — not spend. A cheaper agent that was active
// later in the day must sort ahead of a pricier one that went quiet
// earlier, and the wire must carry the timestamp the UI renders. The
// day-only tie-break this replaced would have ordered them by cost.
func TestDashboardCosts_LastActivityTimeOrdersWithinDay(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)

	const convLate = "wcla-1111-2222-3333-4444"  // cheaper, active later
	const convEarly = "wcea-1111-2222-3333-4444" // pricier, quiet since morning

	// Direct daily rows with explicit timestamps so the ordering is
	// pinned to the times, not to wall-clock seed order. Same day; the
	// cheaper agent's stamp is the later one.
	now := time.Now()
	day := now.Format("2006-01-02")
	y, m, d0 := now.Date()
	early := time.Date(y, m, d0, 1, 0, 0, 0, now.Location())
	late := time.Date(y, m, d0, 2, 0, 0, 0, now.Location())

	conn, err := db.Open()
	require.NoError(t, err)
	_, err = conn.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd, updated_at)
		VALUES (?, ?, ?, ?, ?), (?, ?, ?, ?, ?)`,
		"wcl-1", day, convLate, 0.10, late.UnixNano(),
		"wce-1", day, convEarly, 5.00, early.UnixNano())
	require.NoError(t, err, "seed two same-day rows with explicit times")

	out := fetchCosts(t, agentd.BuildDashboardHandlerForTest(), "")

	require.Len(t, out.Agents, 2, "one breakdown row per conv")
	assert.Equal(t, convLate, out.Agents[0].ConvID, "later activity sorts first despite the lower spend")
	assert.Equal(t, late.UTC().Format(time.RFC3339Nano), out.Agents[0].LastActivity, "precise last-activity timestamp surfaced on the wire")
	assert.Equal(t, convEarly, out.Agents[1].ConvID, "pricier-but-earlier agent sorts below")
	assert.Equal(t, early.UTC().Format(time.RFC3339Nano), out.Agents[1].LastActivity)
}

// seedAgentCostSession writes a sessions row tied to a conv and
// records cost through the production statusline write path, which
// also lands the session_cost_daily snapshot.
func seedAgentCostSession(t *testing.T, sessionID, convID string, cost float64) {
	t.Helper()
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID:          sessionID,
		TmuxSession: "tmux-" + sessionID,
		ConvID:      convID,
		Cwd:         "/tmp/" + sessionID,
		Status:      "idle",
	}), "SaveSession %s", sessionID)
	require.NoError(t, db.UpdateSessionCost(sessionID, cost), "UpdateSessionCost %s", sessionID)
}

// daysInclusive counts calendar days from a through b (both
// "2006-01-02" keys), inclusive.
func daysInclusive(t *testing.T, a, b string) int {
	t.Helper()
	ta, err := time.Parse("2006-01-02", a)
	require.NoError(t, err)
	tb, err := time.Parse("2006-01-02", b)
	require.NoError(t, err)
	return int(tb.Sub(ta).Hours()/24) + 1
}

// Scenario: the ledger only holds last year's spend. The polled surfaces no
// longer read that history, yet it must still keep the Costs tab visible and
// anchor the month projection, and the tab's own response must come gzipped.
func TestDashboardCosts_OldHistoryOutsideTheWindow(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)
	mux := agentd.BuildDashboardHandlerForTest()
	d, err := db.Open()
	require.NoError(t, err)
	oldDay := time.Now().AddDate(-1, 0, 0).Format("2006-01-02")
	_, err = d.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd) VALUES ('old-sess', ?, 'old-conv', 4.5)`, oldDay)
	require.NoError(t, err)

	snap := fetchSnapshotOnly(t, mux)
	assert.True(t, snap.CostTabVisible, "real spend outside the month keeps the Costs tab")

	req := testharness.JSONRequest(t, http.MethodGet, "/api/costs", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := testharness.Serve(mux, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
	zr, err := gzip.NewReader(rec.Body)
	require.NoError(t, err)
	var costs costsResp
	require.NoError(t, json.NewDecoder(zr).Decode(&costs))
	assert.Equal(t, oldDay, costs.FirstDay, "the first costed day spans all history")
	assert.Zero(t, costs.TotalUSD, "nothing was spent in the default span")
	assert.Empty(t, costs.Agents)
}

// With the opening built, the default view keeps every figure older rows feed:
// first_day, the Costs-tab visibility, an ignored conversation's name, a resumed
// conversation's delta. It must not need those rows, so they are replaced by
// nonsense first; an older range still reads the real history.
func TestDashboardCosts_DefaultViewFromStoredOpening(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)
	mux := agentd.BuildDashboardHandlerForTest()
	d, err := db.Open()
	require.NoError(t, err)
	now := time.Now()
	oldDay := now.AddDate(0, -3, 0).Format("2006-01-02")
	today := now.Format("2006-01-02")
	for _, row := range []struct {
		session, day, conv string
		cost               float64
		model, harness     string
	}{
		{"long-sess", oldDay, "long-conv", 10, "old-model", "claude"},
		{"long-sess", today, "long-conv", 12.5, "new-model", "claude"},
		{"ignored-sess", oldDay, "ignored-conv", 8, "ignored-model", "codex"},
	} {
		_, err = d.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd, model, harness) VALUES (?, ?, ?, ?, ?, ?)`,
			row.session, row.day, row.conv, row.cost, row.model, row.harness)
		require.NoError(t, err)
	}
	require.NoError(t, db.SetCostConvIgnored("ignored-conv", true))
	require.NoError(t, db.RefreshCostOpening(now))

	want := fetchCosts(t, mux, "")
	require.InDelta(t, 2.5, want.TotalUSD, 1e-9, "the resume counts its rise, not its cumulative")
	require.Equal(t, oldDay, want.FirstDay)
	require.Len(t, want.Ignored, 1)
	require.Equal(t, "ignored-model", want.Ignored[0].Model)

	for _, trigger := range []string{"insert", "delete", "update"} {
		_, err = d.Exec(`DROP TRIGGER cost_opening_stale_` + trigger)
		require.NoError(t, err)
	}
	_, err = d.Exec(`UPDATE session_cost_daily SET cost_usd = 9999, model = 'poison' WHERE day = ?`, oldDay)
	require.NoError(t, err)

	got := fetchCosts(t, mux, "")
	assert.Equal(t, want, got, "the default view reads nothing older than the opening")
	snap := fetchSnapshotOnly(t, mux)
	assert.True(t, snap.CostTabVisible)
	assert.InDelta(t, 2.5, snap.Usage.TotalCostUSD, 1e-9, "the top bar reads nothing older either")

	older := fetchCosts(t, mux, "?from="+oldDay)
	assert.Greater(t, older.TotalUSD, 9000.0, "an older range does read the older rows")
}

// An ignored conversation is named by its latest delta even when that falls
// after the span: every read that stops at to must keep those rows.
func TestDashboardCosts_IgnoredNamedFromRowsAfterTheSpan(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)
	mux := agentd.BuildDashboardHandlerForTest()
	d, err := db.Open()
	require.NoError(t, err)
	now := time.Now()
	day := func(n int) string { return now.AddDate(0, 0, -n).Format("2006-01-02") }
	_, err = d.Exec(`INSERT INTO session_cost_daily (session_id, day, conv_id, cost_usd, model, harness) VALUES ('ignored-sess', ?, 'ignored-conv', 3, 'late-model', 'codex')`, day(2))
	require.NoError(t, err)
	require.NoError(t, db.SetCostConvIgnored("ignored-conv", true))

	check := func(label, query string) {
		got := fetchCosts(t, mux, query)
		require.Len(t, got.Ignored, 1, label)
		assert.Equal(t, "late-model", got.Ignored[0].Model, label)
		assert.Equal(t, "codex", got.Ignored[0].Harness, label)
		assert.Zero(t, got.Ignored[0].CostUSD, label)
	}
	check("full read, older range", "?from="+day(90)+"&to="+day(60))
	require.NoError(t, db.RefreshCostOpening(now))
	check("older range", "?from="+day(90)+"&to="+day(60))
	check("range inside the opening", "?from="+day(20)+"&to="+day(10))
}
