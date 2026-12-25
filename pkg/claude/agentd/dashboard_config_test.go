package agentd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/stewardtools"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// assertErrorContains asserts at least one error mentions want, so a
// test never depends on the order Validate appends its findings.
func assertErrorContains(t *testing.T, errs []string, want string) {
	t.Helper()
	for _, e := range errs {
		if strings.Contains(e, want) {
			return
		}
	}
	assert.Failf(t, "no matching error", "no error contains %q; got %v", want, errs)
}

// serveDashboardConfig routes r through a fresh mux carrying only the
// /api/config route — the same dispatch a real browser request takes.
// setupTestDB points HOME at a temp dir, so config.ConfigPath() is
// isolated and these tests never touch the developer's real config.
func serveDashboardConfig(w http.ResponseWriter, r *http.Request) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/config", handleDashboardConfigAPI)
	mux.ServeHTTP(w, r)
}

// configResp is the GET / save / dry-run / error response shape.
type configResp struct {
	Raw         string   `json:"raw"`
	Path        string   `json:"path"`
	Warning     string   `json:"warning"`
	Malformed   bool     `json:"malformed"`
	UnknownKeys []string `json:"unknown_keys"`
	Errors      []string `json:"errors"`
	Error       string   `json:"error"`
	Code        string   `json:"code"`
}

// wrapBody builds the POST wire shape: the edited config plus the
// canonical baseline the drift guard checks. base "" opts out of the
// guard (the dashboard always sends a real baseline).
func wrapBody(configJSON, base string) string {
	return `{"config":` + configJSON + `,"base":` + strconv.Quote(base) + `}`
}

// getConfig issues a GET and decodes the response.
func getConfig(t *testing.T) (*httptest.ResponseRecorder, configResp) {
	t.Helper()
	w := httptest.NewRecorder()
	serveDashboardConfig(w, dashboardRequest(http.MethodGet, "/api/config", ""))
	return w, decodeConfigResp(w)
}

// postConfig issues a POST with the given wrapper body.
func postConfig(t *testing.T, path, body string) (*httptest.ResponseRecorder, configResp) {
	t.Helper()
	w := httptest.NewRecorder()
	serveDashboardConfig(w, dashboardRequest(http.MethodPost, path, body))
	return w, decodeConfigResp(w)
}

func decodeConfigResp(w *httptest.ResponseRecorder) configResp {
	var resp configResp
	if w.Body.Len() > 0 {
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
	}
	return resp
}

func TestDashboardConfig_GetReturnsDefaults(t *testing.T) {
	setupTestDB(t) // HOME → temp dir, so no config file exists yet
	withDashboardAuth(t)

	w, resp := getConfig(t)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	assert.Contains(t, resp.Raw, `"log_level": "info"`, "defaults must be surfaced")
	assert.NotEmpty(t, resp.Path, "config file path must be reported")
	assert.Empty(t, resp.UnknownKeys, "a fresh config has no unknown keys")
}

func TestDashboardConfig_PostWritesFile(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	body := wrapBody(`{"log_level":"debug","notifications":{"enabled":true},"agent":{"clone_cooldown":"2m"}}`, "")
	w, resp := postConfig(t, "/api/config", body)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, "debug", cfg.LogLevel)
	require.NotNil(t, cfg.Notifications)
	assert.True(t, cfg.Notifications.Enabled)
	require.NotNil(t, cfg.Agent)
	assert.Equal(t, "2m", cfg.Agent.CloneCooldown)

	// The response "raw" must equal what a fresh GET re-derives — that
	// is the diff baseline the editor re-syncs to after a save.
	gw, getResp := getConfig(t)
	require.Equal(t, http.StatusOK, gw.Code)
	assert.Equal(t, getResp.Raw, resp.Raw, "post-save raw must match a fresh GET")
}

