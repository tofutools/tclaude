package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// These exercise the /v1/spawn-profiles CRUD surface (JOH-210) and, centrally,
// its harness-aware save-time validation — the structural fix for CodeRabbit
// #343: a profile's model/effort/sandbox are validated against the profile's
// OWN harness, not the Claude-only validator.

// wireProfile mirrors the fields of the JSON the daemon returns (the handler's
// spawnProfileJSON is unexported); the *bool toggles let the test assert the
// unset (null/absent) tri-state round-trips.
type wireProfile struct {
	Name                string   `json:"name"`
	Aliases             []string `json:"aliases"`
	Disabled            bool     `json:"disabled"`
	DisabledReason      string   `json:"disabled_reason"`
	Harness             string   `json:"harness"`
	Model               string   `json:"model"`
	Effort              string   `json:"effort"`
	Sandbox             string   `json:"sandbox"`
	Approval            string   `json:"approval"`
	Tools               string   `json:"tools"`
	AutoReview          *bool    `json:"auto_review"`
	CodexAppServer      *bool    `json:"codex_app_server"`
	FastMode            *bool    `json:"fast_mode"`
	SyncWorktree        *bool    `json:"sync_worktree"`
	FetchLatestWorktree *bool    `json:"fetch_latest_worktree"`
	StartupContext      string   `json:"startup_context"`
}

func TestSpawnProfiles_CodexAppServerTriStateAndHarnessGate(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	for i, value := range []any{nil, true, false} {
		name := fmt.Sprintf("codex-drive-%d", i)
		body := map[string]any{"name": name, "harness": "codex"}
		if value != nil {
			body["codex_app_server"] = value
		}
		rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", body)
		require.Equalf(t, http.StatusCreated, rec.Code, "create body=%s", rec.Body.String())
		rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/"+name, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var got wireProfile
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		if value == nil {
			assert.Nil(t, got.CodexAppServer)
		} else {
			require.NotNil(t, got.CodexAppServer)
			assert.Equal(t, value, *got.CodexAppServer)
		}
	}

	spawn := f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "sendkeys-worker", "profile": "codex-drive-2",
	})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	var spawnWire agentwire.SpawnResponse
	require.NoError(t, json.Unmarshal(spawn.Raw, &spawnWire))
	assert.Equal(t, "send-keys", spawnWire.Resolved.CodexAppServer.Value)
	assert.Contains(t, spawnWire.Resolved.CodexAppServer.Source, "codex-drive-2")

	spawn = f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "explicit-sendkeys-worker", "profile": "codex-drive-1",
		"codex_app_server": false,
	})
	require.Equalf(t, http.StatusOK, spawn.Code, "explicit false spawn body=%s", spawn.Raw)
	require.NoError(t, json.Unmarshal(spawn.Raw, &spawnWire))
	assert.Equal(t, "send-keys", spawnWire.Resolved.CodexAppServer.Value)
	assert.Equal(t, agentwire.ProvExplicit, spawnWire.Resolved.CodexAppServer.Source,
		"an explicit false must outrank an opted-in named profile")

	rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{
		"name": "claude-app-server", "harness": "claude", "codex_app_server": true,
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestSpawnProfiles_CodexFastModeTriStateAndHarnessGate(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	for i, value := range []any{nil, true, false} {
		name := fmt.Sprintf("codex-fast-%d", i)
		body := map[string]any{"name": name, "harness": "codex"}
		if value != nil {
			body["fast_mode"] = value
		}
		rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", body)
		require.Equalf(t, http.StatusCreated, rec.Code, "create body=%s", rec.Body.String())
		rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/"+name, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var got wireProfile
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		if value == nil {
			assert.Nil(t, got.FastMode)
		} else {
			require.NotNil(t, got.FastMode)
			assert.Equal(t, value, *got.FastMode)
		}
	}
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "fast-worker", "profile": "codex-fast-1",
	})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	var spawnWire agentwire.SpawnResponse
	require.NoError(t, json.Unmarshal(spawn.Raw, &spawnWire))
	assert.Equal(t, "on", spawnWire.Resolved.FastMode.Value)
	assert.Contains(t, spawnWire.Resolved.FastMode.Source, "codex-fast-1")

	spawn = f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "standard-worker", "profile": "codex-fast-2",
	})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	require.NoError(t, json.Unmarshal(spawn.Raw, &spawnWire))
	assert.Equal(t, "off", spawnWire.Resolved.FastMode.Value)

	spawn = f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "inherit-worker", "profile": "codex-fast-1", "fast_mode": "inherit",
	})
	require.Equalf(t, http.StatusOK, spawn.Code, "spawn body=%s", spawn.Raw)
	require.NoError(t, json.Unmarshal(spawn.Raw, &spawnWire))
	assert.Empty(t, spawnWire.Resolved.FastMode.Value)
	assert.Equal(t, "explicit", spawnWire.Resolved.FastMode.Source,
		"explicit inherit must suppress a profile that pins fast mode")

	rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{
		"name": "claude-fast", "harness": "claude", "fast_mode": true,
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestSpawnProfiles_CodexApprovalPoliciesRoundTrip(t *testing.T) {
	f := newFlow(t)
	for i, approval := range []string{"", "never", "untrusted", "on-failure", "on-request"} {
		name := fmt.Sprintf("codex-approval-%d", i)
		rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{
			"name": name, "harness": "codex", "approval": approval,
		})
		require.Equalf(t, http.StatusCreated, rec.Code, "create %q body=%s", approval, rec.Body.String())

		rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/"+name, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var got wireProfile
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		assert.Equal(t, approval, got.Approval, "approval %q must round-trip", approval)
	}
}

