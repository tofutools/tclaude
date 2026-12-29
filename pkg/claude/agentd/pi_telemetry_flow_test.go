package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// pi has no status line: the context meter and the cost come from what
// tclaude's extension reports on each event. A pinned auto-compaction window
// reaches the pane, and the meter measures against it, as for Claude Code.
func TestPiTelemetry_ContextMeterAndCost(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	f.HaveGroup("crew")
	resp, sim := spawnPi(t, f, "crew", map[string]any{"name": "pi-metered", "auto_compact_window": "32k"})
	assert.Equal(t, "32000", sim.Launch().Env[harness.AutoCompactWindowEnvVar], "the pin reaches the pane")

	typeInto(sim, "count the files")
	sim.MeasureSpendWithCache(16_000, 64_000, 120_000, 4_500, 3, 80_000, 10_000, 0.42, false)
	require.NoError(t, sim.Reply("There are 12."))

	rows, err := db.AllCostDailyRows()
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(120_000), rows[0].InputTokens, "cached input is already included")
	assert.Equal(t, int64(80_000), rows[0].CacheReadTokens)
	assert.Equal(t, int64(10_000), rows[0].CacheWriteTokens)

	mux := agentd.BuildDashboardHandlerForTest()
	agentRow := findDashAgent(fetchDashSnapshot(t, mux), resp.ConvID)
	require.NotNil(t, agentRow)
	assert.Equal(t, int64(32_000), agentRow.State.ContextWindowSize, "measured against the pinned window")
	assert.InDelta(t, 50.0, agentRow.State.ContextPct, 1e-9, "16k of a 32k pin, not 25% of the model's 64k")

	costs := fetchCosts(t, mux, "")
	assert.Equal(t, int64(120_000), costs.InputTokens)
	assert.Equal(t, int64(4_500), costs.OutputTokens)
	assert.Equal(t, int64(3), costs.Calls)
	var found bool
	for _, a := range costs.Agents {
		if a.ConvID == resp.ConvID {
			found = true
			assert.InDelta(t, 0.42, a.CostUSD, 1e-9, "an API-key session's spend is real cost")
			assert.Equal(t, int64(120_000), a.InputTokens)
			assert.Equal(t, int64(4_500), a.OutputTokens)
			assert.Equal(t, int64(3), a.Calls)
		}
	}
	require.True(t, found, "pi agent must appear in /api/costs")

	rec := accountQuery(t, f, "", "/v1/costs?agents=true&days=true&harnesses=true&models=true")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "cache_read_tokens", "cache breakdown is stored only")
	assert.NotContains(t, rec.Body.String(), "cache_write_tokens", "cache breakdown is stored only")
	var v1 struct {
		InputTokens       int64 `json:"input_tokens"`
		OutputTokens      int64 `json:"output_tokens"`
		Calls             int64 `json:"calls"`
		TodayInputTokens  int64 `json:"today_input_tokens"`
		TodayOutputTokens int64 `json:"today_output_tokens"`
		TodayCalls        int64 `json:"today_calls"`
		Harnesses         []struct {
			Name         string `json:"name"`
			InputTokens  int64  `json:"input_tokens"`
			OutputTokens int64  `json:"output_tokens"`
			Calls        int64  `json:"calls"`
		} `json:"harnesses"`
		Agents []struct {
			ConvID       string `json:"conv_id"`
			InputTokens  int64  `json:"input_tokens"`
			OutputTokens int64  `json:"output_tokens"`
			Calls        int64  `json:"calls"`
		} `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v1))
	assert.Equal(t, int64(120_000), v1.InputTokens)
	assert.Equal(t, int64(4_500), v1.OutputTokens)
	assert.Equal(t, int64(3), v1.Calls)
	assert.Equal(t, int64(120_000), v1.TodayInputTokens)
	assert.Equal(t, int64(4_500), v1.TodayOutputTokens)
	assert.Equal(t, int64(3), v1.TodayCalls)
	require.Len(t, v1.Harnesses, 1)
	assert.Equal(t, harness.PiName, v1.Harnesses[0].Name)
	assert.Equal(t, int64(120_000), v1.Harnesses[0].InputTokens)
	require.Len(t, v1.Agents, 1)
	assert.Equal(t, resp.ConvID, v1.Agents[0].ConvID)
	assert.Equal(t, int64(120_000), v1.Agents[0].InputTokens)
	assert.Equal(t, int64(4_500), v1.Agents[0].OutputTokens)
	assert.Equal(t, int64(3), v1.Agents[0].Calls)
}

// Even when a provider's model catalog prices tokens at zero, pi's token and
// call counts are still stored and surfaced in /api/costs and /v1/costs.
func TestPiTelemetry_ZeroCostProviderStillRecordsTokens(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	f.HaveGroup("crew")
	resp, sim := spawnPi(t, f, "crew", map[string]any{"name": "pi-zero-price"})

	typeInto(sim, "read the codebase")
	sim.MeasureSpend(32_000, 128_000, 10_000_000, 25_000, 14, 0, false)
	require.NoError(t, sim.Reply("Done."))

	mux := agentd.BuildDashboardHandlerForTest()
	costs := fetchCosts(t, mux, "")
	assert.Zero(t, costs.TotalUSD)
	assert.Equal(t, int64(10_000_000), costs.InputTokens)
	assert.Equal(t, int64(25_000), costs.OutputTokens)
	assert.Equal(t, int64(14), costs.Calls)
	require.Len(t, costs.Agents, 1)
	assert.Equal(t, resp.ConvID, costs.Agents[0].ConvID)
	assert.Equal(t, int64(10_000_000), costs.Agents[0].InputTokens)
	assert.Equal(t, int64(25_000), costs.Agents[0].OutputTokens)
	assert.Equal(t, int64(14), costs.Agents[0].Calls)
}

// Under a subscription login pi still prices the tokens; that figure is only
// what they would have cost, so it is recorded as what-if cost.
func TestPiTelemetry_SubscriptionCostIsWhatIf(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	f.HaveGroup("crew")
	resp, sim := spawnPi(t, f, "crew", map[string]any{"name": "pi-subscribed"})

	typeInto(sim, "count the files")
	sim.Measure(8_000, 64_000, 0.30, true)
	require.NoError(t, sim.Reply("There are 12."))

	mux := agentd.BuildDashboardHandlerForTest()
	for _, a := range fetchCosts(t, mux, "").Agents {
		assert.NotEqual(t, resp.ConvID, a.ConvID, "what-if cost shows only on the operator's opt-in")
	}
	require.NoError(t, config.Save(&config.Config{Cost: &config.CostConfig{ShowOnSubscription: true}}))
	for _, a := range fetchCosts(t, mux, "").Agents {
		if a.ConvID == resp.ConvID {
			assert.Zero(t, a.RealCostUSD, "no real spend")
			assert.InDelta(t, 0.30, a.WhatIfCostUSD, 1e-9)
			return
		}
	}
	t.Fatalf("%s missing from /api/costs", resp.ConvID)
}

// A session switch resets the meter, but the hook that announces the new
// conversation already carries its context (a /clone keeps the history), so
// the meter shows that rather than zero until the next response.
func TestPiTelemetry_SwitchKeepsTheNewConversationsMeter(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f := newFlow(t)
	f.HaveGroup("crew")
	_, sim := spawnPi(t, f, "crew", map[string]any{"name": "pi-metered"})
	typeInto(sim, "count the files")
	sim.Measure(16_000, 64_000, 0, false)
	require.NoError(t, sim.Reply("There are 12."))

	typeInto(sim, "/clone")
	agentRow := findDashAgent(fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest()), sim.ConvID)
	require.NotNil(t, agentRow)
	assert.InDelta(t, 25.0, agentRow.State.ContextPct, 1e-9, "the cloned conversation's own 16k of 64k")
}
