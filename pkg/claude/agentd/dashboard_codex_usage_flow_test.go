package agentd_test

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: a Codex agent has run recently, so its rollout carries a
// token_count event with a subscription rate_limits block — a 5-hour
// (primary, window_minutes≈300) and a weekly (secondary, ≈10080) window.
// tclaude has no Codex usage API, so the dashboard lifts these straight off
// the rollout. The top-bar readout renders from /api/snapshot, so the
// snapshot must carry the Codex windows under usage.codex, beside the Claude
// figures, each with percent / remaining-time / reset timestamp behind an
// availability flag.
//
// Pins the wiring end to end: a dropped Codex field, a snapshot that forgot
// to call collectCodexUsageSnapshot, a broken rollout scan, or a
// window-classification regression all fail here on the real /api/snapshot
// surface the dashboard renders from.
func TestDashboardCodexUsage_SurfacedInSnapshot(t *testing.T) {
	restoreURL := agentd.SetPopupBaseURLForTest("http://127.0.0.1:0")
	t.Cleanup(restoreURL)

	f := newFlow(t) // temp $HOME (the rollout lives under it) + a fresh DB

	now := time.Now()
	cx := testharness.NewCodexSim(t, f.World.HomeDir, f.World.HomeDir)
	require.NoError(t, cx.Start(), "start codex sim (writes the rollout head)")
	usage := testharness.CodexTokenUsage{InputTokens: 100, OutputTokens: 20, TotalTokens: 120}
	require.NoError(t, cx.WriteTokenCountRateLimits(usage, usage,
		&testharness.CodexRateLimitWindowSeed{UsedPercent: 14, WindowMinutes: 300, ResetsAt: now.Add(2*time.Hour + 30*time.Minute)},
		&testharness.CodexRateLimitWindowSeed{UsedPercent: 7, WindowMinutes: 10080, ResetsAt: now.Add(5 * 24 * time.Hour)},
	), "write a subscription rate_limits snapshot")

	// Run the scan the poller would run, then read the real snapshot.
	agentd.RefreshCodexUsageForTest()
	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())

	require.NotNil(t, snap.Usage.Codex, "codex usage present when a recent rollout carries rate limits")
	require.True(t, snap.Usage.Codex.Available, "codex usage available")

	require.NotNil(t, snap.Usage.Codex.FiveHour, "codex 5h window present")
	assert.Equal(t, 14.0, snap.Usage.Codex.FiveHour.Pct, "codex 5h percent")
	assert.Regexp(t, `^\d+h\d+m$`, snap.Usage.Codex.FiveHour.Remaining, "codex 5h remaining format")
	assert.NotEmpty(t, snap.Usage.Codex.FiveHour.ResetsAt, "codex 5h resets_at populated")

	require.NotNil(t, snap.Usage.Codex.SevenDay, "codex weekly window present")
	assert.Equal(t, 7.0, snap.Usage.Codex.SevenDay.Pct, "codex weekly percent")
	assert.Regexp(t, `^\d+d\d+h$`, snap.Usage.Codex.SevenDay.Remaining, "codex weekly remaining format")
	assert.NotEmpty(t, snap.Usage.Codex.SevenDay.ResetsAt, "codex weekly resets_at populated")
}