func TestSpawnProfiles_OpenCodeSandboxRoundTripAndResolve(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{
		"name": "opencode-off", "harness": "opencode", "sandbox": "off",
	})
	require.Equalf(t, http.StatusCreated, rec.Code, "create body=%s", rec.Body.String())

	rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/opencode-off", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var got wireProfile
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "opencode", got.Harness)
	assert.Equal(t, "off", got.Sandbox)

	spawn := f.AsHuman().SpawnWith("crew", map[string]any{
		"name": "worker", "profile": "opencode-off",
	})
	require.Equalf(t, http.StatusOK, spawn.Code, "profile spawn body=%s", spawn.Raw)
	resolved, ok := f.World.SpawnSandbox(spawn.ConvID)
	require.True(t, ok)
	assert.Equal(t, "off", resolved)
}

func TestSpawnProfiles_PiToolGovernanceRoundTrip(t *testing.T) {
	f := newFlow(t)
	for i, tools := range []string{"", "allow", "ask", "deny"} {
		name := fmt.Sprintf("pi-tools-%d", i)
		rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{
			"name": name, "harness": "pi", "tools": tools,
		})
		require.Equalf(t, http.StatusCreated, rec.Code, "create %q body=%s", tools, rec.Body.String())

		rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/"+name, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var got wireProfile
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		assert.Equal(t, tools, got.Tools)
	}

}

func TestSpawnProfiles_OpenCodeToolGovernanceRoundTrip(t *testing.T) {
	f := newFlow(t)
	for i, tools := range []string{"", "allow", "ask", "deny"} {
		name := fmt.Sprintf("opencode-tools-%d", i)
		rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{
			"name": name, "harness": "opencode", "tools": tools,
		})
		require.Equalf(t, http.StatusCreated, rec.Code, "create %q body=%s", tools, rec.Body.String())

		rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/"+name, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var got wireProfile
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		assert.Equal(t, tools, got.Tools)
	}

	for _, harnessName := range []string{"claude", "codex"} {
		rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{
			"name": "bad-tools-" + harnessName, "harness": harnessName, "tools": "ask",
		})
		assert.Equalf(t, http.StatusBadRequest, rec.Code, "%s must reject OpenCode tools; body=%s", harnessName, rec.Body.String())
	}
}

func TestSpawnProfiles_DisabledStateAndRememberedReasonRoundTrip(t *testing.T) {
	f := newFlow(t)
	rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{
		"name": "paused", "disabled": true, "disabled_reason": "Provider quota exhausted until Friday",
	})
	require.Equalf(t, http.StatusCreated, rec.Code, "create body=%s", rec.Body.String())
	var created struct {
		SupportsExplicitDisabled bool        `json:"supports_explicit_disabled"`
		Profile                  wireProfile `json:"profile"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	assert.True(t, created.SupportsExplicitDisabled)
	assert.True(t, created.Profile.Disabled)
	assert.Equal(t, "Provider quota exhausted until Friday", created.Profile.DisabledReason)

	rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/paused", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var got wireProfile
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.True(t, got.Disabled)
	assert.Equal(t, "Provider quota exhausted until Friday", got.DisabledReason)

	rec = profileReq(t, f, http.MethodPatch, "/v1/spawn-profiles/paused", map[string]any{
		"name": "paused", "disabled": false, "disabled_reason": got.DisabledReason,
	})
	require.Equalf(t, http.StatusOK, rec.Code, "enable body=%s", rec.Body.String())
	var patched struct {
		SupportsExplicitDisabled bool        `json:"supports_explicit_disabled"`
		Profile                  wireProfile `json:"profile"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &patched))
	assert.True(t, patched.SupportsExplicitDisabled)
	assert.Equal(t, "paused", patched.Profile.Name)
	assert.False(t, patched.Profile.Disabled)
	assert.Equal(t, "Provider quota exhausted until Friday", patched.Profile.DisabledReason)
	rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/paused", nil)
	got = wireProfile{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.False(t, got.Disabled)
	assert.Equal(t, "Provider quota exhausted until Friday", got.DisabledReason)
}

