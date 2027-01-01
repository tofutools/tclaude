package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadVibeUsage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VIBE_HOME", home)
	const id = "4ac1abef-9037-90ad-d8d7-e117bb994ac6"
	dir := filepath.Join(home, "logs", "session", "unified", id)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	read := func(sessionID, usage, model string) VibeUsage {
		t.Helper()
		body := fmt.Sprintf(`{"entry":{"session_id":%q,"session":{"tokenUsage":%s},"metadata":{"active_model":%q}}}`, sessionID, usage, model)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "listing-summary.json"), []byte(body), 0o600))
		got, err := ReadVibeUsage(id)
		require.NoError(t, err)
		return got
	}
	got, err := ReadVibeUsage(id)
	require.NoError(t, err, "a session whose first turn isn't saved yet")
	assert.Zero(t, got)
	assert.Zero(t, read(id, "null", "mistral-large-4-0"), "a provider that reports no tokens")

	const million = `{"inputTokens":1000000,"outputTokens":1000000,"totalTokens":2000000,"cachedInputTokens":400000}`
	got = read(id, million, "mistral-large-4-0")
	assert.Equal(t, int64(400000), got.CachedTokens)
	assert.InDelta(t, 0.6*0.7+0.4*0.07+2.1, got.CostUSD, 1e-9)
	got = read(id, million, "unknown")
	assert.Equal(t, int64(1000000), got.InputTokens)
	assert.Zero(t, got.CostUSD, "no price, no cost")

	settings := filepath.Join(home, "config.toml")
	require.NoError(t, os.WriteFile(settings, []byte("[[models]]\nname=\"x\"\nalias=\"mine\"\ninput_price=1.0\noutput_price=2\n"+
		"[[models]]\nname=\"bare\"\ninput_price=3.0\n"), 0o600))
	assert.InDelta(t, 3, read(id, million, "mine").CostUSD, 1e-9, "cached tokens cost the full price when none is named")
	assert.InDelta(t, 3, read(id, million, "bare").CostUSD, 1e-9)
	over := read(id, `{"inputTokens":10,"outputTokens":0,"cachedInputTokens":50}`, "mine")
	assert.Equal(t, int64(10), over.CachedTokens)
	require.NoError(t, os.WriteFile(settings, []byte("[[models"), 0o600))
	assert.Zero(t, read(id, million, "mistral-large-4-0").CostUSD, "unreadable settings may have another price")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "listing-summary.json"), []byte(`{"entry":{"session_id":"other"}}`), 0o600))
	_, err = ReadVibeUsage(id)
	require.Error(t, err)
	_, err = ReadVibeUsage("../x")
	require.Error(t, err)
}
