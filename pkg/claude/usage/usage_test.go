package usage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
)

func stubQuery(t *testing.T, path, response string) {
	t.Helper()
	prev := agentwire.DaemonRequestImpl
	agentwire.DaemonRequestImpl = func(method, got string, in, out any, opts agentwire.DaemonOpts) error {
		assert.Equal(t, "GET", method)
		assert.Equal(t, path, got)
		return json.Unmarshal([]byte(response), out)
	}
	t.Cleanup(func() { agentwire.DaemonRequestImpl = prev })
}

func TestUsageQueriesDaemonAndPreservesJSON(t *testing.T) {
	response := `{"windows":[{"provider":"openai","window_name":"seven_day","status":"current","pct":42,"age_seconds":60,"resets_at":"2026-10-10T00:00:00Z","forecasts":{"span":{"status":"before_reset","rate_pct_per_hour":2,"hits_limit_at":"2026-10-05T00:00:00Z"}}}],"coverage_warnings":[],"future_field":"preserved"}`
	stubQuery(t, "/v1/usage/summary", response)
	var out bytes.Buffer
	require.NoError(t, runUsage(&Params{JSON: true}, &out))
	assert.JSONEq(t, response, out.String())
	out.Reset()
	require.NoError(t, runUsage(&Params{}, &out))
	for _, s := range []string{"openai", "42.0%", "1m0s", "before_reset", "2.00 pp/h"} {
		assert.Contains(t, out.String(), s)
	}
}

func TestUsageDoesNotPresentExpiredReadingAsCurrent(t *testing.T) {
	stubQuery(t, "/v1/usage/summary", `{"windows":[{"provider":"anthropic","window_name":"five_hour","status":"reset","pct":80,"forecasts":{"span":{"status":"before_reset"}}}]}`)
	var out bytes.Buffer
	require.NoError(t, runUsage(&Params{}, &out))
	assert.Contains(t, out.String(), "80.0%")
	assert.Contains(t, out.String(), "last observation reset")
	assert.NotContains(t, out.String(), "before_reset")
}

func TestCostsQueriesDaemonWithRangeAndSelf(t *testing.T) {
	stubQuery(t, "/v1/costs?from=2026-10-01&self=true&to=2026-10-03", `{"scope":"self","from":"2026-10-01","to":"2026-10-03","timezone":"UTC","real_total_usd":2,"what_if_total_usd":3,"today_real_usd":1,"what_if_enabled":true,"providers":[{"name":"anthropic","real_total_usd":2,"what_if_total_usd":3}]}`)
	var out bytes.Buffer
	require.NoError(t, runCosts(&CostsParams{From: "2026-10-01", To: "2026-10-03", Self: true}, &out))
	for _, s := range []string{"Recorded API: $2.0000", "WHAT-IF subscription estimate: $3.0000", "anthropic", "raw USD"} {
		assert.Contains(t, out.String(), s)
	}
}

func TestQueriesPropagateDaemonErrorsAndValidateDates(t *testing.T) {
	prev := agentwire.DaemonRequestImpl
	agentwire.DaemonRequestImpl = func(string, string, any, any, agentwire.DaemonOpts) error { return fmt.Errorf("permission denied") }
	t.Cleanup(func() { agentwire.DaemonRequestImpl = prev })
	var out bytes.Buffer
	assert.ErrorContains(t, runUsage(&Params{}, &out), "permission denied")
	assert.ErrorContains(t, runCosts(&CostsParams{}, &out), "permission denied")
	assert.ErrorContains(t, runCosts(&CostsParams{From: "invalid"}, &out), "bad from date")
	assert.ErrorContains(t, runCosts(&CostsParams{From: "2026-10-03", To: "2026-10-01"}, &out), "from must be")
	assert.Empty(t, out.String())
}

func TestCostsRequestsOptionalBreakdownsInJSON(t *testing.T) {
	response := `{"providers":[],"days":[],"agents":[],"models":[],"harnesses":[]}`
	stubQuery(t, "/v1/costs?agents=true&days=true&harnesses=true&models=true", response)
	var out bytes.Buffer
	require.NoError(t, runCosts(&CostsParams{JSON: true, Days: true, Agents: true, Models: true, Harnesses: true}, &out))
	assert.JSONEq(t, response, out.String())
}

func TestCostsTextRendersRequestedBreakdowns(t *testing.T) {
	stubQuery(t, "/v1/costs?agents=true&days=true&harnesses=true&models=true", `{"providers":[],"models":[{"name":"test-model","real_total_usd":2}],"harnesses":[{"name":"test-harness","real_total_usd":2}],"days":[{"day":"2026-10-03","real_cost_usd":2}],"agents":[{"conv_id":"test-conv","title":"test-title","day":"2026-10-03","provider":"test-provider","model":"test-model","real_cost_usd":2}]}`)
	var out bytes.Buffer
	require.NoError(t, runCosts(&CostsParams{Days: true, Agents: true, Models: true, Harnesses: true}, &out))
	for _, value := range []string{"MODEL", "HARNESS", "DAY", "AGENT / CONVERSATION", "test-model", "test-harness", "test-conv", "test-title", "test-provider"} {
		assert.Contains(t, out.String(), value)
	}
	assert.NotContains(t, out.String(), "INPUT TOKENS")
}

func TestCostsTextRendersTokensWhenRecorded(t *testing.T) {
	stubQuery(t, "/v1/costs?agents=true&days=true&harnesses=true&models=true", `{
		"scope":"account","from":"2026-10-01","to":"2026-10-03","timezone":"UTC",
		"real_total_usd":0.01,"today_real_usd":0.01,
		"input_tokens":10000000,"output_tokens":50000,"calls":20,
		"today_input_tokens":10000000,"today_output_tokens":50000,"today_calls":20,
		"providers":[{"name":"berget","real_total_usd":0.01,"input_tokens":10000000,"output_tokens":50000,"calls":20}],
		"models":[{"name":"berget/glm-4.7","real_total_usd":0.01,"input_tokens":10000000,"output_tokens":50000,"calls":20}],
		"harnesses":[{"name":"pi","real_total_usd":0.01,"input_tokens":10000000,"output_tokens":50000,"calls":20}],
		"days":[{"day":"2026-10-03","real_cost_usd":0.01,"input_tokens":10000000,"output_tokens":50000,"calls":20}],
		"agents":[{"conv_id":"pi-conv","title":"pi-worker","day":"2026-10-03","provider":"berget","model":"berget/glm-4.7","real_cost_usd":0.01,"input_tokens":10000000,"output_tokens":50000,"calls":20}]
	}`)
	var out bytes.Buffer
	require.NoError(t, runCosts(&CostsParams{Days: true, Agents: true, Models: true, Harnesses: true}, &out))
	for _, value := range []string{
		"Recorded tokens: 10000000 in / 50000 out (20 calls) total; 10000000 in / 50000 out (20 calls) today",
		"INPUT TOKENS", "OUTPUT TOKENS", "CALLS", "10000000", "50000", "20", "pi-worker",
	} {
		assert.Contains(t, out.String(), value)
	}
}