func TestSpawnProfiles_DisabledRequiresReason(t *testing.T) {
	f := newFlow(t)
	rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{
		"name": "paused", "disabled": true,
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "disabled_reason is required")
}

func TestSpawnProfiles_LegacyReasonInfersDisabledWhenBooleanIsAbsent(t *testing.T) {
	f := newFlow(t)
	rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{
		"name": "legacy-paused", "disabled_reason": "legacy provider outage",
	})
	require.Equalf(t, http.StatusCreated, rec.Code, "create body=%s", rec.Body.String())

	var created struct {
		Profile wireProfile `json:"profile"`
	}
	testharness.DecodeJSON(t, rec, &created)
	assert.True(t, created.Profile.Disabled)

	rec = profileReq(t, f, http.MethodPatch, "/v1/spawn-profiles/legacy-paused", map[string]any{
		"name": "legacy-paused", "disabled_reason": "updated legacy outage",
	})
	require.Equalf(t, http.StatusOK, rec.Code, "patch body=%s", rec.Body.String())
	var patched struct {
		Profile wireProfile `json:"profile"`
	}
	testharness.DecodeJSON(t, rec, &patched)
	assert.True(t, patched.Profile.Disabled)
	assert.Equal(t, "updated legacy outage", patched.Profile.DisabledReason)
}

func TestSpawnProfiles_AliasCRUDAndResolution(t *testing.T) {
	f := newFlow(t)
	rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{
		"name": "gpt5.6-sol-high", "aliases": []string{"codex-reviewer", "cold-reviewer"},
	})
	require.Equalf(t, http.StatusCreated, rec.Code, "create body=%s", rec.Body.String())

	rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/codex-reviewer", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var got wireProfile
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "gpt5.6-sol-high", got.Name)
	assert.Equal(t, []string{"codex-reviewer", "cold-reviewer"}, got.Aliases)

	rec = profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{"name": "codex-reviewer"})
	assert.Equal(t, http.StatusConflict, rec.Code, "an alias reserves the shared handle namespace")

	rec = profileReq(t, f, http.MethodPatch, "/v1/spawn-profiles/codex-reviewer", map[string]any{
		"name": "gpt5.6-sol-high", "aliases": []string{"reviewer"},
	})
	require.Equalf(t, http.StatusOK, rec.Code, "patch through alias body=%s", rec.Body.String())
	assert.Equal(t, http.StatusNotFound, profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/codex-reviewer", nil).Code)
	assert.Equal(t, http.StatusNoContent, profileReq(t, f, http.MethodDelete, "/v1/spawn-profiles/reviewer", nil).Code)
}

// Scenario: create → get → list → patch (rename + remodel) → delete → 404.
func TestSpawnProfiles_CRUDRoundTrip(t *testing.T) {
	f := newFlow(t)

	rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles",
		map[string]any{"name": "alpha", "model": "sonnet", "role": "worker"})
	require.Equalf(t, http.StatusCreated, rec.Code, "create body=%s", rec.Body.String())

	// GET one.
	rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/alpha", nil)
	require.Equalf(t, http.StatusOK, rec.Code, "get body=%s", rec.Body.String())
	var got wireProfile
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "sonnet", got.Model)

	// LIST contains it.
	rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var list []wireProfile
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list, 1)
	assert.Equal(t, "alpha", list[0].Name)

	// PATCH: rename + change model (full-replace semantics).
	rec = profileReq(t, f, http.MethodPatch, "/v1/spawn-profiles/alpha",
		map[string]any{"name": "alpha2", "model": "opus"})
	require.Equalf(t, http.StatusOK, rec.Code, "patch body=%s", rec.Body.String())

	rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/alpha2", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	got = wireProfile{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "opus", got.Model, "patched model")

	// The old name is gone.
	rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/alpha", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code, "old name should 404 after rename")

	// DELETE → 204, then 404.
	rec = profileReq(t, f, http.MethodDelete, "/v1/spawn-profiles/alpha2", nil)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec = profileReq(t, f, http.MethodDelete, "/v1/spawn-profiles/alpha2", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code, "delete of a gone profile is 404")
}

