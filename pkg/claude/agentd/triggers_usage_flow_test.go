package agentd_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// usageRule makes a rule on usage.reset through the dashboard and returns its id.
func usageRule(t *testing.T, name string, more map[string]any, actions ...map[string]any) int64 {
	t.Helper()
	body := map[string]any{"name": name, "enabled": true, "scope": "global", "source": "usage.reset", "draft_filter": "include", "actions": actions}
	for key, value := range more {
		body[key] = value
	}
	rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), dashReq(t, http.MethodPost, "/api/triggers", body))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var created struct{ ID int64 }
	testharness.DecodeJSON(t, rec, &created)
	return created.ID
}

func usageMessage(target, agent string) map[string]any {
	return map[string]any{"type": "message", "message": map[string]any{"target": target, "agent": agent,
		"body_template": "{{usage.provider}} {{usage.window}} was {{usage.percent}}% used and reset at {{usage.reset_at}}"}}
}

func limitUsed(t *testing.T, window string, percent float64, resets time.Time) {
	t.Helper()
	_, err := db.SaveSubscriptionUsageSample(db.SubscriptionUsageSample{Provider: "anthropic", ObservedAt: time.Now(), Source: "test",
		Windows: []db.SubscriptionUsageWindow{{Name: window, UsedPercent: percent, ResetsAt: resets}}})
	require.NoError(t, err)
}

// resetTick is the daemon at now: the look for passed resets, then the trigger engine.
func resetTick(now time.Time) {
	agentd.RecordUsageResetsForTest(now)
	agentd.RunTriggerTickForTest(now)
}

func usageMails(t *testing.T, conv string) []string {
	t.Helper()
	messages, err := db.ListAgentMessagesForConv(conv, 20)
	require.NoError(t, err)
	out := []string{}
	for _, m := range messages {
		out = append(out, m.Body)
	}
	return out
}

func TestTriggerUsageReset_FiresOnceForWhomItNames(t *testing.T) {
	f := triggerFlow(t)
	f.HaveGroup("crew")
	for _, conv := range []string{"reset-lead", "reset-online", "reset-offline"} {
		f.HaveConvWithTitle(conv, conv)
		f.HaveMember("crew", conv)
	}
	f.HaveAliveSession("reset-online", "spwn-online", "tmux-online", t.TempDir())
	lead, err := db.AgentIDForConv("reset-lead")
	require.NoError(t, err)
	full := map[string]any{"usage_window": "anthropic:five_hour", "usage_min_percent": 90}
	one := usageRule(t, "one", full, usageMessage("agent", lead))
	group := usageRule(t, "group", map[string]any{"scope": "group", "group": "crew"}, usageMessage("group", ""))
	other := usageRule(t, "other limit", map[string]any{"usage_window": "openai:five_hour"}, usageMessage("agent", lead))

	resets := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	limitUsed(t, "five_hour", 97, resets)
	resetTick(resets.Add(-time.Minute))
	assert.Empty(t, usageMails(t, "reset-lead"), "not before it has reset")

	resetTick(resets.Add(time.Minute))
	want := []string{"anthropic five_hour was 97% used and reset at " + resets.Format(time.RFC3339)}
	assert.Equal(t, want, usageMails(t, "reset-lead"))
	assert.Equal(t, want, usageMails(t, "reset-online"))
	assert.Empty(t, usageMails(t, "reset-offline"))
	// Nothing is kept in memory: a daemon started anew looks the same way.
	resetTick(resets.Add(2 * time.Minute))
	assert.Len(t, usageMails(t, "reset-lead"), 1)

	for id, count := range map[int64]int{one: 1, group: 1, other: 0} {
		firings, err := db.ListTriggerFirings(id, 10)
		require.NoError(t, err)
		require.Len(t, firings, count, id)
		for _, firing := range firings {
			assert.Equal(t, "ok", firing.Outcome, firing.Actions)
			assert.Equal(t, "anthropic:five_hour", firing.UsageWindow)
			assert.Equal(t, resets, firing.UsageResetsAt)
		}
	}

	// The next one was not full: only the rule without a percentage fires.
	next := resets.Add(5 * time.Hour)
	limitUsed(t, "five_hour", 40, next)
	resetTick(next.Add(time.Minute))
	assert.Len(t, usageMails(t, "reset-lead"), 1)
	assert.Len(t, usageMails(t, "reset-online"), 2)
}