func TestDashboardCodexUsage_ModelQuotaDoesNotReplaceAccountQuota(t *testing.T) {
	restoreURL := agentd.SetPopupBaseURLForTest("http://127.0.0.1:0")
	t.Cleanup(restoreURL)

	f := newFlow(t)
	now := time.Now()
	cx := testharness.NewCodexSim(t, f.World.HomeDir, f.World.HomeDir)
	require.NoError(t, cx.Start())
	usage := testharness.CodexTokenUsage{InputTokens: 100, OutputTokens: 20, TotalTokens: 120}
	require.NoError(t, cx.WriteTokenCountRateLimits(usage, usage,
		&testharness.CodexRateLimitWindowSeed{
			UsedPercent: 55, WindowMinutes: 10080, ResetsAt: now.Add(4 * 24 * time.Hour),
		},
		nil,
	))
	cx.RateLimitID = "codex_bengalfox"
	cx.RateLimitName = "GPT-5.3-Codex-Spark"
	cx.RateLimitPlanType = ""
	require.NoError(t, cx.WriteTokenCountRateLimits(usage, usage,
		&testharness.CodexRateLimitWindowSeed{
			UsedPercent: 0, WindowMinutes: 10080, ResetsAt: now.Add(7 * 24 * time.Hour),
		},
		nil,
	))

	// Model the cache state left by the pre-fix parser: the special quota won
	// with a newer observation, but its identity was discarded before the JSON
	// reached SQLite. Refresh must repair this row from the older, positively
	// identified account sample in the rollout.
	legacyObserved := now.Add(time.Minute)
	legacyData, err := json.Marshal(map[string]any{
		"FiveHour": nil,
		"Weekly": map[string]any{
			"UsedPercent": 0,
			"ResetsAt":    now.Add(7 * 24 * time.Hour),
		},
		"Observed": legacyObserved,
	})
	require.NoError(t, err)
	stored, err := db.SaveCodexUsageCacheIfNewer(
		legacyData,
		legacyObserved,
		cx.RolloutPath,
		db.SubscriptionUsageWindow{
			Name: "seven_day", Duration: 7 * 24 * time.Hour, UsedPercent: 0,
			ResetsAt: now.Add(7 * 24 * time.Hour),
		},
	)
	require.NoError(t, err)
	require.True(t, stored)

	agentd.RefreshCodexUsageForTest()
	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())

	require.NotNil(t, snap.Usage.Codex)
	require.NotNil(t, snap.Usage.Codex.SevenDay)
	assert.Equal(t, 55.0, snap.Usage.Codex.SevenDay.Pct,
		"newer model-specific weekly quota must not replace the account quota")

	row, err := db.LoadCodexUsageCache()
	require.NoError(t, err)
	require.NotNil(t, row)
	var cached harness.CodexUsage
	require.NoError(t, json.Unmarshal(row.Data, &cached))
	assert.Equal(t, "codex", cached.LimitID, "cache preserves the selected quota identity")
	assert.True(t, row.ObservedAt.Before(legacyObserved),
		"identified account snapshot repairs a newer legacy cache observation")

	history, err := db.SubscriptionUsageHistorySince(now.Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, history, 1, "ambiguous pre-fix OpenAI history is replaced during identity repair")
	assert.Equal(t, db.SubscriptionProviderOpenAI, history[0].Provider)
	assert.Equal(t, 55.0, history[0].UsedPercent)
}

func TestDashboardCodexUsage_ReadsSQLiteCache(t *testing.T) {
	restoreURL := agentd.SetPopupBaseURLForTest("http://127.0.0.1:0")
	t.Cleanup(restoreURL)

	_ = newFlow(t)
	now := time.Now()
	u := harness.CodexUsage{
		FiveHour: &harness.CodexRateLimitWindow{UsedPercent: 18, ResetsAt: now.Add(90 * time.Minute)},
		Weekly:   &harness.CodexRateLimitWindow{UsedPercent: 40, ResetsAt: now.Add(4 * 24 * time.Hour)},
		Observed: now,
	}
	data, err := json.Marshal(u)
	require.NoError(t, err)
	stored, err := db.SaveCodexUsageCacheIfNewer(data, u.Observed, "hook-rollout.jsonl")
	require.NoError(t, err)
	require.True(t, stored)

	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())

	require.NotNil(t, snap.Usage.Codex, "dashboard reads Codex usage from SQLite cache")
	require.NotNil(t, snap.Usage.Codex.FiveHour)
	assert.Equal(t, 18.0, snap.Usage.Codex.FiveHour.Pct)
	require.NotNil(t, snap.Usage.Codex.SevenDay)
	assert.Equal(t, 40.0, snap.Usage.Codex.SevenDay.Pct)
}

