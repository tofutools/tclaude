package harness

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLookupAnthropicModelPricing(t *testing.T) {
	p, ok := LookupAnthropicModelPricing("claude-opus-5-5")
	require.True(t, ok)
	require.Equal(t, AnthropicModelPrice{4, 5, 8, 0.20, 20}, p.Short)
	p, ok = LookupAnthropicModelPricing("claude-haiku-4-5-20251001")
	require.True(t, ok, "a dated ID prices as its model")
	require.Equal(t, 5.0, p.Short.OutputPerMTok)
	p, ok = LookupAnthropicModelPricing("claude-opus-5-5[1m]")
	require.True(t, ok, "the 1M context tag is standard pricing")
	require.Equal(t, 4.0, p.Short.InputPerMTok)
	p, ok = LookupAnthropicModelPricing("claude-haiku-5-5")
	require.True(t, ok)
	require.NotNil(t, p.Long)
	require.EqualValues(t, 100000, p.LongAbove)
	for _, model := range []string{"claude-fable-5-2", "claude-fable-5-2[1m]", "claude-mythos-5-2"} {
		p, ok = LookupAnthropicModelPricing(model)
		require.True(t, ok, model)
		require.Equal(t, AnthropicModelPrice{8, 10, 16, 0.20, 40}, p.Short, model)
		require.Nil(t, p.Long, model)
	}
	// Claude 5.6: https://platform.claude.com/docs/en/about-claude/pricing.
	// The full 1M window is standard price, so no long-context tier.
	for model, want := range map[string]AnthropicModelPrice{
		"claude-opus-5-6":       {4, 5, 8, 0.20, 20},
		"claude-opus-5-6[1m]":   {4, 5, 8, 0.20, 20},
		"claude-sonnet-5-6":     {2, 2.50, 4, 0.10, 10},
		"claude-sonnet-5-6[1m]": {2, 2.50, 4, 0.10, 10},
	} {
		p, ok = LookupAnthropicModelPricing(model)
		require.True(t, ok, model)
		require.Equal(t, want, p.Short, model)
		require.Nil(t, p.Long, model)
	}
	for _, unknown := range []string{"", "claude-opus-9", "claude-opus-5-5-fast", "claude-opus-5-6-fast", "gpt-6-sol"} {
		_, ok := LookupAnthropicModelPricing(unknown)
		require.False(t, ok, unknown)
	}
}