func TestTriggerUsageReset_NotForWhatPassedBefore(t *testing.T) {
	f := triggerFlow(t)
	f.HaveGroup("crew")
	f.HaveConvWithTitle("reset-late", "late")
	f.HaveMember("crew", "reset-late")
	agent, err := db.AgentIDForConv("reset-late")
	require.NoError(t, err)
	_, err = db.SaveSubscriptionUsageSample(db.SubscriptionUsageSample{Provider: "anthropic", ObservedAt: time.Now().Add(-2 * time.Hour), Source: "test",
		Windows: []db.SubscriptionUsageWindow{{Name: "five_hour", UsedPercent: 100, ResetsAt: time.Now().Add(-time.Hour)}}})
	require.NoError(t, err)
	usageRule(t, "made after the reset", nil, usageMessage("agent", agent))
	resetTick(time.Now())
	assert.Empty(t, usageMails(t, "reset-late"))

	// The machine was off: a night is fine, longer is not.
	resets := time.Now().Add(time.Hour)
	limitUsed(t, "five_hour", 100, resets)
	resetTick(resets.Add(25 * time.Hour))
	assert.Empty(t, usageMails(t, "reset-late"))
	limitUsed(t, "seven_day_sonnet", 100, resets.Add(5*time.Hour))
	resetTick(resets.Add(25 * time.Hour))
	assert.Len(t, usageMails(t, "reset-late"), 1)
}

func TestTriggerUsageReset_StartsAnAgent(t *testing.T) {
	f := triggerFlow(t)
	f.HaveGroup("crew")
	_, err := db.SetAgentGroupDefaultCwd("crew", t.TempDir())
	require.NoError(t, err)
	_, err = db.CreateSpawnProfile(&db.SpawnProfile{Name: "starter", Harness: "claude", Model: "sonnet"})
	require.NoError(t, err)
	id := usageRule(t, "start", map[string]any{"scope": "group", "group": "crew"}, map[string]any{"type": "spawn", "spawn": map[string]any{
		"profile": "starter", "instruction_template": "Go on: {{usage.window}} has reset in {{group}}.", "max_live_workers": 1}})
	resets := time.Now().Add(time.Hour)
	limitUsed(t, "seven_day", 100, resets)
	resetTick(resets.Add(time.Minute))
	firings, err := db.ListTriggerFirings(id, 10)
	require.NoError(t, err)
	require.Len(t, firings, 1)
	require.Equal(t, "spawned", firings[0].Actions[0].Outcome, firings[0].Actions[0].Detail)
	conv, err := db.CurrentConvForAgent(firings[0].Actions[0].SpawnedAgent)
	require.NoError(t, err)
	assert.Contains(t, usageMails(t, conv)[0], "Go on: seven_day has reset in crew.")
}

func TestTriggerUsageReset_SaveAndExplain(t *testing.T) {
	f := triggerFlow(t)
	f.HaveGroup("crew")
	f.HaveConvWithTitle("reset-named", "Named")
	f.HaveMember("crew", "reset-named")
	agent, err := db.AgentIDForConv("reset-named")
	require.NoError(t, err)
	dash := agentd.BuildDashboardHandlerForTest()
	rec := testharness.Serve(dash, dashReq(t, http.MethodPost, "/api/triggers", map[string]any{"name": "nobody", "scope": "global", "source": "usage.reset",
		"actions": []map[string]any{usageMessage("agent", "agt_not_there")}}))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "no active agent")

	usageRule(t, "named", map[string]any{"usage_window": "anthropic:five_hour", "usage_min_percent": 90}, usageMessage("agent", agent))
	rec = testharness.Serve(dash, dashReq(t, http.MethodGet, "/api/triggers", nil))
	assert.Contains(t, rec.Body.String(), `"agent_name":"Named"`)
	assert.Contains(t, rec.Body.String(), `"usage_min_percent":90`)

	explain := func(body map[string]any) (int, string) {
		body["source"] = "usage.reset"
		rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/triggers/explain", body)))
		return rec.Code, rec.Body.String()
	}
	code, _ := explain(map[string]any{})
	assert.Equal(t, http.StatusBadRequest, code, "which limit?")
	_, said := explain(map[string]any{"usage_window": "anthropic:five_hour", "usage_percent": 95})
	assert.Contains(t, said, `"fire":true`)
	_, said = explain(map[string]any{"usage_window": "anthropic:five_hour", "usage_percent": 50})
	assert.Contains(t, said, "50% of the limit was used, the rule is for 90% or more")
	_, said = explain(map[string]any{"usage_window": "openai:five_hour", "usage_percent": 95})
	assert.Contains(t, said, "the rule is for anthropic:five_hour")
}
