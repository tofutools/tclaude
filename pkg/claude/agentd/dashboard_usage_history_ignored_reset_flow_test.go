package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type ignoredResetSeries struct {
	Resets []struct {
		At        string  `json:"at"`
		Pct       float64 `json:"pct"`
		Ignored   bool    `json:"ignored"`
		IgnoredAt string  `json:"ignored_at"`
	} `json:"resets"`
	ResetCount int `json:"reset_count"`
	Forecasts  map[string]struct {
		WindowStartedAt   string  `json:"window_started_at"`
		WindowBaselinePct float64 `json:"window_baseline_pct"`
		SampleCount       int     `json:"sample_count"`
	} `json:"forecasts"`
}

// A provider can report a reset that never happened: the declared resets_at
// passes while usage simply carries on. Once the operator marks that reset as
// false it must stop splitting the window and stop anchoring the baseline,
// and restoring it must bring both back.
func TestDashboardUsageHistoryIgnoresAndRestoresFalseReset(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)
	base := time.Now().UTC().Add(-75 * time.Minute).Truncate(15 * time.Minute)
	falseResetAt := base.Add(20 * time.Minute)
	save := func(offset time.Duration, pct float64) {
		t.Helper()
		resetsAt := falseResetAt
		if offset >= 30*time.Minute {
			resetsAt = base.Add(7 * 24 * time.Hour)
		}
		_, err := db.SaveSubscriptionUsageSample(db.SubscriptionUsageSample{
			Provider: db.SubscriptionProviderAnthropic, ObservedAt: base.Add(offset), Source: "statusline",
			Windows: []db.SubscriptionUsageWindow{{
				Name: "seven_day", Duration: 7 * 24 * time.Hour, UsedPercent: pct, ResetsAt: resetsAt,
			}},
		})
		require.NoError(t, err)
	}
	for i, pct := range []float64{10, 12, 14, 16, 18} {
		save(time.Duration(i)*15*time.Minute, pct)
	}
	mux := agentd.BuildDashboardHandlerForTest()
	read := func() ignoredResetSeries {
		t.Helper()
		rec := testharness.Serve(mux, testharness.JSONRequest(t, http.MethodGet, "/api/usage-history?hours=24", nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			Series []ignoredResetSeries `json:"series"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		require.Len(t, out.Series, 1)
		return out.Series[0]
	}
	setIgnored := func(at string, ignored bool) *httptest.ResponseRecorder {
		return testharness.Serve(mux, testharness.JSONRequest(t, http.MethodPost, "/api/usage-history/reset",
			map[string]any{"provider": "anthropic", "window_name": "seven_day", "at": at, "ignored": ignored}))
	}

	series := read()
	require.Len(t, series.Resets, 1, "the passed resets_at is detected as a reset")
	assert.False(t, series.Resets[0].Ignored)
	assert.Equal(t, 1, series.ResetCount)
	assert.Equal(t, 14.0, series.Forecasts["fit"].WindowBaselinePct, "the false reset anchors the baseline")
	assert.Equal(t, 3, series.Forecasts["fit"].SampleCount)

	rec := setIgnored(series.Resets[0].At, true)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	series = read()
	require.Len(t, series.Resets, 1, "an ignored reset stays on the chart so it can be restored")
	assert.True(t, series.Resets[0].Ignored)
	assert.Zero(t, series.ResetCount, "an ignored reset is not counted")
	assert.Equal(t, 10.0, series.Forecasts["fit"].WindowBaselinePct, "the window no longer splits at the false reset")
	assert.Equal(t, 5, series.Forecasts["fit"].SampleCount)

	// A newer observation replacing the marked one in its 15-minute bucket
	// moves the detected reset but keeps the mark.
	save(35*time.Minute, 15)
	series = read()
	require.Len(t, series.Resets, 1)
	assert.True(t, series.Resets[0].Ignored, "the mark survives an in-bucket replacement")
	assert.NotEqual(t, series.Resets[0].At, series.Resets[0].IgnoredAt)
	assert.Equal(t, 10.0, series.Forecasts["fit"].WindowBaselinePct)

	rec = setIgnored(series.Resets[0].IgnoredAt, false)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	series = read()
	require.Len(t, series.Resets, 1)
	assert.False(t, series.Resets[0].Ignored)
	assert.Equal(t, 1, series.ResetCount)
	assert.Equal(t, 15.0, series.Forecasts["fit"].WindowBaselinePct, "a restored reset splits the window again")

	rec = setIgnored(base.Add(5*time.Minute).Format(time.RFC3339Nano), true)
	assert.Equal(t, http.StatusNotFound, rec.Code, "only a retained observation can be marked")
	rec = setIgnored(series.Resets[0].At, false)
	assert.Equal(t, http.StatusNotFound, rec.Code, "restoring a reset that is not ignored is a 404")
}