// Current Codex plans can report only a weekly limit: it moves into the
// primary rollout slot and secondary is null. The duration-based parser still
// classifies it as weekly, and the API must preserve the absent 5h window so
// the browser can hide that slot instead of claiming a synthetic 0% limit.
func TestDashboardCodexUsage_WeeklyOnlyPreservesMissingFiveHour(t *testing.T) {
	restoreURL := agentd.SetPopupBaseURLForTest("http://127.0.0.1:0")
	t.Cleanup(restoreURL)

	f := newFlow(t)
	cx := testharness.NewCodexSim(t, f.World.HomeDir, f.World.HomeDir)
	require.NoError(t, cx.Start())
	usage := testharness.CodexTokenUsage{InputTokens: 100, OutputTokens: 20, TotalTokens: 120}
	require.NoError(t, cx.WriteTokenCountRateLimits(usage, usage,
		&testharness.CodexRateLimitWindowSeed{UsedPercent: 48, WindowMinutes: 10080, ResetsAt: time.Now().Add(5 * 24 * time.Hour)},
		nil,
	))

	agentd.RefreshCodexUsageForTest()
	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())

	require.NotNil(t, snap.Usage.Codex)
	assert.Nil(t, snap.Usage.Codex.FiveHour, "an unreported 5h limit stays absent on the API")
	require.NotNil(t, snap.Usage.Codex.SevenDay)
	assert.Equal(t, 48.0, snap.Usage.Codex.SevenDay.Pct)
}

// Scenario: Codex usage must NOT vanish just because Codex has been idle a
// while. Unlike the Claude readout (kept fresh by a network poller), Codex
// figures come from rollouts that only update when Codex runs — so the readout
// has to persist on the last-known snapshot until each window actually resets,
// not expire on a short wall-clock cap. A rollout last touched ~40 minutes ago,
// with both windows still open, must still surface. Regression guard for the
// staleness model.
func TestDashboardCodexUsage_PersistsWhileWindowOpen(t *testing.T) {
	restoreURL := agentd.SetPopupBaseURLForTest("http://127.0.0.1:0")
	t.Cleanup(restoreURL)

	f := newFlow(t)
	usage := testharness.CodexTokenUsage{InputTokens: 100, OutputTokens: 20, TotalTokens: 120}

	cx := testharness.NewCodexSim(t, f.World.HomeDir, f.World.HomeDir)
	require.NoError(t, cx.Start())
	require.NoError(t, cx.WriteTokenCountRateLimits(usage, usage,
		&testharness.CodexRateLimitWindowSeed{UsedPercent: 22, WindowMinutes: 300, ResetsAt: time.Now().Add(3 * time.Hour)},
		&testharness.CodexRateLimitWindowSeed{UsedPercent: 9, WindowMinutes: 10080, ResetsAt: time.Now().Add(6 * 24 * time.Hour)},
	))
	// Codex last ran ~40 minutes ago — a short wall-clock cap would have hidden
	// it, but Codex keys visibility on each window's own reset.
	idle := time.Now().Add(-40 * time.Minute)
	require.NoError(t, os.Chtimes(cx.RolloutPath, idle, idle))

	agentd.RefreshCodexUsageForTest()
	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())

	require.NotNil(t, snap.Usage.Codex, "codex usage persists ~40 min after the last Codex turn")
	require.True(t, snap.Usage.Codex.Available)
	require.NotNil(t, snap.Usage.Codex.FiveHour, "5h window still open ⇒ still shown")
	assert.Equal(t, 22.0, snap.Usage.Codex.FiveHour.Pct)
	require.NotNil(t, snap.Usage.Codex.SevenDay, "weekly window still open ⇒ still shown")
	assert.Equal(t, 9.0, snap.Usage.Codex.SevenDay.Pct)
}

