package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
)

// A fresh install makes tclaude's sandbox the default, and Vibe has no other.
// An explicit off still goes, and the built-in sandbox Vibe does not have is
// refused with the way out.
func TestSpawn_VibeUnderTclaudeLayerInstallDefault(t *testing.T) {
	f := newFlow(t)
	t.Cleanup(agentd.SetTclaudeLayerHostAvailabilityForTest(func() error { return nil }))
	f.HaveGroup("crew")
	setSandboxImplDefault(t, f, "tclaude-layer")

	resp := f.AsHuman().SpawnWith("crew", map[string]any{"name": "mistral", "harness": "vibe"})
	require.Equalf(t, http.StatusOK, resp.Code, "body=%s", resp.Raw)
	var parsed struct {
		Resolved struct {
			SandboxImpl struct {
				Value  string `json:"value"`
				Source string `json:"source"`
				Note   string `json:"note"`
			} `json:"sandbox_implementation"`
		} `json:"resolved"`
	}
	require.NoError(t, json.Unmarshal(resp.Raw, &parsed))
	assert.Equal(t, "tclaude-layer", parsed.Resolved.SandboxImpl.Value)
	assert.Equal(t, "install default", parsed.Resolved.SandboxImpl.Source)
	assert.Empty(t, parsed.Resolved.SandboxImpl.Note)

	off := f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "mistral-off", "harness": "vibe", "sandbox_implementation": "off",
	})
	assert.Equalf(t, http.StatusOK, off.Code, "body=%s", off.Raw)

	builtin := f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "mistral-builtin", "harness": "vibe", "sandbox_implementation": "harness-builtin",
	})
	require.NotEqualf(t, http.StatusOK, builtin.Code, "body=%s", builtin.Raw)
	failure := decodeFailure(t, builtin.Raw)
	assert.Contains(t, failure.Error, "use tclaude’s sandbox or spawn with the sandbox off")
}
