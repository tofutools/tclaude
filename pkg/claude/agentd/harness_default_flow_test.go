package agentd_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: an agent is started and nobody names a coding CLI. Claude Code starts, or the first that is
// installed where there is no sign of it. The answer says so, and the spawn dialog gets the same choice.
// A daemon often has a shorter PATH than the terminal: that alone never replaces Claude Code.
func TestSpawnWithoutAHarness_TakesOneThatIsInstalled(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	none := []string{"nothing"}
	for name, tc := range map[string]struct {
		onPath []string
		sign   string // of Claude Code, in the home folder
		want   string
	}{
		"both":                               {onPath: []string{"claude", "codex"}, want: "claude"},
		"only Codex":                         {onPath: []string{"codex"}, want: "codex"},
		"the next in order":                  {onPath: []string{"pi", "gemini"}, want: "gemini"},
		"none":                               {onPath: none, want: "claude"},
		"Claude Code's installer, not PATH":  {onPath: []string{"codex"}, sign: ".local/bin/claude", want: "claude"},
		"Claude Code has run here, not PATH": {onPath: []string{"codex"}, sign: ".claude/projects/-home-me-shop/x.jsonl", want: "claude"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			f.HaveGroup("crew")
			home, err := os.UserHomeDir()
			require.NoError(t, err)
			require.NoError(t, os.RemoveAll(filepath.Join(home, ".claude", "projects")))
			if tc.sign != "" {
				require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(home, tc.sign)), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(home, tc.sign), nil, 0o755))
			}
			t.Cleanup(agentd.SetInstalledHarnessesForTest(tc.onPath...))
			h := agentd.BuildDashboardHandlerForTest()
			source := agentwire.ProvHarnessDefault
			if tc.want != "claude" {
				source = "first installed, Claude Code not found"
			}

			code, got, raw := spawnPreview(t, h, "crew", map[string]any{"name": "w"})
			require.Equal(t, http.StatusOK, code, raw)
			assert.Equal(t, agentwire.ResolvedField{Value: tc.want, Source: source}, got.Harness)

			rec := testharness.Serve(h, testharness.JSONRequest(t, http.MethodGet, "/api/spawn-launch-catalog", nil))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var catalog struct {
				Harnesses []struct {
					Name     string
					NotFound bool `json:"not_found"`
					Default  bool
				}
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &catalog))
			for _, c := range catalog.Harnesses {
				assert.Equal(t, c.Name == tc.want, c.Default, c.Name)
				if c.Name == tc.want && name != "none" {
					assert.False(t, c.NotFound, c.Name)
				}
				if c.Name == "copilot" {
					assert.True(t, c.NotFound, "it is still in the list")
				}
			}

			// A profile wins, also one that names no harness: that is Claude Code's.
			for profile, want := range map[string]string{"with": "opencode", "without": "claude"} {
				require.Equal(t, http.StatusCreated, createProfile(t, f, profileBody(profile, map[string]any{"harness": map[string]string{"with": "opencode"}[profile]})).Code)
				code, got, raw = spawnPreview(t, h, "crew", map[string]any{"name": "w", "profile": profile})
				require.Equal(t, http.StatusOK, code, raw)
				assert.Equal(t, want, got.Harness.Value)
			}
		})
	}
}

// A scribe and the Steward go by the same rule: with only Codex installed, "Edit with agent" starts Codex.
func TestScribeSummon_WithoutClaudeCode(t *testing.T) {
	f := newFlow(t)
	stubScribeTerminal(t)
	require.NoError(t, os.RemoveAll(filepath.Join(f.World.HomeDir, ".claude", "projects")))
	t.Cleanup(agentd.SetInstalledHarnessesForTest("codex"))
	scribe := summonNamedScribe(t, f, "helper", nil)
	require.Equal(t, http.StatusOK, scribe.Code, scribe.Body)
	sessions, err := db.FindSessionsByConvID(scribe.ConvID)
	require.NoError(t, err)
	require.NotEmpty(t, sessions)
	assert.Equal(t, "codex", sessions[0].Harness)
}