// Scenario: Codex usage degrades gracefully — the dashboard omits the Codex
// line (usage.codex == null) rather than showing a broken state — across the
// ways the data goes missing, all reached via the real /api/snapshot surface:
//
//  1. Codex never run (no rollouts at all),
//  2. a rollout whose only token_count carries no usable rate limits (a turn
//     before any rate-limit header arrived — both windows null),
//  3. a rollout whose rate-limit snapshot is older than Codex's max-age
//     window (a long-idle Codex must not keep showing days-old figures),
//  4. a fresh rollout whose token_count windows have already reset.
func TestDashboardCodexUsage_UnavailableDegradesGracefully(t *testing.T) {
	restoreURL := agentd.SetPopupBaseURLForTest("http://127.0.0.1:0")
	t.Cleanup(restoreURL)

	f := newFlow(t)
	mux := agentd.BuildDashboardHandlerForTest()
	usage := testharness.CodexTokenUsage{InputTokens: 50, OutputTokens: 5, TotalTokens: 55}

	// Case 1: no Codex rollouts at all — Codex never ran.
	agentd.RefreshCodexUsageForTest()
	snap := fetchDashSnapshot(t, mux)
	assert.Nil(t, snap.Usage.Codex, "no codex line when Codex has never run")

	// Case 2: a token_count from before any rate-limit header arrived — both
	// slots null, so there is nothing to classify.
	cxNoRL := testharness.NewCodexSim(t, f.World.HomeDir, f.World.HomeDir)
	require.NoError(t, cxNoRL.Start())
	require.NoError(t, cxNoRL.WriteTokenCountRateLimits(usage, usage, nil, nil),
		"a token_count with both rate-limit slots null")
	agentd.RefreshCodexUsageForTest()
	snap = fetchDashSnapshot(t, mux)
	assert.Nil(t, snap.Usage.Codex, "no codex line when no token_count carries usable rate limits")

	// Case 3: a rollout carrying real rate limits, but the file predates the
	// max-age window (older than the weekly window, so it can only describe
	// already-reset windows) — the scan skips it.
	cxStale := testharness.NewCodexSim(t, f.World.HomeDir, f.World.HomeDir)
	require.NoError(t, cxStale.Start())
	require.NoError(t, cxStale.WriteTokenCountRateLimits(usage, usage,
		&testharness.CodexRateLimitWindowSeed{UsedPercent: 30, WindowMinutes: 300, ResetsAt: time.Now().Add(time.Hour)},
		&testharness.CodexRateLimitWindowSeed{UsedPercent: 20, WindowMinutes: 10080, ResetsAt: time.Now().Add(48 * time.Hour)},
	))
	old := time.Now().Add(-9 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(cxStale.RolloutPath, old, old), "backdate the rollout past the max-age window")
	agentd.RefreshCodexUsageForTest()
	snap = fetchDashSnapshot(t, mux)
	assert.Nil(t, snap.Usage.Codex, "no codex line when the rollout is older than the weekly window")

	// Case 4: a fresh snapshot whose windows have already reset — the figures
	// predate the reset and Codex hasn't run since, so they are dropped
	// rather than shown as current. (The freshly written rollout supersedes
	// the backdated one from case 3 as the newest snapshot.)
	cxReset := testharness.NewCodexSim(t, f.World.HomeDir, f.World.HomeDir)
	require.NoError(t, cxReset.Start())
	require.NoError(t, cxReset.WriteTokenCountRateLimits(usage, usage,
		&testharness.CodexRateLimitWindowSeed{UsedPercent: 90, WindowMinutes: 300, ResetsAt: time.Now().Add(-time.Minute)},
		&testharness.CodexRateLimitWindowSeed{UsedPercent: 80, WindowMinutes: 10080, ResetsAt: time.Now().Add(-time.Minute)},
	), "write a snapshot whose windows have already reset")
	agentd.RefreshCodexUsageForTest()
	snap = fetchDashSnapshot(t, mux)
	assert.Nil(t, snap.Usage.Codex, "no codex line when every window has already reset")
}