// Scenario (#343): the SAME model string is valid for a Codex profile and
// rejected for a Claude profile, because validation keys on the profile's own
// harness. Likewise a launch field a harness can't take (a Claude profile with
// a sandbox) is rejected at save.
func TestSpawnProfiles_HarnessAwareValidation(t *testing.T) {
	f := newFlow(t)

	// Codex harness validates its own model → accepted.
	rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles",
		map[string]any{"name": "cx", "harness": "codex", "model": "gpt-5-codex", "effort": "high"})
	require.Equalf(t, http.StatusCreated, rec.Code, "codex model on a codex profile body=%s", rec.Body.String())

	// Same model on a blank-harness (→ Claude) profile → 400: the Claude
	// validator rejects an OpenAI model. This is exactly the case the old
	// default_model gate got wrong.
	rec = profileReq(t, f, http.MethodPost, "/v1/spawn-profiles",
		map[string]any{"name": "bad", "model": "gpt-5-codex"})
	assert.Equalf(t, http.StatusBadRequest, rec.Code,
		"a codex model on a Claude profile must 400; body=%s", rec.Body.String())

	// A Claude model on a Claude profile → accepted.
	rec = profileReq(t, f, http.MethodPost, "/v1/spawn-profiles",
		map[string]any{"name": "cc", "harness": "claude", "model": "opus"})
	require.Equalf(t, http.StatusCreated, rec.Code, "claude model on a claude profile body=%s", rec.Body.String())

	// A sandbox mode on a Claude profile → 400 (Claude has no launch sandbox).
	rec = profileReq(t, f, http.MethodPost, "/v1/spawn-profiles",
		map[string]any{"name": "cc-sb", "harness": "claude", "sandbox": "read-only"})
	assert.Equalf(t, http.StatusBadRequest, rec.Code,
		"a sandbox on a Claude profile must 400; body=%s", rec.Body.String())
}

// Scenario: a duplicate name is a 409 — the name is the route key and carries a
// UNIQUE constraint.
func TestSpawnProfiles_NameCollision(t *testing.T) {
	f := newFlow(t)

	require.Equal(t, http.StatusCreated,
		profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{"name": "dup"}).Code)
	rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{"name": "dup"})
	assert.Equalf(t, http.StatusConflict, rec.Code, "duplicate name should 409; body=%s", rec.Body.String())
}

// Scenario: the tri-state toggles round-trip. A toggle set explicitly comes
// back set; an omitted toggle comes back unset (null), distinct from false.
func TestSpawnProfiles_ToggleTristateRoundTrip(t *testing.T) {
	f := newFlow(t)

	// auto_review only validates true on a harness with a guardian (codex).
	rec := profileReq(t, f, http.MethodPost, "/v1/spawn-profiles",
		map[string]any{"name": "tg", "harness": "codex", "auto_review": true, "sync_worktree": false, "fetch_latest_worktree": false})
	require.Equalf(t, http.StatusCreated, rec.Code, "create body=%s", rec.Body.String())

	rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/tg", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var got wireProfile
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.NotNil(t, got.AutoReview, "auto_review was set, must round-trip non-nil")
	assert.True(t, *got.AutoReview, "auto_review true round-trips")
	require.NotNil(t, got.SyncWorktree, "sync_worktree was set false, must round-trip non-nil")
	assert.False(t, *got.SyncWorktree, "sync_worktree false round-trips")
	require.NotNil(t, got.FetchLatestWorktree, "fetch_latest_worktree was set false, must round-trip non-nil")
	assert.False(t, *got.FetchLatestWorktree, "fetch_latest_worktree false round-trips")

	// A profile that omits the toggles reads them back as unset (null).
	require.Equal(t, http.StatusCreated,
		profileReq(t, f, http.MethodPost, "/v1/spawn-profiles", map[string]any{"name": "plain"}).Code)
	rec = profileReq(t, f, http.MethodGet, "/v1/spawn-profiles/plain", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	got = wireProfile{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Nil(t, got.AutoReview, "omitted auto_review stays unset")
	assert.Nil(t, got.SyncWorktree, "omitted sync_worktree stays unset")
	assert.Nil(t, got.FetchLatestWorktree, "omitted fetch_latest_worktree stays unset")
}