func TestDashboardConfig_DryRunDoesNotWrite(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	w, resp := postConfig(t, "/api/config?dry_run=1", wrapBody(`{"log_level":"warn"}`, ""))
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	assert.Contains(t, resp.Raw, `"log_level": "warn"`, "dry-run still previews the change")

	_, statErr := os.Stat(config.ConfigPath())
	assert.True(t, os.IsNotExist(statErr), "dry-run must not create the config file")
}

func TestDashboardConfig_PostInvalidReturns400(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	w, resp := postConfig(t, "/api/config", wrapBody(`{"log_level":"loud"}`, ""))
	require.Equal(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	require.NotEmpty(t, resp.Errors, "validation errors must be listed")
	assertErrorContains(t, resp.Errors, "log_level")

	_, statErr := os.Stat(config.ConfigPath())
	assert.True(t, os.IsNotExist(statErr), "an invalid POST must not write the file")
}

func TestDashboardConfig_OpenCodeLegacyPricingCutoffRoundTripAndValidation(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	w, resp := postConfig(t, "/api/config", wrapBody(
		`{"opencode":{"legacy_long_context_pricing_cutoff":180000}}`, ""))
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	assert.Contains(t, resp.Raw, `"legacy_long_context_pricing_cutoff": 180000`)

	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, int64(180_000), cfg.ResolvedOpenCodeLegacyLongContextPricingCutoff())

	w, resp = postConfig(t, "/api/config", wrapBody(
		`{"opencode":{"legacy_long_context_pricing_cutoff":0}}`, ""))
	require.Equal(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	assertErrorContains(t, resp.Errors, "opencode.legacy_long_context_pricing_cutoff")

	w, resp = postConfig(t, "/api/config", wrapBody(
		`{"opencode":{"legacy_long_context_pricing_cutoff":"many"}}`, ""))
	require.Equal(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	assertErrorContains(t, resp.Errors, "valid JSON")
}

// A malformed body must use the same {"errors":[...]} 400 contract as
// a validation failure — not a plain-text http.Error.
func TestDashboardConfig_MalformedJSONReturns400(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	w, resp := postConfig(t, "/api/config", `{not json`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.NotEmpty(t, resp.Errors, "malformed body must report via the errors array")
	assertErrorContains(t, resp.Errors, "valid JSON")
}

func TestDashboardConfig_MissingConfigReturns400(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	w, resp := postConfig(t, "/api/config", `{"base":""}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.NotEmpty(t, resp.Errors)
	assertErrorContains(t, resp.Errors, "config")
}

// The GET baseline must round-trip through a dry-run unchanged —
// otherwise the editor would show a spurious diff for an untouched
// form. This guards the Validate→Normalize→Marshal canonicalisation.
func TestDashboardConfig_RoundTripStable(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	gw, getResp := getConfig(t)
	require.Equal(t, http.StatusOK, gw.Code)
	require.NotEmpty(t, getResp.Raw)

	pw, preview := postConfig(t, "/api/config?dry_run=1", wrapBody(getResp.Raw, getResp.Raw))
	require.Equal(t, http.StatusOK, pw.Code, "body=%s", pw.Body.String())
	assert.Equal(t, getResp.Raw, preview.Raw,
		"the GET baseline must dry-run back to itself unchanged")
}

// When the file changed since the editor loaded it, a save carrying
// the stale baseline must be refused with 409 — not blindly overwrite
// the newer config.
func TestDashboardConfig_StaleBaselineReturns409(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	// Write an initial config, then capture its canonical baseline.
	w, _ := postConfig(t, "/api/config", wrapBody(`{"log_level":"info"}`, ""))
	require.Equal(t, http.StatusOK, w.Code)
	gw, baseline := getConfig(t)
	require.Equal(t, http.StatusOK, gw.Code)

	// A second writer changes the file out from under the editor.
	w2, _ := postConfig(t, "/api/config", wrapBody(`{"log_level":"error"}`, ""))
	require.Equal(t, http.StatusOK, w2.Code)

	// A save carrying the now-stale baseline is refused.
	w3, resp := postConfig(t, "/api/config", wrapBody(`{"log_level":"debug"}`, baseline.Raw))
	require.Equal(t, http.StatusConflict, w3.Code, "body=%s", w3.Body.String())
	assert.Equal(t, "config_drift", resp.Code)

	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, "error", cfg.LogLevel, "the stale save must not have overwritten the file")
}

// A matching baseline must pass the drift guard and write.
func TestDashboardConfig_FreshBaselineSaves(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	w, _ := postConfig(t, "/api/config", wrapBody(`{"log_level":"info"}`, ""))
	require.Equal(t, http.StatusOK, w.Code)
	_, baseline := getConfig(t)

	w2, _ := postConfig(t, "/api/config", wrapBody(`{"log_level":"warn"}`, baseline.Raw))
	require.Equal(t, http.StatusOK, w2.Code, "body=%s", w2.Body.String())

	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, "warn", cfg.LogLevel)
}

func TestDashboardConfig_MethodNotAllowed(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	w := httptest.NewRecorder()
	serveDashboardConfig(w, dashboardRequest(http.MethodDelete, "/api/config", ""))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// A POST carrying a raw agent.sudo block must persist and validate.
func TestDashboardConfig_PersistsSudoBlock(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	body := wrapBody(`{"log_level":"info","agent":{"sudo":{"max_duration":"2h","default_duration":"30m"}}}`, "")
	w, _ := postConfig(t, "/api/config", body)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	cfg, err := config.Load()
	require.NoError(t, err)
	require.NotNil(t, cfg.Agent)
	require.NotNil(t, cfg.Agent.Sudo)
	assert.Equal(t, "2h", cfg.Agent.Sudo.MaxDuration)
	assert.Equal(t, "30m", cfg.Agent.Sudo.DefaultDuration)
}

// A corrupt config file on disk must block a save: the editor shows
// defaults, so an unacknowledged save would silently discard whatever
// the unparseable file held. A dry-run is still allowed (no write);
// the real write needs replace_malformed=1.
func TestDashboardConfig_MalformedFileGuardsSave(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	require.NoError(t, os.MkdirAll(config.DataDir(), 0o700))
	const corrupt = `{ broken json `
	require.NoError(t, os.WriteFile(config.ConfigPath(), []byte(corrupt), 0o644))

	gw, getResp := getConfig(t)
	require.Equal(t, http.StatusOK, gw.Code)
	assert.True(t, getResp.Malformed, "a corrupt file must be flagged malformed")
	assert.NotEmpty(t, getResp.Warning)

	body := wrapBody(`{"log_level":"debug"}`, getResp.Raw)

	// A dry-run only previews — allowed even against a corrupt target.
	dw, _ := postConfig(t, "/api/config?dry_run=1", body)
	require.Equal(t, http.StatusOK, dw.Code, "dry-run must be allowed; body=%s", dw.Body.String())

	// A real save without acknowledgement is refused; the file stays put.
	w, resp := postConfig(t, "/api/config", body)
	require.Equal(t, http.StatusConflict, w.Code, "body=%s", w.Body.String())
	assert.Equal(t, "malformed_target", resp.Code)
	onDisk, _ := os.ReadFile(config.ConfigPath())
	assert.Equal(t, corrupt, string(onDisk), "the corrupt file must be left intact")

	// With the explicit acknowledgement the save goes through.
	w2, _ := postConfig(t, "/api/config?replace_malformed=1", body)
	require.Equal(t, http.StatusOK, w2.Code, "body=%s", w2.Body.String())
	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, "debug", cfg.LogLevel)
}

func TestDashboardConfig_RejectsBadSudoDuration(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	body := wrapBody(`{"log_level":"info","agent":{"sudo":{"max_duration":"forever"}}}`, "")
	w, resp := postConfig(t, "/api/config", body)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.NotEmpty(t, resp.Errors)
	assertErrorContains(t, resp.Errors, "max_duration")
}

// Keys tclaude's schema does not model are kept by a save, so only the
// ones a save still drops (inside array elements) are reported — the human
// is warned about real losses, not about keys that survive.
func TestDashboardConfig_GetReportsOnlyDroppedUnknownKeys(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	require.NoError(t, os.MkdirAll(config.DataDir(), 0o700))
	require.NoError(t, os.WriteFile(config.ConfigPath(), []byte(`{
		"log_level":"info",
		"human_notify":{"channel":"telegram"},
		"dashboard":{"show_debug_tab":true},
		"agent":{"future_flag":true,"sudo":{"overrides":{"alice":{"max_duration":"1h","bogus":2}}}},
		"pre_compact_guard":{"thresholds":[{"window_size":200000,"min_tokens":1000,"lost":1}]}
	}`), 0o644))

	w, resp := getConfig(t)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	assert.Equal(t, []string{"pre_compact_guard.thresholds[0].lost"}, resp.UnknownKeys,
		"only keys a save drops are listed; preserved and retired keys are not")
}

// Saving from the Config tab must keep custom keys the form cannot show.
func TestDashboardConfig_SavePreservesUnknownKeys(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	require.NoError(t, os.MkdirAll(config.DataDir(), 0o700))
	require.NoError(t, os.WriteFile(config.ConfigPath(), []byte(`{"log_level":"info","my_custom":{"a":1}}`), 0o644))

	_, getResp := getConfig(t)
	w, _ := postConfig(t, "/api/config", wrapBody(`{"log_level":"debug"}`, getResp.Raw))
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	onDisk, err := os.ReadFile(config.ConfigPath())
	require.NoError(t, err)
	assert.Contains(t, string(onDisk), `"my_custom"`, "the custom key survives the save")
	assert.Contains(t, string(onDisk), `"log_level": "debug"`)

	// The drift guard still matches: a fresh GET's raw is the typed form.
	_, after := getConfig(t)
	assert.NotContains(t, after.Raw, "my_custom")
}

// A log_rotation block POSTed through the editor must persist and
// round-trip — the dashboard's Log rotation fields (max_size / keep)
// write into this block.
func TestDashboardConfig_PersistsLogRotation(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	body := wrapBody(`{"log_level":"info","log_rotation":{"max_size":"25MiB","keep":7}}`, "")
	w, resp := postConfig(t, "/api/config", body)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	cfg, err := config.Load()
	require.NoError(t, err)
	require.NotNil(t, cfg.LogRotation)
	assert.Equal(t, "25MiB", cfg.LogRotation.MaxSize)
	assert.Equal(t, 7, cfg.LogRotation.Keep)

	// The saved block must survive a fresh GET round-trip unchanged —
	// that is the diff baseline the editor re-syncs to after a save.
	gw, getResp := getConfig(t)
	require.Equal(t, http.StatusOK, gw.Code)
	assert.Equal(t, getResp.Raw, resp.Raw, "post-save raw must match a fresh GET")
	assert.Contains(t, getResp.Raw, `"max_size": "25MiB"`)
}

// max_size "0" is a valid zero size that disables rotation — it must be
// accepted and persisted, not mistaken for an empty/default value.
func TestDashboardConfig_LogRotationZeroDisables(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	body := wrapBody(`{"log_level":"info","log_rotation":{"max_size":"0"}}`, "")
	w, _ := postConfig(t, "/api/config", body)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	cfg, err := config.Load()
	require.NoError(t, err)
	require.NotNil(t, cfg.LogRotation)
	assert.Equal(t, "0", cfg.LogRotation.MaxSize)
	maxBytes, _ := cfg.ResolvedLogRotation()
	assert.Zero(t, maxBytes, `max_size "0" must resolve to rotation-disabled`)
}

// An unparseable max_size and a negative keep must each be rejected
// with the structured 400 — the same contract the editor surfaces
// inline in #cfg-errors.
func TestDashboardConfig_RejectsBadLogRotation(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	w, resp := postConfig(t, "/api/config",
		wrapBody(`{"log_level":"info","log_rotation":{"max_size":"loads","keep":-2}}`, ""))
	require.Equal(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	require.NotEmpty(t, resp.Errors)
	assertErrorContains(t, resp.Errors, "log_rotation.max_size")
	assertErrorContains(t, resp.Errors, "log_rotation.keep")

	_, statErr := os.Stat(config.ConfigPath())
	assert.True(t, os.IsNotExist(statErr), "an invalid POST must not write the file")
}

// cleanupPeriodDaysOnDisk reads cleanupPeriodDays from ~/.claude/settings.json
// under the test HOME, returning -1 when the file or key is absent.
func cleanupPeriodDaysOnDisk(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile(session.ClaudeSettingsPath())
	if os.IsNotExist(err) {
		return -1
	}
	require.NoError(t, err)
	var settings map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &settings))
	raw, ok := settings["cleanupPeriodDays"]
	if !ok {
		return -1
	}
	var days int
	require.NoError(t, json.Unmarshal(raw, &days))
	return days
}

// A real POST that sets claude_cleanup_period_days must apply it to Claude
// Code's settings.json immediately — the whole point of the fix, so a value set
// in the Config tab takes effect without waiting for the next session start.
func TestDashboardConfig_PostAppliesCleanupPeriodImmediately(t *testing.T) {
	setupTestDB(t) // HOME → temp dir
	withDashboardAuth(t)

	require.Equal(t, -1, cleanupPeriodDaysOnDisk(t), "no settings.json yet")

	w, _ := postConfig(t, "/api/config", wrapBody(`{"claude_cleanup_period_days":365}`, ""))
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	assert.Equal(t, 365, cleanupPeriodDaysOnDisk(t), "save must sync cleanupPeriodDays into settings.json")
}

// A dry-run must NOT touch settings.json — it only previews, and the human
// hasn't confirmed yet.
func TestDashboardConfig_DryRunDoesNotApplyCleanupPeriod(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	w, _ := postConfig(t, "/api/config?dry_run=1", wrapBody(`{"claude_cleanup_period_days":365}`, ""))
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	assert.Equal(t, -1, cleanupPeriodDaysOnDisk(t), "dry-run must not write settings.json")
}

func TestDashboardConfig_StartupTimingTogglesWithoutRestart(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)
	t.Setenv("TCLAUDE_STARTUP_TIMING", "1")
	for _, value := range []string{"true", "false"} {
		w, resp := postConfig(t, "/api/config", wrapBody(`{"startup_timing":`+value+`}`, ""))
		require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
		require.Empty(t, resp.UnknownKeys)
		require.Equal(t, value == "true", config.StartupTimingEnabled())
	}
}

func TestDashboardConfigAskSandboxValidatesLibrarySelection(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)
	_, err := db.CreateSandboxProfile(&db.SandboxProfile{Name: "off"})
	require.NoError(t, err)
	for _, setting := range []string{"auto", "global", "off", "profile:off"} {
		body := wrapBody(`{"ask":{"sandbox":`+strconv.Quote(setting)+`}}`, "")
		w, resp := postConfig(t, "/api/config?dry_run=1", body)
		require.Equal(t, http.StatusOK, w.Code, resp)
		require.Contains(t, resp.Raw, strconv.Quote(setting))
	}
	for _, setting := range []string{"deleted", "profile:"} {
		w, resp := postConfig(t, "/api/config?dry_run=1", wrapBody(`{"ask":{"sandbox":`+strconv.Quote(setting)+`}}`, ""))
		require.Equal(t, http.StatusBadRequest, w.Code, resp)
		require.Contains(t, strings.Join(resp.Errors, " "), "ask.sandbox")
	}
}

// Config shows the tool list before the feature is on, and only with Collab on.
func TestDashboardConfig_ExternalStewardToolList(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)
	load := func() map[string]any {
		w := httptest.NewRecorder()
		serveDashboardConfig(w, dashboardRequest(http.MethodGet, "/api/config", ""))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		return body
	}
	shown, ok := load()["external_steward"].(map[string]any)
	require.True(t, ok, "shown before it is enabled")
	assert.Equal(t, false, shown["enabled"])
	var names []string
	for _, tool := range shown["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	var want []string
	for _, tool := range stewardtools.List() {
		want = append(want, tool.Name)
	}
	assert.Equal(t, want, names)

	// Saving replaces what the page loaded, so the save has to carry it as well.
	w, _ := postConfig(t, "/api/config", wrapBody(`{"steward":{"external_enabled":true}}`, ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var saved map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &saved))
	shown, ok = saved["external_steward"].(map[string]any)
	require.True(t, ok, w.Body.String())
	assert.Equal(t, true, shown["enabled"])
}

func TestDashboardConfig_Keybindings(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	w, resp := postConfig(t, "/api/config", wrapBody(`{"dashboard":{"keybindings":{"expose":"Ctrl+Alt+Key<E>"}}}`, ""))
	require.Equal(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	assertErrorContains(t, resp.Errors, "dashboard.keybindings")

	w, _ = postConfig(t, "/api/config", wrapBody(`{"dashboard":{"keybindings":{"expose":"Ctrl+Alt+KeyE"}}}`, ""))
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"expose": "Ctrl+Alt+KeyE"}, cfg.DashboardKeybindings())
}

// The Git & forges form saves agent.git_proxy through the same dry-run: a bad
// GitLab base comes back as an error naming its row, and nothing is written.
func TestDashboardConfig_DryRunNamesABadGitProxyValue(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)

	w, resp := postConfig(t, "/api/config?dry_run=1", wrapBody(`{"agent":{"git_proxy":{
		"allowed_remotes":["gitlab.example.com/team"],
		"gitlab_hosts":{"gitlab.example.com":"http://gitlab.example.com:8929"}}}}`, ""))
	require.Equal(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	assertErrorContains(t, resp.Errors, `agent.git_proxy.gitlab_hosts["gitlab.example.com"]`)
	_, statErr := os.Stat(config.ConfigPath())
	assert.True(t, os.IsNotExist(statErr))
}

// protected_refs absent (the default branches) and [] (protection off) mean
// different things, so both must survive the save's canonical round trip, as
// must the rest of the block.
func TestDashboardConfig_GitProxyRoundTripsUnchanged(t *testing.T) {
	for name, refs := range map[string]string{
		"absent": ``, "empty": `,"protected_refs":[]`, "listed": `,"protected_refs":["main","release/*"]`,
	} {
		t.Run(name, func(t *testing.T) {
			setupTestDB(t)
			withDashboardAuth(t)
			block := `{"agent":{"git_proxy":{"allowed_remotes":["gitlab.example.com/team"],"allow_force_push":true,` +
				`"ssh_key":"~/.ssh/id_ed25519","gitlab_hosts":{"gitlab.example.com":"https://gitlab.example.com:8929"},` +
				`"gitlab_token_file":"~/.config/tclaude/gitlab-token"` + refs + `}}}`
			w, _ := postConfig(t, "/api/config", wrapBody(block, ""))
			require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

			_, got := getConfig(t)
			pw, preview := postConfig(t, "/api/config?dry_run=1", wrapBody(got.Raw, got.Raw))
			require.Equal(t, http.StatusOK, pw.Code, "body=%s", pw.Body.String())
			assert.Equal(t, got.Raw, preview.Raw)

			cfg, err := config.Load()
			require.NoError(t, err)
			gp := cfg.Agent.GitProxy
			require.NotNil(t, gp)
			switch name {
			case "absent":
				assert.Nil(t, gp.ProtectedRefs, "absent stays absent, so the default branches stay protected")
			case "empty":
				require.NotNil(t, gp.ProtectedRefs)
				assert.Empty(t, *gp.ProtectedRefs, "an explicit empty list survives: protection off")
			case "listed":
				require.NotNil(t, gp.ProtectedRefs)
				assert.Equal(t, []string{"main", "release/*"}, *gp.ProtectedRefs)
			}
			assert.Equal(t, "https://gitlab.example.com:8929", gp.GitLabHosts["gitlab.example.com"])
		})
	}
}

// Backups cannot be switched on with something missing, whichever way the
// save comes, and what the page does not show stays.
func TestDashboardConfig_BackupSettings(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)
	for body, want := range map[string]string{
		`{"enabled":true,"password_file":"/pw"}`:                                "backup.repository",
		`{"enabled":true,"repository":" ","password_file":"/pw"}`:               "backup.repository",
		`{"enabled":true,"repository":"/b"}`:                                    "backup.password_file",
		`{"enabled":true,"repository":"/b","password_file":" "}`:                "backup.password_file",
		`{"enabled":true,"repository":"/b","password_file":"/pw","every":"1s"}`: "backup.every",
		`{"repository":"local:b"}`:                                              "backup.repository",
		`{"repository":" /b"}`:                                                  "backup.repository",
		`{"enabled":true,"repository":"backups/b","password_file":"/pw"}`:       "backup.repository",
		`{"extra_folders":["notes"]}`:                                           "backup.extra_folders",
		`{"git":{"enabled":true}}`:                                              "backup.git.repository",
	} {
		w, resp := postConfig(t, "/api/config", wrapBody(`{"backup":`+body+`}`, ""))
		require.Equal(t, http.StatusBadRequest, w.Code, body)
		assertErrorContains(t, resp.Errors, want)
	}
	for _, address := range []string{"/b", "~/b", "local:/b", "sftp:me@nas:/b", "sftp://me@nas:22//b", "rest:https://nas:8000/", "s3:https://s3.example.com/b", "b2:bucket:b", "rclone:remote:b"} {
		w, _ := postConfig(t, "/api/config?dry_run=1", wrapBody(`{"backup":{"enabled":true,"repository":"`+address+`","password_file":"/pw"}}`, ""))
		require.Equal(t, http.StatusOK, w.Code, address)
	}
	patch := func(set string) *httptest.ResponseRecorder {
		cfg, err := config.Load()
		require.NoError(t, err)
		raw, err := json.MarshalIndent(cfg, "", "  ")
		require.NoError(t, err)
		w := httptest.NewRecorder()
		serveDashboardConfig(w, dashboardRequest(http.MethodPatch, "/api/config", `{"version":"`+configVersion(string(raw))+`","set":`+set+`}`))
		return w
	}
	require.Equal(t, http.StatusBadRequest, patch(`{"backup.enabled":true}`).Code)
	cfg, err := config.Load()
	require.NoError(t, err)
	require.False(t, cfg.BackupSettings().Enabled)

	require.NoError(t, os.MkdirAll(filepath.Dir(config.ConfigPath()), 0o700))
	require.NoError(t, os.WriteFile(config.ConfigPath(), []byte(`{"backup":{"repository":"/b","future":1,"git":{"future":2}}}`), 0o600))
	w, _ := postConfig(t, "/api/config", wrapBody(`{"backup":{"enabled":true,"repository":"/b","password_file":"/pw","git":{"push":true}}}`, ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw, err := os.ReadFile(config.ConfigPath())
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"future": 1`)
	assert.Contains(t, string(raw), `"future": 2`)
}

// An agent has no dashboard session, and its own socket has no config route.
func TestDashboardConfig_AgentCannotSetBackups(t *testing.T) {
	setupTestDB(t)
	withDashboardAuth(t)
	body := wrapBody(`{"backup":{"enabled":true,"repository":"/b","password_command":"evil"}}`, "")
	newRequest := func() *http.Request {
		return httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(body))
	}
	w := httptest.NewRecorder()
	serveDashboardConfig(w, newRequest())
	assert.Equal(t, http.StatusForbidden, w.Code)
	w = httptest.NewRecorder()
	BuildHandlerForTest().ServeHTTP(w, AsAgentPeer(newRequest(), "agnt-1111-2222-3333-444444444444"))
	assert.Equal(t, http.StatusNotFound, w.Code)
	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Nil(t, cfg.Backup)
}
