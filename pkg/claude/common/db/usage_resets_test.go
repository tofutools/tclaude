package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// saveReading stores that at observed, percent of the limit was used and it resets at resets.
func saveReading(t *testing.T, provider, window string, percent float64, observed, resets time.Time) {
	t.Helper()
	_, err := SaveSubscriptionUsageSample(SubscriptionUsageSample{Provider: provider, ObservedAt: observed, Source: "test",
		Windows: []SubscriptionUsageWindow{{Name: window, UsedPercent: percent, ResetsAt: resets}}})
	require.NoError(t, err)
}

func passedResets(t *testing.T, now time.Time) []UsageReset {
	t.Helper()
	resets, err := RecordPassedUsageResets(now)
	require.NoError(t, err)
	return resets
}

func TestRecordPassedUsageResets(t *testing.T) {
	setupTestDB(t)
	at := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	saveReading(t, "anthropic", "five_hour", 97, at.Add(-time.Hour), at)
	saveReading(t, "anthropic", "five_hour", 92, at.Add(-40*time.Minute), at.Add(3*time.Second)) // a session that lags
	assert.Empty(t, passedResets(t, at.Add(-time.Second)), "not yet")

	// A reading of the next window came before the look: the passed one is still found.
	saveReading(t, "anthropic", "five_hour", 1, at.Add(20*time.Minute), at.Add(5*time.Hour))
	got := passedResets(t, at.Add(30*time.Minute))
	require.Len(t, got, 1)
	assert.Equal(t, "anthropic:five_hour", got[0].Window)
	assert.InDelta(t, 97, got[0].Percent, 0.01, "the most that was used")
	assert.WithinDuration(t, at, got[0].ResetsAt, 5*time.Second)
	assert.Empty(t, passedResets(t, at.Add(31*time.Minute)), "once")
	assert.Len(t, passedResets(t, at.Add(5*time.Hour)), 1, "the next one")
}

func TestRecordPassedUsageResets_OnlyTheNewestAndNoOldOnes(t *testing.T) {
	setupTestDB(t)
	at := time.Now().UTC().Truncate(time.Hour)
	for _, ago := range []time.Duration{15, 10, 5} {
		saveReading(t, "openai", "five_hour", 50, at.Add(-(ago+1)*time.Hour), at.Add(-ago*time.Hour))
	}
	saveReading(t, "openai", "seven_day", 99, at.Add(-50*time.Hour), at.Add(-25*time.Hour))
	got := passedResets(t, at)
	require.Len(t, got, 1)
	assert.Equal(t, at.Add(-5*time.Hour), got[0].ResetsAt)
	assert.Empty(t, passedResets(t, at))
}

// A window that is not in use moves on with each reading: none of those times is a reset.
func TestRecordPassedUsageResets_NotOneThatMovedOn(t *testing.T) {
	setupTestDB(t)
	at := time.Now().UTC().Truncate(time.Hour).Add(-6 * time.Hour)
	for i := range 20 {
		seen := at.Add(time.Duration(i) * 15 * time.Minute)
		saveReading(t, "openai", "five_hour", 0, seen, seen.Add(5*time.Hour))
	}
	assert.Empty(t, passedResets(t, at.Add(5*time.Hour+10*time.Minute)))
	// The last one stood.
	assert.Len(t, passedResets(t, at.Add(9*time.Hour+45*time.Minute)), 1)
}

func TestTriggerRuleUsageReset_Validate(t *testing.T) {
	message := func(target, agent string) []TriggerAction {
		return []TriggerAction{{Type: TriggerActionMessage, Message: &TriggerMessageAction{Target: target, Agent: agent, BodyTemplate: "x"}}}
	}
	rule := func(scope string, actions []TriggerAction) *TriggerRule {
		r := &TriggerRule{Name: "r", OperatorAuthored: true, ScopeKind: scope, Source: TriggerSourceUsageReset, DraftFilter: TriggerDraftInclude, Actions: actions}
		if scope == TriggerScopeGroup {
			r.GroupID = 1
		}
		return r
	}
	require.NoError(t, rule(TriggerScopeGlobal, message("agent", "agt_1")).Validate())
	require.NoError(t, rule(TriggerScopeGroup, message("group", "")).Validate())
	for _, wrong := range []*TriggerRule{
		rule(TriggerScopeGlobal, message("agent", "")),
		rule(TriggerScopeGlobal, message("", "")),
		rule(TriggerScopeGlobal, message("group", "")),
		rule(TriggerScopeGlobal, []TriggerAction{{Type: TriggerActionSpawn, Spawn: &TriggerSpawnAction{Profile: "p", InstructionTemplate: "x", MaxLiveWorkers: 1}}}),
	} {
		assert.ErrorIs(t, wrong.Validate(), ErrTriggerInvalid)
	}
	for _, window := range []string{"five_hour", ":", "a b:c"} {
		r := rule(TriggerScopeGlobal, message("agent", "agt_1"))
		r.UsageWindow = window
		assert.ErrorContains(t, r.Validate(), "usage_window", window)
	}
	full := rule(TriggerScopeGlobal, message("agent", "agt_1"))
	full.UsageMinPercent = 101
	assert.ErrorContains(t, full.Validate(), "usage_min_percent")
	other := rule(TriggerScopeGlobal, message("", "agt_1"))
	other.Source = TriggerSourcePRMerged
	require.NoError(t, other.Validate())
	assert.Empty(t, other.Actions[0].Message.Agent, "the PR says whose it is")
	other.UsageMinPercent = 5
	assert.ErrorContains(t, other.Validate(), "only valid for usage.reset")
}
