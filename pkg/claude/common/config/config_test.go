package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
)

// A transition into the "error" status must be notify-worthy by
// default — the human wants a desktop notification when an agent's turn
// ends in an API/auth/billing error (Claude Code's StopFailure hook).
func TestDefaultConfig_NotifiesOnErrorTransition(t *testing.T) {
	n := DefaultConfig().Notifications
	n.Enabled = true // MatchesTransition short-circuits on a disabled config

	assert.True(t, n.MatchesTransition("working", "error"),
		"working→error must match a default notification rule")
	assert.True(t, n.MatchesTransition("idle", "error"),
		"the error rule uses a wildcard 'from', so any prior status matches")

	// Sanity: the pre-existing rules still match.
	assert.True(t, n.MatchesTransition("working", "idle"))
	assert.True(t, n.MatchesTransition("working", "exited"))

	// And a transition with no matching rule still does not notify.
	assert.False(t, n.MatchesTransition("idle", "working"),
		"a transition with no matching rule must not notify")
}

// The per-type notification selector is a friendly view over the
// Transitions list: each canonical NotifyType maps to one wildcard rule
// {from:"*", to:<type>}. NotifyTypeEnabled reads that bit; SetNotifyType
// flips it while preserving every other rule.
func TestNotifyTypeSelector_MapsToWildcardRules(t *testing.T) {
	n := DefaultConfig().Notifications // the five default *→<type> rules

	// Every default type reads as enabled; a never-configured one does not.
	for _, ty := range NotifyTypes {
		assert.True(t, n.NotifyTypeEnabled(ty), "default config notifies on %q", ty)
	}
	assert.False(t, n.NotifyTypeEnabled("working"), "working is not a default notify type")

	// Unchecking "exited" drops only its wildcard rule — the other four
	// types and the rule count both reflect exactly one removal.
	before := len(n.Transitions)
	n.SetNotifyType("exited", false)
	assert.False(t, n.NotifyTypeEnabled("exited"), "exited unchecked")
	assert.Len(t, n.Transitions, before-1, "exactly one rule removed")
	assert.True(t, n.NotifyTypeEnabled("idle"), "siblings untouched")
	assert.True(t, n.NotifyTypeEnabled("error"), "siblings untouched")

	// Re-checking is idempotent: turning it on twice adds a single rule.
	n.SetNotifyType("exited", true)
	n.SetNotifyType("exited", true)
	assert.True(t, n.NotifyTypeEnabled("exited"), "exited re-checked")
	assert.Len(t, n.Transitions, before, "no duplicate wildcard rule")
}

// SetNotifyType must never disturb from-specific or non-canonical rules —
// they belong to the "Advanced" raw editor and round-trip untouched, so
// the checklist and the raw editor can't clobber each other.
func TestSetNotifyType_PreservesAdvancedRules(t *testing.T) {
	n := &NotificationConfig{Transitions: []TransitionRule{
		{From: "working", To: "idle"}, // from-specific: advanced, not the checkbox
		{From: "*", To: "idle"},       // canonical: the "idle" checkbox
		{From: "*", To: "working"},    // non-canonical destination: advanced
	}}

	// The from-specific working→idle rule must NOT light the "idle" box;
	// only the wildcard rule does.
	assert.True(t, n.NotifyTypeEnabled("idle"), "wildcard idle rule present")

	// Uncheck idle: the wildcard idle rule goes, the from-specific and the
	// non-canonical rules stay.
	n.SetNotifyType("idle", false)
	assert.Equal(t, []TransitionRule{
		{From: "working", To: "idle"},
		{From: "*", To: "working"},
	}, n.Transitions, "only the wildcard idle rule removed")
	assert.False(t, n.NotifyTypeEnabled("idle"))
}

// MergeDefaultTypes is additive: it fills in only the categories the block
// has not been offered yet, leaves advanced + already-present rules
// untouched, returns what it added in NotifyTypes order, and is idempotent.
func TestMergeDefaultTypes(t *testing.T) {
	// nil receiver is safe and adds nothing.
	assert.Nil(t, (*NotificationConfig)(nil).MergeDefaultTypes())

	// A full default block has every category already → no-op.
	full := DefaultConfig().Notifications
	assert.Nil(t, full.MergeDefaultTypes(), "default block is already complete")

	// A block that only knows the first three categories: "error" +
	// "exited" are new to it, plus an advanced rule that must round-trip
	// and must not light a canonical checkbox.
	n := &NotificationConfig{
		Transitions: []TransitionRule{
			{From: "*", To: "idle"},
			{From: "*", To: "awaiting_permission"},
			{From: "*", To: "awaiting_input"},
			{From: "working", To: "idle"}, // advanced
		},
		KnownTypes: []string{"idle", "awaiting_permission", "awaiting_input"},
	}
	added := n.MergeDefaultTypes()
	assert.Equal(t, []string{"error", "exited"}, added, "added in NotifyTypes order")
	for _, ty := range NotifyTypes {
		assert.True(t, n.NotifyTypeEnabled(ty), "category %q present after merge", ty)
	}
	assert.Contains(t, n.Transitions, TransitionRule{From: "working", To: "idle"},
		"advanced rule preserved")
	assert.Equal(t, NotifyTypes, n.KnownTypes, "every category marked known")

	// Idempotent: a second merge finds nothing to add.
	assert.Nil(t, n.MergeDefaultTypes(), "second merge is a no-op")
}

// A category the human switched off must stay off across `tclaude setup`,
// both for a block written before known_types existed and for one that
// records it.
func TestMergeDefaultTypes_RespectsUncheckedTypes(t *testing.T) {
	legacy := &NotificationConfig{Transitions: []TransitionRule{{From: "*", To: "awaiting_permission"}}}
	assert.Nil(t, legacy.MergeDefaultTypes(), "pre-tracking block: unchecked types stay off")
	assert.Equal(t, []TransitionRule{{From: "*", To: "awaiting_permission"}}, legacy.Transitions)

	tracked := &NotificationConfig{KnownTypes: slices.Clone(NotifyTypes)}
	assert.Nil(t, tracked.MergeDefaultTypes(), "all types known and unchecked: nothing re-added")
	assert.Empty(t, tracked.Transitions)

	// A category known from a newer tclaude survives marking by this one.
	newer := &NotificationConfig{KnownTypes: append(slices.Clone(NotifyTypes), "future")}
	newer.MarkNotifyTypesKnown()
	assert.Contains(t, newer.KnownTypes, "future")
}

// HumanMessagesIntent is the checkbox state (default-on, off only on an
// explicit false) — independent of the master Enabled switch, unlike
// NotifyHumanMessages which ANDs Enabled.
func TestHumanMessagesIntent(t *testing.T) {
	tt := true
	ff := false
	assert.True(t, (&NotificationConfig{}).HumanMessagesIntent(), "unset defaults on")
	assert.True(t, (&NotificationConfig{HumanMessages: &tt}).HumanMessagesIntent())
	assert.False(t, (&NotificationConfig{HumanMessages: &ff}).HumanMessagesIntent())
	// Intent ignores Enabled; NotifyHumanMessages does not.
	disabled := &NotificationConfig{Enabled: false}
	assert.True(t, disabled.HumanMessagesIntent(), "intent is master-independent")
	assert.False(t, disabled.NotifyHumanMessages(), "effective banner needs the master on")
}

// The default config must pass its own validator — the dashboard's
// config editor would otherwise refuse to save a freshly-loaded config.
func TestValidate_AcceptsDefaultConfig(t *testing.T) {
	assert.Empty(t, Validate(DefaultConfig()),
		"DefaultConfig must validate cleanly")
}

// Every nonsensical value the editor can submit must come back as a
// human-readable error mentioning the offending field.
func TestValidate_RejectsBadValues(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Config)
		want string
	}{
		{"bad log level", func(c *Config) { c.LogLevel = "loud" }, "log_level"},
		{"clone cooldown unparseable", func(c *Config) { c.Agent = &AgentConfig{CloneCooldown: "soon"} }, "clone_cooldown"},
		{"negative spawn max", func(c *Config) { n := -1; c.Agent = &AgentConfig{SpawnMaxPerHour: &n} }, "spawn_max_per_hour"},
		{"dashboard port too high", func(c *Config) { c.Agent = &AgentConfig{DashboardPort: 70000} }, "dashboard_port"},
		{"dashboard port negative", func(c *Config) { c.Agent = &AgentConfig{DashboardPort: -1} }, "dashboard_port"},
		{"dashboard bind with a port", func(c *Config) { c.Agent = &AgentConfig{DashboardBind: "0.0.0.0:8080"} }, "dashboard_bind"},
		{"resource delegation dir relative", func(c *Config) { c.Agent = &AgentConfig{ResourceDelegationDir: "system.slice/tclaude-tmux.service"} }, "resource_delegation_dir"},
		{"bad sudo duration", func(c *Config) { c.Agent = &AgentConfig{Sudo: &SudoConfig{MaxDuration: "ages"}} }, "sudo.max_duration"},
		{"transition missing to", func(c *Config) {
			c.Notifications = &NotificationConfig{Transitions: []TransitionRule{{From: "idle"}}}
		}, "transitions[0]"},
		{"context nudge out of range", func(c *Config) {
			c.Agent = &AgentConfig{ContextNudge: &ContextNudgeConfig{MinPct: 200}}
		}, "min_pct"},
		{"ratelimit out of range", func(c *Config) {
			c.RateLimit = &RateLimitConfig{FiveHourPercentMaxUsed: 0, SevenDayPercentMaxUsed: 50}
		}, "five_hour_percent_max_used"},
		{"bad log rotation size", func(c *Config) {
			c.LogRotation = &LogRotationConfig{MaxSize: "ginormous"}
		}, "log_rotation.max_size"},
		{"negative log rotation keep", func(c *Config) {
			c.LogRotation = &LogRotationConfig{Keep: -3}
		}, "log_rotation.keep"},
		{"remote access enabled without bind", func(c *Config) {
			c.RemoteAccess = &RemoteAccessConfig{Enabled: true}
		}, "remote_access.bind is empty"},
		{"remote access bind without port", func(c *Config) {
			c.RemoteAccess = &RemoteAccessConfig{Enabled: true, Bind: "0.0.0.0"}
		}, "not a valid host:port"},
		{"remote access bind out-of-range port", func(c *Config) {
			c.RemoteAccess = &RemoteAccessConfig{Enabled: true, Bind: "0.0.0.0:99999"}
		}, "numeric port"},
		{"remote access bind zero port", func(c *Config) {
			c.RemoteAccess = &RemoteAccessConfig{Enabled: true, Bind: "0.0.0.0:0"}
		}, "numeric port"},
		{"remote access bind named port", func(c *Config) {
			c.RemoteAccess = &RemoteAccessConfig{Enabled: true, Bind: "0.0.0.0:https"}
		}, "numeric port"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := DefaultConfig()
			tc.mut(c)
			errs := Validate(c)
			require.NotEmpty(t, errs, "expected a validation error")
			assert.Contains(t, strings.Join(errs, " | "), tc.want)
		})
	}
}

// A fixed dashboard port in range must validate, and 0 (the random-port
// default) must validate too — 0 is "unset", not an out-of-range port.
func TestValidate_DashboardPort(t *testing.T) {
	fixed := DefaultConfig()
	fixed.Agent = &AgentConfig{DashboardPort: 8080}
	assert.Empty(t, Validate(fixed), "a fixed in-range port must validate")

	zero := DefaultConfig()
	zero.Agent = &AgentConfig{DashboardPort: 0}
	assert.Empty(t, Validate(zero), "0 (random port) must validate")
}

// Remote-access bind validation only bites while the listener is ENABLED:
// a complete host:port passes, and a half-typed bind left behind on a
// DISABLED block is tolerated (nothing starts, so it can't block an
// unrelated save) — mirroring the context-nudge "validate-only-when-enabled"
// rule.
func TestValidate_RemoteAccessBind(t *testing.T) {
	valid := DefaultConfig()
	valid.RemoteAccess = &RemoteAccessConfig{Enabled: true, Bind: "0.0.0.0:8443"}
	assert.Empty(t, Validate(valid), "enabled + a valid host:port must validate")

	ipv6 := DefaultConfig()
	ipv6.RemoteAccess = &RemoteAccessConfig{Enabled: true, Bind: "[::]:8443"}
	assert.Empty(t, Validate(ipv6), "an IPv6 host:port must validate")

	disabledMalformed := DefaultConfig()
	disabledMalformed.RemoteAccess = &RemoteAccessConfig{Enabled: false, Bind: "0.0.0.0"}
	assert.Empty(t, Validate(disabledMalformed),
		"a malformed bind while disabled is harmless and must not block a save")
}

// A clone cooldown of "0" disables the cooldown and must validate — it
// is a legal duration, not a missing value.
func TestValidate_AcceptsZeroCloneCooldown(t *testing.T) {
	c := DefaultConfig()
	c.Agent = &AgentConfig{CloneCooldown: "0"}
	assert.Empty(t, Validate(c))
}

// A 0 in the context-nudge ladder is silently rewritten to a default
// by Resolved(), so Validate must reject it while the nudge is ENABLED
// (the human's 0 would never take effect) but tolerate it while off.
func TestValidate_ContextNudgeZeroLadder(t *testing.T) {
	enabled := DefaultConfig()
	enabled.Agent = &AgentConfig{ContextNudge: &ContextNudgeConfig{Enabled: true, MinPct: 30, IntervalPct: 0}}
	errs := Validate(enabled)
	require.NotEmpty(t, errs, "interval_pct 0 while enabled must be rejected")
	assert.Contains(t, strings.Join(errs, " | "), "interval_pct")

	disabled := DefaultConfig()
	disabled.Agent = &AgentConfig{ContextNudge: &ContextNudgeConfig{Enabled: false, MinPct: 0, IntervalPct: 0}}
	assert.Empty(t, Validate(disabled), "a zero ladder is inert (not an error) while the nudge is off")
}

// Normalize fills the same defaults Load applies, on a bare Config.
func TestNormalize_FillsDefaults(t *testing.T) {
	c := &Config{}
	Normalize(c)
	assert.Equal(t, "info", c.LogLevel)
	require.NotNil(t, c.Notifications, "notifications block must be populated")
	assert.Equal(t, 5, c.Notifications.CooldownSeconds)
	assert.NotEmpty(t, c.Notifications.Transitions)
}

// An existing notifications block with an explicitly-empty transitions
// list must stay empty — it is the "notify on no state transition" state
// (every per-type checkbox unchecked, only human-message notifications
// left). Re-seeding the defaults here would make unchecking the last type
// silently revert to all-on. An absent block still gets the defaults.
func TestNormalize_RespectsExplicitEmptyTransitions(t *testing.T) {
	emptied := &Config{Notifications: &NotificationConfig{Enabled: true}}
	Normalize(emptied)
	assert.Empty(t, emptied.Notifications.Transitions,
		"an existing block's empty transitions list is a deliberate 'none', not 'unset'")
	assert.Equal(t, 5, emptied.Notifications.CooldownSeconds, "other defaults still fill in")

	absent := &Config{}
	Normalize(absent)
	assert.NotEmpty(t, absent.Notifications.Transitions,
		"an absent notifications block still seeds the default rules")
}

// Normalize must be idempotent — the dashboard editor relies on running
// it once server-side producing the same bytes a later GET re-derives.
func TestNormalize_Idempotent(t *testing.T) {
	c := &Config{LogLevel: "warn", RateLimit: &RateLimitConfig{FiveHourPercentMaxUsed: 150, SevenDayPercentMaxUsed: 80}}
	Normalize(c)
	first, err := json.Marshal(c)
	require.NoError(t, err)
	Normalize(c)
	second, err := json.Marshal(c)
	require.NoError(t, err)
	assert.JSONEq(t, string(first), string(second))
}

// Load must keep normalizing the file it reads — guards the Normalize
// extraction against a regression that drops the defaulting step.
func TestLoad_NormalizesFromFile(t *testing.T) {
	cases := []struct {
		name   string
		file   string
		verify func(*testing.T, *Config)
	}{
		{
			name: "empty object gets log level and notifications",
			file: `{}`,
			verify: func(t *testing.T, c *Config) {
				assert.Equal(t, "info", c.LogLevel)
				require.NotNil(t, c.Notifications)
				assert.Equal(t, 5, c.Notifications.CooldownSeconds)
				assert.NotEmpty(t, c.Notifications.Transitions)
			},
		},
		{
			name: "partial notifications keeps explicit fields, fills the rest",
			file: `{"log_level":"debug","notifications":{"enabled":true}}`,
			verify: func(t *testing.T, c *Config) {
				assert.Equal(t, "debug", c.LogLevel)
				require.NotNil(t, c.Notifications)
				assert.True(t, c.Notifications.Enabled)
				assert.Equal(t, 5, c.Notifications.CooldownSeconds, "zero cooldown defaults to 5")
			},
		},
		{
			name: "out-of-range ratelimit is clamped to defaults",
			file: `{"ratelimit":{"five_hour_percent_max_used":150,"seven_day_percent_max_used":-3}}`,
			verify: func(t *testing.T, c *Config) {
				require.NotNil(t, c.RateLimit)
				assert.Equal(t, 99.0, c.RateLimit.FiveHourPercentMaxUsed)
				assert.Equal(t, 99.9, c.RateLimit.SevenDayPercentMaxUsed)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateConfigHome(t)
			require.NoError(t, os.MkdirAll(DataDir(), 0o700))
			require.NoError(t, os.WriteFile(ConfigPath(), []byte(tc.file), 0o644))
			c, err := Load()
			require.NoError(t, err)
			tc.verify(t, c)
		})
	}
}

func TestLoad_InaccessibleConfigIsAbsentForSandboxedAgent(t *testing.T) {
	isolateConfigHome(t)
	t.Setenv(agentipc.SocketEnv, "")
	t.Setenv(agentipc.CodexPermissionProfileEnv, "")
	t.Setenv(agentipc.AgentHintEnvVar, "")
	require.NoError(t, os.MkdirAll(DataDir(), 0o700))
	require.NoError(t, os.WriteFile(ConfigPath(), []byte(`{"log_level":"debug"}`), 0o600))
	// Make the whole ~/.tclaude subtree untraversable so reading
	// data/config.json fails the way a sandbox-denied operator config would.
	require.NoError(t, os.Chmod(ConfigDir(), 0))
	t.Cleanup(func() { _ = os.Chmod(ConfigDir(), 0o755) })

	_, err := Load()
	require.Error(t, err, "an operator process should still surface an unreadable config")

	t.Run("explicit agent socket", func(t *testing.T) {
		t.Setenv(agentipc.SocketEnv, filepath.Join(t.TempDir(), "agentd.sock"))
		cfg, err := Load()
		require.NoError(t, err)
		assert.Equal(t, "info", cfg.LogLevel, "sandboxed agents use defaults without reading operator config")
	})

	t.Run("managed Codex profile", func(t *testing.T) {
		t.Setenv(agentipc.CodexPermissionProfileEnv, agentipc.ManagedCodexProfileName)
		cfg, err := Load()
		require.NoError(t, err)
		assert.Equal(t, "info", cfg.LogLevel, "managed Codex agents use defaults without reading operator config")
	})

	// A managed Claude Code pane carries neither of the above; the agent hint is
	// the only signal it has.
	t.Run("agent hint only", func(t *testing.T) {
		t.Setenv(agentipc.AgentHintEnvVar, "1")
		cfg, err := Load()
		require.NoError(t, err)
		assert.Equal(t, "info", cfg.LogLevel, "hinted agents use defaults without reading operator config")
	})
}

// isolateConfigHome points the config directory at a fresh temp dir
// for the duration of the test. It sets both HOME and USERPROFILE
// because os.UserHomeDir() — which ConfigDir() relies on — reads
// USERPROFILE on Windows and HOME elsewhere; setting only HOME would
// let a Windows test run touch the real user config.
func isolateConfigHome(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

// Save must write atomically and leave no temp file behind, and a
// second Save over an existing config must succeed (rename-replace).
func TestSave_AtomicAndRepeatable(t *testing.T) {
	isolateConfigHome(t)

	c := DefaultConfig()
	c.LogLevel = "debug"
	require.NoError(t, Save(c))

	got, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "debug", got.LogLevel)

	entries, err := os.ReadDir(ConfigDir())
	require.NoError(t, err)
	for _, e := range entries {
		assert.NotContains(t, e.Name(), ".tmp", "Save must not leave a temp file behind")
	}

	c.LogLevel = "warn"
	require.NoError(t, Save(c), "second Save must replace the existing file")
	got, err = Load()
	require.NoError(t, err)
	assert.Equal(t, "warn", got.LogLevel)
}

func TestMigratePermissionNames(t *testing.T) {
	isolateConfigHome(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(ConfigPath()), 0o700))
	require.NoError(t, os.WriteFile(ConfigPath(), []byte(`{
  "agent": {
    "default_permissions": ["git.read", "proxy.git.read", "linear.write", "groups.spawn", "groups.members.spawn"],
    "sudo": {
      "blocklist": ["github.write", "groups.rm"],
      "overrides": {"worker": {"blocklist": ["linear.read", "member.add"]}}
    }
  }
}`), 0o600))

	require.NoError(t, MigratePermissionNames())
	raw, err := os.ReadFile(ConfigPath())
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"git.read"`)
	assert.NotContains(t, string(raw), `"linear.write"`)
	assert.NotContains(t, string(raw), `"github.write"`)
	assert.NotContains(t, string(raw), `"linear.read"`)
	assert.NotContains(t, string(raw), `"groups.spawn"`)
	assert.NotContains(t, string(raw), `"groups.rm"`)
	assert.NotContains(t, string(raw), `"member.add"`)

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, []string{"proxy.git.read", "proxy.linear.write", "groups.members.spawn"}, cfg.Agent.DefaultPermissions,
		"an already-canonical entry wins a collision without duplication")
	assert.Equal(t, []string{"proxy.github.write", "groups.delete"}, *cfg.Agent.Sudo.Blocklist)
	assert.Equal(t, []string{"proxy.linear.read", "groups.members.add"}, *cfg.Agent.Sudo.Overrides["worker"].Blocklist)
	require.NoError(t, MigratePermissionNames(), "migration is idempotent")
}

// A config with no log_rotation block — or a nil config — resolves to
// the built-in defaults (10 MiB, keep 5), so a hand-written config that
// predates the feature keeps working unchanged.
func TestResolvedLogRotation_Defaults(t *testing.T) {
	for _, c := range []*Config{nil, {}, {LogRotation: &LogRotationConfig{}}} {
		maxSize, keep := c.ResolvedLogRotation()
		assert.EqualValues(t, 10*1024*1024, maxSize)
		assert.Equal(t, 5, keep)
	}
}

// Explicit values are parsed: a human-friendly size string via
// common.ParseSize and a positive keep count verbatim.
func TestResolvedLogRotation_ParsesExplicitValues(t *testing.T) {
	c := &Config{LogRotation: &LogRotationConfig{MaxSize: "20MiB", Keep: 8}}
	maxSize, keep := c.ResolvedLogRotation()
	assert.EqualValues(t, 20*1024*1024, maxSize)
	assert.Equal(t, 8, keep)
}

// An explicit max_size of "0" is a valid zero size and disables
// rotation; keep still falls back to its default.
func TestResolvedLogRotation_ExplicitZeroDisables(t *testing.T) {
	c := &Config{LogRotation: &LogRotationConfig{MaxSize: "0"}}
	maxSize, keep := c.ResolvedLogRotation()
	assert.EqualValues(t, 0, maxSize, "max_size 0 disables rotation")
	assert.Equal(t, 5, keep)
}

// An unparseable max_size or a non-positive keep falls back to the
// defaults — Load must never break on a bad value; Validate reports it
// separately for the dashboard editor.
func TestResolvedLogRotation_BadValuesFallBack(t *testing.T) {
	c := &Config{LogRotation: &LogRotationConfig{MaxSize: "not-a-size", Keep: 0}}
	maxSize, keep := c.ResolvedLogRotation()
	assert.EqualValues(t, 10*1024*1024, maxSize, "bad size falls back to the default")
	assert.Equal(t, 5, keep, "keep 0 falls back to the default")
}

// A valid log_rotation block — including the "0" disable form — passes
// validation cleanly.
func TestValidate_AcceptsLogRotation(t *testing.T) {
	for _, lr := range []*LogRotationConfig{
		{MaxSize: "10MiB", Keep: 5},
		{MaxSize: "0"},
		{Keep: 0},
		{},
	} {
		c := DefaultConfig()
		c.LogRotation = lr
		assert.Emptyf(t, Validate(c), "log_rotation %+v should validate", lr)
	}
}

// RaiseOnlyFocus must be nil-safe and default to false (open-on-focus):
// a nil Config, an absent focus block, and an explicit false all mean the
// historical open-on-focus behavior; only focus.raise_only: true flips it.
func TestRaiseOnlyFocus(t *testing.T) {
	var nilCfg *Config
	assert.False(t, nilCfg.RaiseOnlyFocus(), "nil config → false")
	assert.False(t, (&Config{}).RaiseOnlyFocus(), "no focus block → false")
	assert.False(t, (&Config{Focus: &FocusConfig{}}).RaiseOnlyFocus(), "focus block, raise_only unset → false")
	assert.True(t, (&Config{Focus: &FocusConfig{RaiseOnly: true}}).RaiseOnlyFocus(), "raise_only true → true")
}

// focus.raise_only round-trips through the config file, and an absent
// block stays absent (omitempty) so it never shows as a spurious diff.
func TestFocusConfig_RoundTrips(t *testing.T) {
	in := &Config{Focus: &FocusConfig{RaiseOnly: true}}
	data, err := json.Marshal(in)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"raise_only":true`)

	var out Config
	require.NoError(t, json.Unmarshal(data, &out))
	assert.True(t, out.RaiseOnlyFocus())

	// A default config marshals without a focus key at all.
	none, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(none), "focus")
}

// WindowTitleEnabled must be nil-safe and default to TRUE (stamp the
// tclaude:<id> title): a nil Config, an absent focus block, an absent key,
// and an explicit true all keep the title on; only focus.window_title:false
// turns it off.
func TestWindowTitleEnabled(t *testing.T) {
	var nilCfg *Config
	assert.True(t, nilCfg.WindowTitleEnabled(), "nil config → true")
	assert.True(t, (&Config{}).WindowTitleEnabled(), "no focus block → true")
	assert.True(t, (&Config{Focus: &FocusConfig{}}).WindowTitleEnabled(), "focus block, window_title unset → true")
	assert.True(t, (&Config{Focus: &FocusConfig{WindowTitle: new(true)}}).WindowTitleEnabled(), "explicit true → true")
	assert.False(t, (&Config{Focus: &FocusConfig{WindowTitle: new(false)}}).WindowTitleEnabled(), "explicit false → false")
}

// focus.window_title round-trips: an explicit false persists and reloads,
// while the default (title on) marshals without the key so it never shows as
// a spurious diff.
func TestWindowTitle_RoundTrips(t *testing.T) {
	in := &Config{Focus: &FocusConfig{WindowTitle: new(false)}}
	data, err := json.Marshal(in)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"window_title":false`)

	var out Config
	require.NoError(t, json.Unmarshal(data, &out))
	assert.False(t, out.WindowTitleEnabled())

	// The default (no focus block) marshals without a window_title key.
	none, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(none), "window_title")
}

// TileOnFocus is nil-safe and off by default: only focus.tile.enabled
// flips it on.
func TestTileOnFocus(t *testing.T) {
	var nilCfg *Config
	assert.False(t, nilCfg.TileOnFocus(), "nil config → false")
	assert.False(t, (&Config{}).TileOnFocus(), "no focus block → false")
	assert.False(t, (&Config{Focus: &FocusConfig{}}).TileOnFocus(), "focus block, no tile → false")
	assert.False(t, (&Config{Focus: &FocusConfig{Tile: &TileConfig{}}}).TileOnFocus(), "tile block, enabled unset → false")
	assert.True(t, (&Config{Focus: &FocusConfig{Tile: &TileConfig{Enabled: true}}}).TileOnFocus(), "enabled → true")
}

// TileLayout defaults to grid and normalizes an unknown/blank value back
// to grid; a known value passes through.
func TestTileLayout(t *testing.T) {
	var nilCfg *Config
	assert.Equal(t, TileLayoutGrid, nilCfg.TileLayout(), "nil config → grid")
	assert.Equal(t, TileLayoutGrid, (&Config{Focus: &FocusConfig{Tile: &TileConfig{}}}).TileLayout(), "blank → grid")
	assert.Equal(t, TileLayoutGrid, (&Config{Focus: &FocusConfig{Tile: &TileConfig{Layout: "spiral"}}}).TileLayout(), "unknown → grid")
	for _, l := range []string{TileLayoutGrid, TileLayoutColumns, TileLayoutRows, TileLayoutCascade} {
		assert.Equal(t, l, (&Config{Focus: &FocusConfig{Tile: &TileConfig{Layout: l}}}).TileLayout(), l)
	}
}

// ResolvedTileGeometry defaults each absent value, distinguishes an
// explicit 0 from absent, and clamps out-of-range values into range.
func TestResolvedTileGeometry(t *testing.T) {
	gap, margin := (*Config)(nil).ResolvedTileGeometry()
	assert.Equal(t, defaultTileGap, gap, "nil → default gap")
	assert.Equal(t, defaultTileMargin, margin, "nil → default margin")

	zero := 0
	gap, margin = (&Config{Focus: &FocusConfig{Tile: &TileConfig{Gap: &zero, Margin: &zero}}}).ResolvedTileGeometry()
	assert.Equal(t, 0, gap, "explicit 0 gap is honoured, not defaulted")
	assert.Equal(t, 0, margin, "explicit 0 margin is honoured, not defaulted")

	huge, neg := maxTilePixels+500, -20
	gap, margin = (&Config{Focus: &FocusConfig{Tile: &TileConfig{Gap: &huge, Margin: &neg}}}).ResolvedTileGeometry()
	assert.Equal(t, maxTilePixels, gap, "over-range gap clamps down")
	assert.Equal(t, 0, margin, "negative margin clamps up to 0")
}

// TileResize is nil-safe and off by default (keep current sizes): only
// focus.tile.resize flips it on.
func TestTileResize(t *testing.T) {
	var nilCfg *Config
	assert.False(t, nilCfg.TileResize(), "nil config → false")
	assert.False(t, (&Config{Focus: &FocusConfig{Tile: &TileConfig{}}}).TileResize(), "tile block, resize unset → false")
	assert.True(t, (&Config{Focus: &FocusConfig{Tile: &TileConfig{Resize: true}}}).TileResize(), "resize true → true")
}

// focus.tile round-trips through the config file, and an absent block
// stays absent (omitempty).
func TestTileConfig_RoundTrips(t *testing.T) {
	g := 12
	in := &Config{Focus: &FocusConfig{Tile: &TileConfig{Enabled: true, Layout: TileLayoutColumns, Resize: true, Gap: &g}}}
	data, err := json.Marshal(in)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"tile"`)
	assert.Contains(t, string(data), `"layout":"columns"`)
	assert.Contains(t, string(data), `"resize":true`)

	var out Config
	require.NoError(t, json.Unmarshal(data, &out))
	assert.True(t, out.TileOnFocus())
	assert.True(t, out.TileResize())
	assert.Equal(t, TileLayoutColumns, out.TileLayout())
	gap, _ := out.ResolvedTileGeometry()
	assert.Equal(t, 12, gap)

	// resize omits when false (omitempty), so an untouched default stays clean.
	none, err := json.Marshal(&Config{Focus: &FocusConfig{Tile: &TileConfig{Enabled: true}}})
	require.NoError(t, err)
	assert.NotContains(t, string(none), "resize")
}

// Validate flags a bad layout and out-of-range gap/margin, but accepts a
// well-formed tile block.
func TestValidate_Tile(t *testing.T) {
	ok := DefaultConfig()
	g, m := 8, 0
	ok.Focus = &FocusConfig{Tile: &TileConfig{Enabled: true, Layout: TileLayoutGrid, Gap: &g, Margin: &m}}
	assert.Empty(t, Validate(ok), "well-formed tile block validates clean")

	bad := DefaultConfig()
	huge := maxTilePixels + 1
	bad.Focus = &FocusConfig{Tile: &TileConfig{Layout: "spiral", Gap: &huge}}
	errs := Validate(bad)
	assert.Contains(t, strings.Join(errs, "\n"), "focus.tile.layout")
	assert.Contains(t, strings.Join(errs, "\n"), "focus.tile.gap")
}

// NotifyHumanMessages gates the notify-human OS notification: off unless
// the master switch is on, and within that defaulting ON (nil) but
// suppressible by an explicit false.
func TestNotifyHumanMessages_Gating(t *testing.T) {
	tru, fls := true, false
	cases := []struct {
		name string
		cfg  *NotificationConfig
		want bool
	}{
		{"nil config", nil, false},
		{"disabled, knob unset", &NotificationConfig{Enabled: false}, false},
		{"disabled, knob true", &NotificationConfig{Enabled: false, HumanMessages: &tru}, false},
		{"enabled, knob unset → default on", &NotificationConfig{Enabled: true}, true},
		{"enabled, knob true", &NotificationConfig{Enabled: true, HumanMessages: &tru}, true},
		{"enabled, knob false → suppressed", &NotificationConfig{Enabled: true, HumanMessages: &fls}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.cfg.NotifyHumanMessages())
		})
	}
}

// human_messages round-trips through JSON, and an unset knob stays absent
// (omitempty) so a default config never shows it as a spurious diff.
func TestNotifyHumanMessages_RoundTrips(t *testing.T) {
	fls := false
	data, err := json.Marshal(&Config{Notifications: &NotificationConfig{Enabled: true, HumanMessages: &fls}})
	require.NoError(t, err)
	assert.Contains(t, string(data), `"human_messages":false`)

	var out Config
	require.NoError(t, json.Unmarshal(data, &out))
	assert.False(t, out.Notifications.NotifyHumanMessages())

	// An unset knob marshals without the key at all.
	none, err := json.Marshal(&Config{Notifications: &NotificationConfig{Enabled: true}})
	require.NoError(t, err)
	assert.NotContains(t, string(none), "human_messages")
}

// ResolvedAskProfile applies the built-in default ask profile: a nil
// config / absent block / blank field falls back to the DefaultAsk*
// constants, while a set field is used verbatim — resolved per field, so
// pinning only one keeps the default value for the other (JOH-253).
func TestResolvedAskProfile(t *testing.T) {
	cases := []struct {
		name                  string
		cfg                   *Config
		wantModel, wantEffort string
	}{
		{"nil config", nil, DefaultAskModel, DefaultAskEffort},
		{"absent block", &Config{}, DefaultAskModel, DefaultAskEffort},
		{"empty block", &Config{Ask: &AskConfig{}}, DefaultAskModel, DefaultAskEffort},
		{"both pinned", &Config{Ask: &AskConfig{Model: "opus", Effort: "high"}}, "opus", "high"},
		{"model only → default effort", &Config{Ask: &AskConfig{Model: "haiku"}}, "haiku", DefaultAskEffort},
		{"effort only → default model", &Config{Ask: &AskConfig{Effort: "max"}}, DefaultAskModel, "max"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, e := tc.cfg.ResolvedAskProfile()
			assert.Equal(t, tc.wantModel, m, "model")
			assert.Equal(t, tc.wantEffort, e, "effort")
		})
	}
}

// The ask block round-trips through JSON and Save/Load, and an absent
// block stays absent (omitempty) so a default config never shows it as a
// spurious diff in the dashboard's config editor.
func TestAskConfig_RoundTrips(t *testing.T) {
	in := &Config{Ask: &AskConfig{Model: "opus", Effort: "high"}}
	data, err := json.Marshal(in)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"model":"opus"`)
	assert.Contains(t, string(data), `"effort":"high"`)

	var out Config
	require.NoError(t, json.Unmarshal(data, &out))
	require.NotNil(t, out.Ask)
	m, e := out.ResolvedAskProfile()
	assert.Equal(t, "opus", m)
	assert.Equal(t, "high", e)

	// A default config marshals without an ask key at all.
	none, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(none), `"ask"`)

	// Full Save → Load round-trip through ~/.tclaude/config.json.
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(in))
	loaded, err := Load()
	require.NoError(t, err)
	require.NotNil(t, loaded.Ask)
	assert.Equal(t, "opus", loaded.Ask.Model)
	assert.Equal(t, "high", loaded.Ask.Effort)
}

// TestSpawnNameNormalizeEnabled covers the default-on *bool resolver behind
// the auto-normalize-spawn-name feature: nil config, an absent agent block,
// and an absent key all mean ON (any typed name "just works"); only an
// explicit false disables it. The JSON shape is asserted too so a default
// config stays clean (no redundant key) while an explicit-off round-trips.
func TestSpawnNameNormalizeEnabled(t *testing.T) {
	off := false
	on := true

	assert.True(t, (*Config)(nil).SpawnNameNormalizeEnabled(), "nil config → on")
	assert.True(t, (&Config{}).SpawnNameNormalizeEnabled(), "no agent block → on")
	assert.True(t, (&Config{Agent: &AgentConfig{}}).SpawnNameNormalizeEnabled(), "absent key → on")
	assert.True(t, (&Config{Agent: &AgentConfig{SpawnNameNormalize: &on}}).SpawnNameNormalizeEnabled(), "explicit true → on")
	assert.False(t, (&Config{Agent: &AgentConfig{SpawnNameNormalize: &off}}).SpawnNameNormalizeEnabled(), "explicit false → off")

	// A default config omits the key (omitempty + nil pointer).
	clean, err := json.Marshal(&Config{Agent: &AgentConfig{}})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "spawn_name_normalize")

	// An explicit-off round-trips through Save/Load and stays off.
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(&Config{Agent: &AgentConfig{SpawnNameNormalize: &off}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.False(t, loaded.SpawnNameNormalizeEnabled(), "explicit false survives round-trip")
}

// TestSpawnLabelFromNameEnabled covers the default-OFF resolver behind the
// name-derived session label: nil config, an absent agent block, and an absent
// key all mean OFF (a spawn keeps its random "spwn-XXXXXX" label); only an
// explicit true opts in. The JSON shape is asserted too so a default config
// stays clean while an explicit-on round-trips.
func TestSpawnLabelFromNameEnabled(t *testing.T) {
	assert.False(t, (*Config)(nil).SpawnLabelFromNameEnabled(), "nil config → off")
	assert.False(t, (&Config{}).SpawnLabelFromNameEnabled(), "no agent block → off")
	assert.False(t, (&Config{Agent: &AgentConfig{}}).SpawnLabelFromNameEnabled(), "absent key → off")
	assert.True(t, (&Config{Agent: &AgentConfig{SpawnLabelFromName: true}}).SpawnLabelFromNameEnabled(),
		"explicit true → on")

	// A default config omits the key (omitempty + zero value).
	clean, err := json.Marshal(&Config{Agent: &AgentConfig{}})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "spawn_label_from_name")

	// An explicit opt-in round-trips through Save/Load and stays on.
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(&Config{Agent: &AgentConfig{SpawnLabelFromName: true}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.True(t, loaded.SpawnLabelFromNameEnabled(), "explicit true survives round-trip")
}

// TestShowVegasInRegularMode covers the default-OFF *bool resolver behind
// the opt-in that surfaces the Vegas music features outside slop mode: nil
// config, an absent slop block, and an absent key all mean OFF; only an
// explicit true opts in. The JSON shape is asserted too so a default config
// stays clean (no redundant key) while an explicit-on round-trips, and the
// key coexists with the other slop settings (volumes/channel).
func TestShowVegasInRegularMode(t *testing.T) {
	off := false
	on := true

	assert.False(t, (*Config)(nil).ShowVegasInRegularMode(), "nil config → off")
	assert.False(t, (&Config{}).ShowVegasInRegularMode(), "no slop block → off")
	assert.False(t, (&Config{Slop: &SlopConfig{}}).ShowVegasInRegularMode(), "absent key → off")
	assert.False(t, (&Config{Slop: &SlopConfig{VegasInRegularMode: &off}}).ShowVegasInRegularMode(), "explicit false → off")
	assert.True(t, (&Config{Slop: &SlopConfig{VegasInRegularMode: &on}}).ShowVegasInRegularMode(), "explicit true → on")

	// A default (absent) value omits the key (omitempty + nil pointer).
	clean, err := json.Marshal(&Config{Slop: &SlopConfig{}})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "vegas_in_regular_mode")

	// An explicit-on round-trips through Save/Load alongside a volume so the
	// new key and the existing slop settings coexist.
	t.Setenv("HOME", t.TempDir())
	vol := 80
	require.NoError(t, Save(&Config{Slop: &SlopConfig{VegasInRegularMode: &on, MusicVolume: &vol}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.True(t, loaded.ShowVegasInRegularMode(), "explicit true survives round-trip")
	music, _ := loaded.ResolvedSlopVolumes()
	assert.Equal(t, 80, music, "the music volume coexists with the new flag")
}

// TestHidePullLever covers the default-OFF *bool resolver behind the opt-out
// that hides the slop-mode side pull-lever: nil config, an absent slop block,
// and an absent key all mean OFF (the lever shows); only an explicit true
// hides it. The JSON shape is asserted too so a default config stays clean
// (no redundant key) while an explicit-on round-trips and coexists with the
// other slop settings.
func TestHidePullLever(t *testing.T) {
	off := false
	on := true

	assert.False(t, (*Config)(nil).HidePullLever(), "nil config → show")
	assert.False(t, (&Config{}).HidePullLever(), "no slop block → show")
	assert.False(t, (&Config{Slop: &SlopConfig{}}).HidePullLever(), "absent key → show")
	assert.False(t, (&Config{Slop: &SlopConfig{HidePullLever: &off}}).HidePullLever(), "explicit false → show")
	assert.True(t, (&Config{Slop: &SlopConfig{HidePullLever: &on}}).HidePullLever(), "explicit true → hide")

	// A default (absent) value omits the key (omitempty + nil pointer).
	clean, err := json.Marshal(&Config{Slop: &SlopConfig{}})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "hide_pull_lever")

	// An explicit-on round-trips through Save/Load alongside a volume so the
	// new key and the existing slop settings coexist.
	t.Setenv("HOME", t.TempDir())
	vol := 70
	require.NoError(t, Save(&Config{Slop: &SlopConfig{HidePullLever: &on, MusicVolume: &vol}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.True(t, loaded.HidePullLever(), "explicit true survives round-trip")
	music, _ := loaded.ResolvedSlopVolumes()
	assert.Equal(t, 70, music, "the music volume coexists with the new flag")
}

// TestResolvedSlopVolumes covers the effective (music, effects) resolution: an
// absent music volume defaults to DefaultMusicVolume (50, lowered so full-blast
// Vegas/wizard mode no longer startles a fresh listener) while an absent
// effects volume stays at full (100). Explicit values are honored and
// out-of-range hand edits clamp to 0–100. Nil-safe on the receiver.
func TestResolvedSlopVolumes(t *testing.T) {
	assertME := func(c *Config, wantMusic, wantEffects int, msg string) {
		t.Helper()
		music, effects := c.ResolvedSlopVolumes()
		assert.Equal(t, wantMusic, music, msg+" (music)")
		assert.Equal(t, wantEffects, effects, msg+" (effects)")
	}

	// Absent → music half, effects full.
	assertME(nil, DefaultMusicVolume, defaultEffectsVolume, "nil config → defaults")
	assertME(&Config{}, DefaultMusicVolume, defaultEffectsVolume, "no slop block → defaults")
	assertME(&Config{Slop: &SlopConfig{}}, DefaultMusicVolume, defaultEffectsVolume, "absent keys → defaults")
	assert.Equal(t, 50, DefaultMusicVolume, "the music default is half volume")

	// Explicit values win over the defaults, independently.
	music, effects := 25, 60
	assertME(&Config{Slop: &SlopConfig{MusicVolume: &music}}, 25, defaultEffectsVolume, "explicit music, default effects")
	assertME(&Config{Slop: &SlopConfig{EffectsVolume: &effects}}, DefaultMusicVolume, 60, "default music, explicit effects")
	assertME(&Config{Slop: &SlopConfig{MusicVolume: &music, EffectsVolume: &effects}}, 25, 60, "both explicit")

	// An explicit 0 is a valid (silent) volume, not "absent".
	zero := 0
	assertME(&Config{Slop: &SlopConfig{MusicVolume: &zero}}, 0, defaultEffectsVolume, "explicit 0 music is silent, not default")

	// Hand-edited out-of-range values clamp to 0–100.
	hi, lo := 500, -3
	assertME(&Config{Slop: &SlopConfig{MusicVolume: &hi, EffectsVolume: &lo}}, 100, 0, "out-of-range clamps to 0–100")
}

// TestActivityBotsStyles covers the per-mode style resolvers behind the
// dashboard's activity-bot indicator: regular defaults to "still", wizard to
// "emoji", slop to "sprites"; nil config / absent block / absent key / an unknown
// value all fall back to those defaults; explicit values win. The JSON shape
// is asserted so a default config stays clean (no block), while a non-default
// trio round-trips through Save/Load.
func TestActivityBotsStyles(t *testing.T) {
	// Defaults: regular still, wizard emoji, slop sprites.
	assert.Equal(t, ActivityBotsStill, (*Config)(nil).ActivityBotsRegular(), "nil → still")
	assert.Equal(t, ActivityBotsSprites, (*Config)(nil).ActivityBotsSlop(), "nil → sprites")
	assert.Equal(t, ActivityBotsEmoji, (*Config)(nil).ActivityBotsWizard(), "nil → emoji")
	assert.Equal(t, ActivityBotsStill, (&Config{}).ActivityBotsRegular(), "no block → still")
	assert.Equal(t, ActivityBotsSprites, (&Config{}).ActivityBotsSlop(), "no block → sprites")
	assert.Equal(t, ActivityBotsEmoji, (&Config{}).ActivityBotsWizard(), "no block → emoji")
	assert.Equal(t, ActivityBotsStill, (&Config{Dashboard: &DashboardConfig{ActivityBots: &ActivityBotsConfig{}}}).ActivityBotsRegular(), "absent key → still")
	assert.Equal(t, ActivityBotsEmoji, (&Config{Dashboard: &DashboardConfig{ActivityBots: &ActivityBotsConfig{}}}).ActivityBotsWizard(), "absent key → emoji")

	// An unknown (hand-edited garbage) value degrades to the default.
	garbage := &Config{Dashboard: &DashboardConfig{ActivityBots: &ActivityBotsConfig{Regular: "wat", Slop: "nope", Wizard: "huh"}}}
	assert.Equal(t, ActivityBotsStill, garbage.ActivityBotsRegular(), "unknown → still")
	assert.Equal(t, ActivityBotsSprites, garbage.ActivityBotsSlop(), "unknown → sprites")
	assert.Equal(t, ActivityBotsEmoji, garbage.ActivityBotsWizard(), "unknown → emoji")

	// Explicit values win, including the cross/off combos. Wizard opts INTO
	// sprites (the whole point of the config knob).
	explicit := &Config{Dashboard: &DashboardConfig{ActivityBots: &ActivityBotsConfig{Regular: ActivityBotsSprites, Slop: ActivityBotsOff, Wizard: ActivityBotsSprites}}}
	stored := &Config{Dashboard: &DashboardConfig{ActivityBots: &ActivityBotsConfig{Regular: ActivityBotsEmoji, Slop: ActivityBotsStill, Wizard: ActivityBotsStill}}}
	assert.Equal(t, ActivityBotsEmoji, stored.ActivityBotsRegular(), "a stored emoji stays")
	assert.Equal(t, ActivityBotsStill, stored.ActivityBotsSlop(), "explicit slop still")
	assert.Equal(t, ActivityBotsStill, stored.ActivityBotsWizard(), "explicit wizard still")
	assert.Equal(t, ActivityBotsSprites, explicit.ActivityBotsRegular(), "explicit sprites")
	assert.Equal(t, ActivityBotsOff, explicit.ActivityBotsSlop(), "explicit off")
	assert.Equal(t, ActivityBotsSprites, explicit.ActivityBotsWizard(), "explicit wizard sprites")

	// A fresh (all-default) config serializes no dashboard block.
	clean, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "activity_bots")
	assert.NotContains(t, string(clean), "dashboard")

	// A non-default trio survives Save/Load — including wizard opting into the
	// spellcaster sprites.
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(&Config{Dashboard: &DashboardConfig{ActivityBots: &ActivityBotsConfig{Regular: ActivityBotsOff, Slop: ActivityBotsEmoji, Wizard: ActivityBotsSprites}}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.Equal(t, ActivityBotsOff, loaded.ActivityBotsRegular(), "regular off survives round-trip")
	assert.Equal(t, ActivityBotsEmoji, loaded.ActivityBotsSlop(), "slop emoji survives round-trip")
	assert.Equal(t, ActivityBotsSprites, loaded.ActivityBotsWizard(), "wizard sprites survives round-trip")
}

// TestHScrollFollow covers the dashboard.hscroll_follow resolver: nil config
// / absent block / nil pointer all default to follow (true); only an explicit
// false selects static. A default config marshals no dashboard block, and an
// explicit static survives Save/Load.
func TestHScrollFollow(t *testing.T) {
	bp := func(b bool) *bool { return &b }

	// Default is follow (true) for every "unset" shape.
	assert.True(t, (*Config)(nil).HScrollFollow(), "nil → follow")
	assert.True(t, (&Config{}).HScrollFollow(), "no block → follow")
	assert.True(t, (&Config{Dashboard: &DashboardConfig{}}).HScrollFollow(), "nil pointer → follow")
	assert.True(t, (&Config{Dashboard: &DashboardConfig{HScrollFollow: bp(true)}}).HScrollFollow(), "explicit true → follow")

	// Only an explicit false selects static.
	assert.False(t, (&Config{Dashboard: &DashboardConfig{HScrollFollow: bp(false)}}).HScrollFollow(), "explicit false → static")

	// A fresh (all-default) config serializes no dashboard block / key.
	clean, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "hscroll_follow")
	assert.NotContains(t, string(clean), "dashboard")

	// Explicit static (false) survives Save/Load — the non-default is persisted.
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(&Config{Dashboard: &DashboardConfig{HScrollFollow: bp(false)}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.False(t, loaded.HScrollFollow(), "static survives round-trip")
}

// TestGroupQuickOptions covers the dashboard.group_quick_options resolver: nil
// config / absent block / absent key / garbage all default to "hover" (fold);
// only an explicit "expanded" opts out. A default config marshals no dashboard
// block, and an explicit "expanded" survives Save/Load.
func TestGroupQuickOptions(t *testing.T) {
	// Default is hover (fold) for every "unset"/garbage shape.
	assert.Equal(t, GroupQuickOptionsHover, (*Config)(nil).GroupQuickOptions(), "nil → hover")
	assert.Equal(t, GroupQuickOptionsHover, (&Config{}).GroupQuickOptions(), "no block → hover")
	assert.Equal(t, GroupQuickOptionsHover, (&Config{Dashboard: &DashboardConfig{}}).GroupQuickOptions(), "absent key → hover")
	assert.Equal(t, GroupQuickOptionsHover, (&Config{Dashboard: &DashboardConfig{GroupQuickOptions: "wat"}}).GroupQuickOptions(), "unknown → hover")
	assert.Equal(t, GroupQuickOptionsHover, (&Config{Dashboard: &DashboardConfig{GroupQuickOptions: GroupQuickOptionsHover}}).GroupQuickOptions(), "explicit hover → hover")

	// Only an explicit "expanded" opts out of folding.
	assert.Equal(t, GroupQuickOptionsExpanded, (&Config{Dashboard: &DashboardConfig{GroupQuickOptions: GroupQuickOptionsExpanded}}).GroupQuickOptions(), "explicit expanded → expanded")

	// A fresh (all-default) config serializes no dashboard block / key.
	clean, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "group_quick_options")

	// Explicit "expanded" survives Save/Load — the non-default is persisted.
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(&Config{Dashboard: &DashboardConfig{GroupQuickOptions: GroupQuickOptionsExpanded}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.Equal(t, GroupQuickOptionsExpanded, loaded.GroupQuickOptions(), "expanded survives round-trip")
}

// TestDefaultTerminal covers the dashboard.default_terminal resolver: nil
// config / absent block / absent key / garbage all default to "web"; only an
// explicit "native" opts out. A default config marshals no dashboard block,
// and an explicit "native" survives Save/Load.
func TestDefaultTerminal(t *testing.T) {
	// Default is web for every "unset"/garbage shape.
	assert.Equal(t, DefaultTerminalWeb, (*Config)(nil).DefaultTerminal(), "nil → web")
	assert.Equal(t, DefaultTerminalWeb, (&Config{}).DefaultTerminal(), "no block → web")
	assert.Equal(t, DefaultTerminalWeb, (&Config{Dashboard: &DashboardConfig{}}).DefaultTerminal(), "absent key → web")
	assert.Equal(t, DefaultTerminalWeb, (&Config{Dashboard: &DashboardConfig{DefaultTerminal: "wat"}}).DefaultTerminal(), "unknown → web")
	assert.Equal(t, DefaultTerminalWeb, (&Config{Dashboard: &DashboardConfig{DefaultTerminal: DefaultTerminalWeb}}).DefaultTerminal(), "explicit web → web")

	// Only an explicit "native" opts out of browser terminals.
	assert.Equal(t, DefaultTerminalNative, (&Config{Dashboard: &DashboardConfig{DefaultTerminal: DefaultTerminalNative}}).DefaultTerminal(), "explicit native → native")

	// A fresh (all-default) config serializes no dashboard block / key.
	clean, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "default_terminal")

	// Explicit "native" survives Save/Load — the non-default is persisted.
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(&Config{Dashboard: &DashboardConfig{DefaultTerminal: DefaultTerminalNative}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.Equal(t, DefaultTerminalNative, loaded.DefaultTerminal(), "native survives round-trip")
}

func TestResolvedTerminalAttach(t *testing.T) {
	mode, initial, repair, preAttach := (*Config)(nil).ResolvedTerminalAttach()
	assert.Equal(t, TerminalAttachResizeRepair, mode)
	assert.Equal(t, 0, initial)
	assert.Equal(t, DefaultTerminalAttachRepairDelayMS, repair)
	assert.Equal(t, DefaultTerminalAttachPreAttachDelayMS, preAttach)

	i, r, p := 40, 375, 125
	cfg := &Config{Dashboard: &DashboardConfig{TerminalAttach: &TerminalAttachConfig{
		Mode: TerminalAttachResizePreAttach, InitialResizeDelayMS: &i,
		RepairDelayMS: &r, PreAttachDelayMS: &p,
	}}}
	mode, initial, repair, preAttach = cfg.ResolvedTerminalAttach()
	assert.Equal(t, TerminalAttachResizePreAttach, mode)
	assert.Equal(t, 40, initial)
	assert.Equal(t, 375, repair)
	assert.Equal(t, 125, preAttach)
	assert.Empty(t, Validate(cfg))

	bad := -1
	cfg.Dashboard.TerminalAttach.Mode = "wat"
	cfg.Dashboard.TerminalAttach.InitialResizeDelayMS = &bad
	errs := strings.Join(Validate(cfg), "\n")
	assert.Contains(t, errs, "dashboard.terminal_attach.mode")
	assert.Contains(t, errs, "dashboard.terminal_attach.initial_resize_delay_ms")
}

func TestDefaultDirectoryPicker(t *testing.T) {
	assert.Equal(t, DefaultDirectoryPickerWeb, (*Config)(nil).DefaultDirectoryPicker())
	assert.Equal(t, DefaultDirectoryPickerWeb, (&Config{}).DefaultDirectoryPicker())
	assert.Equal(t, DefaultDirectoryPickerWeb, (&Config{Dashboard: &DashboardConfig{DefaultDirectoryPicker: "wat"}}).DefaultDirectoryPicker())
	assert.Equal(t, DefaultDirectoryPickerWeb, (&Config{Dashboard: &DashboardConfig{DefaultDirectoryPicker: DefaultDirectoryPickerWeb}}).DefaultDirectoryPicker())
	assert.Equal(t, DefaultDirectoryPickerNative, (&Config{Dashboard: &DashboardConfig{DefaultDirectoryPicker: DefaultDirectoryPickerNative}}).DefaultDirectoryPicker())

	clean, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "default_directory_picker")

	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(&Config{Dashboard: &DashboardConfig{DefaultDirectoryPicker: DefaultDirectoryPickerNative}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.Equal(t, DefaultDirectoryPickerNative, loaded.DefaultDirectoryPicker())
}

func TestShowAgentHideButton(t *testing.T) {
	// Default is false (button hidden) for every "unset" shape.
	assert.False(t, (*Config)(nil).ShowAgentHideButton(), "nil → hidden")
	assert.False(t, (&Config{}).ShowAgentHideButton(), "no block → hidden")
	assert.False(t, (&Config{Dashboard: &DashboardConfig{}}).ShowAgentHideButton(), "absent key → hidden")

	// Only an explicit true shows the button.
	assert.True(t, (&Config{Dashboard: &DashboardConfig{ShowAgentHideButton: true}}).ShowAgentHideButton(), "explicit true → shown")

	// A fresh (all-default) config serializes no dashboard block / key.
	clean, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "show_agent_hide_button")

	// Explicit true survives Save/Load — the non-default is persisted.
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(&Config{Dashboard: &DashboardConfig{ShowAgentHideButton: true}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.True(t, loaded.ShowAgentHideButton(), "true survives round-trip")
}

func TestShowFinalPRChecks(t *testing.T) {
	assert.False(t, (*Config)(nil).ShowFinalPRChecks(), "nil → hidden")
	assert.False(t, (&Config{Dashboard: &DashboardConfig{}}).ShowFinalPRChecks(), "absent key → hidden")
	assert.True(t, (&Config{Dashboard: &DashboardConfig{ShowFinalPRChecks: true}}).ShowFinalPRChecks(), "explicit true → shown")
}

func TestStayOnTerminalsAfterLastClose(t *testing.T) {
	assert.False(t, (*Config)(nil).StayOnTerminalsAfterLastClose(), "nil → leave for Groups")
	assert.False(t, (&Config{}).StayOnTerminalsAfterLastClose(), "no block → leave for Groups")
	assert.False(t, (&Config{Dashboard: &DashboardConfig{}}).StayOnTerminalsAfterLastClose(), "absent key → leave for Groups")
	assert.True(t, (&Config{Dashboard: &DashboardConfig{StayOnTerminalsAfterLastClose: true}}).StayOnTerminalsAfterLastClose(), "explicit true → stay")

	clean, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "stay_on_terminals_after_last_close")

	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(&Config{Dashboard: &DashboardConfig{StayOnTerminalsAfterLastClose: true}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.True(t, loaded.StayOnTerminalsAfterLastClose(), "true survives round-trip")
}

func TestFusedToolbarFixedNode(t *testing.T) {
	assert.False(t, (*Config)(nil).FusedToolbarFixedNode(), "nil → follows")
	assert.False(t, (&Config{Dashboard: &DashboardConfig{}}).FusedToolbarFixedNode(), "absent key → follows")
	assert.True(t, (&Config{Dashboard: &DashboardConfig{FusedToolbarFixedNode: true}}).FusedToolbarFixedNode(), "explicit true → fixed")

	clean, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "fused_toolbar_fixed_node")
}

func TestUsageCollapseSubviews(t *testing.T) {
	assert.False(t, (*Config)(nil).UsageCollapseSubviews(), "nil → all views")
	assert.False(t, (&Config{Dashboard: &DashboardConfig{}}).UsageCollapseSubviews(), "absent key → all views")
	assert.True(t, (&Config{Dashboard: &DashboardConfig{UsageCollapseSubviews: true}}).UsageCollapseSubviews(), "explicit true → collapse")

	clean, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "usage_collapse_subviews")
}

func TestSidePanelEdgeReveal(t *testing.T) {
	off := false
	assert.True(t, (*Config)(nil).SidePanelEdgeReveal(), "nil → on")
	assert.True(t, (&Config{}).SidePanelEdgeReveal(), "no block → on")
	assert.True(t, (&Config{Dashboard: &DashboardConfig{}}).SidePanelEdgeReveal(), "absent key → on")
	assert.False(t, (&Config{Dashboard: &DashboardConfig{SidePanelEdgeReveal: &off}}).SidePanelEdgeReveal(), "explicit false → off")
}

func TestShowGroupDescription(t *testing.T) {
	// Default is false (chip hidden) for every "unset" shape.
	assert.False(t, (*Config)(nil).ShowGroupDescription(), "nil → hidden")
	assert.False(t, (&Config{}).ShowGroupDescription(), "no block → hidden")
	assert.False(t, (&Config{Dashboard: &DashboardConfig{}}).ShowGroupDescription(), "absent key → hidden")

	// Only an explicit true shows the chip.
	assert.True(t, (&Config{Dashboard: &DashboardConfig{ShowGroupDescription: true}}).ShowGroupDescription(), "explicit true → shown")

	// A fresh (all-default) config serializes no dashboard block / key.
	clean, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "show_group_description")

	// Explicit true survives Save/Load — the non-default is persisted.
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(&Config{Dashboard: &DashboardConfig{ShowGroupDescription: true}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.True(t, loaded.ShowGroupDescription(), "true survives round-trip")
}

// TestMatchSudoOverride_Keying covers the C2 (JOH-324) addition: a sudo
// override may be keyed on the stable `agt_` agent_id (exact or short
// prefix), surviving conv rotation — alongside the pre-existing conv-id
// and title keys, which must keep matching.
func TestMatchSudoOverride_Keying(t *testing.T) {
	const (
		convID  = "abcdef0123456789-conv"
		agentID = "agt_032fdfcfbb0578a5a1cf6493db7264fb" // agt_ + 32 hex
		title   = "my-worker"
	)
	mk := func(overrides map[string]*SudoConfigOverride) *Config {
		return &Config{Agent: &AgentConfig{Sudo: &SudoConfig{Overrides: overrides}}}
	}
	tag := func(s string) *SudoConfigOverride { return &SudoConfigOverride{MaxDuration: s} }

	t.Run("exact agent_id key matches", func(t *testing.T) {
		ov := mk(map[string]*SudoConfigOverride{agentID: tag("hit")}).
			MatchSudoOverride(convID, agentID, title)
		require.NotNil(t, ov)
		assert.Equal(t, "hit", ov.MaxDuration)
	})
	t.Run("short agent_id prefix (12 = agt_ + 8 hex) matches", func(t *testing.T) {
		ov := mk(map[string]*SudoConfigOverride{agentID[:12]: tag("hit")}).
			MatchSudoOverride(convID, agentID, title)
		require.NotNil(t, ov)
		assert.Equal(t, "hit", ov.MaxDuration)
	})
	t.Run("too-short agent_id prefix (<12) does not match", func(t *testing.T) {
		assert.Nil(t, mk(map[string]*SudoConfigOverride{"agt_0123": tag("hit")}).
			MatchSudoOverride(convID, agentID, title))
	})
	t.Run("agent_id key is skipped when caller has no actor", func(t *testing.T) {
		assert.Nil(t, mk(map[string]*SudoConfigOverride{agentID: tag("hit")}).
			MatchSudoOverride(convID, "", title))
	})
	t.Run("well-formed agt_ key for a different agent does not match", func(t *testing.T) {
		// Same shape, different suffix — must not over-match the caller.
		assert.Nil(t, mk(map[string]*SudoConfigOverride{"agt_ffffffff": tag("hit")}).
			MatchSudoOverride(convID, agentID, title))
	})
	t.Run("conv-id key still matches (regression)", func(t *testing.T) {
		ov := mk(map[string]*SudoConfigOverride{convID[:8]: tag("conv")}).
			MatchSudoOverride(convID, agentID, title)
		require.NotNil(t, ov)
		assert.Equal(t, "conv", ov.MaxDuration)
	})
	t.Run("title key still matches (regression)", func(t *testing.T) {
		ov := mk(map[string]*SudoConfigOverride{title: tag("title")}).
			MatchSudoOverride(convID, agentID, title)
		require.NotNil(t, ov)
		assert.Equal(t, "title", ov.MaxDuration)
	})
	t.Run("longest matching key wins", func(t *testing.T) {
		ov := mk(map[string]*SudoConfigOverride{
			agentID[:12]: tag("short"), // 12 chars
			agentID:      tag("full"),  // 36 chars — more specific
		}).MatchSudoOverride(convID, agentID, title)
		require.NotNil(t, ov)
		assert.Equal(t, "full", ov.MaxDuration)
	})
}

// Processes and Triggers graduated and lost their features.processes /
// features.triggers flags. A config that still carries either key, true or
// false, loads and validates cleanly, is not reported as unknown, and drops
// the keys on its next save while keeping the flags that remain.
func TestFeaturesConfig_GraduatedFlagsLoadAndDrop(t *testing.T) {
	for _, legacy := range []string{
		`{"features": {"processes": true, "triggers": true, "groups_route_map": true}}`,
		`{"features": {"processes": false, "triggers": false, "groups_route_map": true}}`,
	} {
		t.Run(legacy, func(t *testing.T) {
			isolateConfigHome(t)
			require.NoError(t, os.MkdirAll(DataDir(), 0o700))
			require.NoError(t, os.WriteFile(ConfigPath(), []byte(legacy), 0o644))

			cfg, err := Load()
			require.NoError(t, err)
			assert.Empty(t, Validate(cfg))
			assert.True(t, cfg.GroupsRouteMapEnabled())
			preserved, dropped := UnknownConfigKeys([]byte(legacy))
			assert.Empty(t, preserved)
			assert.Empty(t, dropped)

			require.NoError(t, Save(cfg))
			data, err := os.ReadFile(ConfigPath())
			require.NoError(t, err)
			assert.NotContains(t, string(data), `"processes"`)
			assert.NotContains(t, string(data), `"triggers"`)
			assert.Contains(t, string(data), `"groups_route_map": true`)
		})
	}
}

func TestGroupsRouteMapEnabled(t *testing.T) {
	var nilCfg *Config
	assert.False(t, nilCfg.GroupsRouteMapEnabled(), "nil config → false")
	assert.False(t, (&Config{}).GroupsRouteMapEnabled(), "no features block → false")
	assert.False(t, (&Config{Features: &FeaturesConfig{}}).GroupsRouteMapEnabled(),
		"features block, flag unset → false")
	assert.True(t, (&Config{Features: &FeaturesConfig{GroupsRouteMap: true}}).
		GroupsRouteMapEnabled(), "explicit true → true")
}

func TestGroupAttachmentsMode(t *testing.T) {
	var nilCfg *Config
	assert.Equal(t, GroupAttachmentsOff, nilCfg.GroupAttachmentsMode(), "nil config → off")
	assert.Equal(t, GroupAttachmentsOff, (&Config{}).GroupAttachmentsMode(), "no features block → off")
	assert.Equal(t, GroupAttachmentsOff,
		(&Config{Features: &FeaturesConfig{}}).GroupAttachmentsMode(), "unset → off")
	assert.Equal(t, GroupAttachmentsOff,
		(&Config{Features: &FeaturesConfig{GroupAttachments: "wat"}}).GroupAttachmentsMode(),
		"unknown → off")
	assert.Equal(t, GroupAttachmentsFloat,
		(&Config{Features: &FeaturesConfig{GroupAttachments: GroupAttachmentsFloat}}).
			GroupAttachmentsMode(), "float → float")
	assert.Equal(t, GroupAttachmentsFixed,
		(&Config{Features: &FeaturesConfig{GroupAttachments: GroupAttachmentsFixed}}).
			GroupAttachmentsMode(), "fixed → fixed")
}

func TestTerminalCommandPaletteShortcutEnabled(t *testing.T) {
	var nilCfg *Config
	assert.False(t, nilCfg.TerminalCommandPaletteShortcutEnabled(), "nil config → false")
	assert.False(t, (&Config{}).TerminalCommandPaletteShortcutEnabled(), "no features block → false")
	assert.False(t, (&Config{Features: &FeaturesConfig{}}).TerminalCommandPaletteShortcutEnabled(),
		"features block, flag unset → false")
	assert.True(t, (&Config{Features: &FeaturesConfig{TerminalCommandPaletteShortcut: true}}).
		TerminalCommandPaletteShortcutEnabled(), "explicit true → true")
}

func TestRecordedSandboxDetailsEnabled(t *testing.T) {
	var nilCfg *Config
	assert.False(t, nilCfg.RecordedSandboxDetailsEnabled(), "nil config → false")
	assert.False(t, (&Config{}).RecordedSandboxDetailsEnabled(), "no features block → false")
	assert.False(t, (&Config{Features: &FeaturesConfig{}}).RecordedSandboxDetailsEnabled(),
		"features block, flag unset → false")
	assert.True(t, (&Config{Features: &FeaturesConfig{RecordedSandboxDetails: true}}).
		RecordedSandboxDetailsEnabled(), "explicit true → true")
}

func TestTerminalImagesEnabled(t *testing.T) {
	var nilCfg *Config
	assert.False(t, nilCfg.TerminalImagesEnabled(), "nil config → false")
	assert.False(t, (&Config{Features: &FeaturesConfig{}}).TerminalImagesEnabled(), "flag unset → false")
	assert.True(t, (&Config{Features: &FeaturesConfig{TerminalImages: true}}).TerminalImagesEnabled())
}

// The default-off feature flags round-trip through the config file, and an
// absent block stays absent (omitempty) so it never shows as a spurious diff.
func TestFeaturesConfig_RoundTrips(t *testing.T) {
	in := &Config{Features: &FeaturesConfig{
		GroupsRouteMap:                 true,
		GroupAttachments:               GroupAttachmentsFixed,
		TerminalCommandPaletteShortcut: true,
		RecordedSandboxDetails:         true,
		TerminalImages:                 true,
		Chat:                           new(true),
	}}
	data, err := json.Marshal(in)
	require.NoError(t, err)
	assert.Contains(t, string(data),
		`"features":{"groups_route_map":true,"group_attachments":"fixed","terminal_command_palette_shortcut":true,"recorded_sandbox_details":true,"terminal_images":true,"chat":true}`)

	var out Config
	require.NoError(t, json.Unmarshal(data, &out))
	assert.True(t, out.GroupsRouteMapEnabled())
	assert.Equal(t, GroupAttachmentsFixed, out.GroupAttachmentsMode())
	assert.True(t, out.TerminalCommandPaletteShortcutEnabled())
	assert.True(t, out.RecordedSandboxDetailsEnabled())
	assert.True(t, out.TerminalImagesEnabled())
	assert.True(t, out.ChatEnabled())
	assert.False(t, (&Config{}).ChatEnabled(), "off until the daemon has decided")
	assert.False(t, (&Config{}).ChatDecided())
	off, err := json.Marshal(&Config{Features: &FeaturesConfig{Chat: new(false)}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"features":{"chat":false}}`, string(off), "off is written, and is not the same as nothing")

	// A default config marshals without a features key at all.
	none, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(none), "features")
}

func TestValidate_GroupAttachmentsMode(t *testing.T) {
	for _, mode := range []GroupAttachmentsMode{
		"", GroupAttachmentsOff, GroupAttachmentsFloat, GroupAttachmentsFixed,
	} {
		cfg := &Config{Features: &FeaturesConfig{GroupAttachments: mode}}
		assert.Emptyf(t, Validate(cfg), "mode %q should validate", mode)
	}
	errs := Validate(&Config{Features: &FeaturesConfig{GroupAttachments: "wat"}})
	assert.Contains(t, strings.Join(errs, "\n"), "features.group_attachments")
}

// AgentDirsMountParentEnabled defaults on while preserving explicit true and
// false values. The pointer's omitempty shape keeps the default absent but
// persists an opt-out through JSON.
func TestAgentDirsMountParentEnabled(t *testing.T) {
	var nilCfg *Config
	assert.True(t, nilCfg.AgentDirsMountParentEnabled(), "nil config → true")
	assert.True(t, (&Config{}).AgentDirsMountParentEnabled(), "no features block → true")
	assert.True(t, (&Config{Features: &FeaturesConfig{}}).AgentDirsMountParentEnabled(), "features block, flag unset → true")
	assert.False(t, (&Config{Features: &FeaturesConfig{AgentDirsMountParent: new(false)}}).AgentDirsMountParentEnabled(), "explicit false → false")
	assert.True(t, (&Config{Features: &FeaturesConfig{AgentDirsMountParent: new(true)}}).AgentDirsMountParentEnabled(), "explicit true → true")

	clean, err := json.Marshal(&Config{Features: &FeaturesConfig{}})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "agent_dirs_mount_parent", "nil pointer omits the key")

	data, err := json.Marshal(&Config{Features: &FeaturesConfig{AgentDirsMountParent: new(false)}})
	require.NoError(t, err)
	assert.Contains(t, string(data), `"agent_dirs_mount_parent":false`)
	var out Config
	require.NoError(t, json.Unmarshal(data, &out))
	assert.False(t, out.AgentDirsMountParentEnabled(), "explicit false survives round-trip")
}

// TestStewardsEnabled: stewards are on unless steward.disabled opts out, which
// also overrides external_enabled. A features.collab left by an older build
// still loads and means nothing.
func TestStewardsEnabled(t *testing.T) {
	assert.True(t, (*Config)(nil).StewardsEnabled(), "nil config → on")
	assert.True(t, (&Config{}).StewardsEnabled(), "no steward block → on")
	off := &Config{Steward: &StewardConfig{Disabled: true, ExternalEnabled: true}}
	assert.False(t, off.StewardsEnabled())
	assert.False(t, off.ExternalStewardsEnabled(), "the opt-out turns external stewards off too")
	assert.True(t, (&Config{Steward: &StewardConfig{ExternalEnabled: true}}).ExternalStewardsEnabled())

	t.Setenv("HOME", t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Dir(ConfigPath()), 0o700))
	require.NoError(t, os.WriteFile(ConfigPath(), []byte(`{"features":{"collab":false,"groups_route_map":true}}`), 0o600))
	loaded, err := Load()
	require.NoError(t, err, "a retired features.collab must not break loading")
	assert.True(t, loaded.Features.GroupsRouteMap)
	assert.True(t, loaded.StewardsEnabled(), "features.collab=false is ignored, not read as the steward opt-out")
}

// TestAlwaysShowOpenPRs covers the dashboard.always_show_open_prs resolver:
// nil config / absent block / nil pointer all default to a permanent footer
// indicator (true); only an explicit false hides it at zero. A default config
// marshals no dashboard block, and the explicit opt-out survives Save/Load.
func TestAlwaysShowOpenPRs(t *testing.T) {
	bp := func(b bool) *bool { return &b }

	assert.True(t, (*Config)(nil).AlwaysShowOpenPRs(), "nil → permanent")
	assert.True(t, (&Config{}).AlwaysShowOpenPRs(), "no block → permanent")
	assert.True(t, (&Config{Dashboard: &DashboardConfig{}}).AlwaysShowOpenPRs(), "nil pointer → permanent")
	assert.True(t, (&Config{Dashboard: &DashboardConfig{AlwaysShowOpenPRs: bp(true)}}).AlwaysShowOpenPRs())
	assert.False(t, (&Config{Dashboard: &DashboardConfig{AlwaysShowOpenPRs: bp(false)}}).AlwaysShowOpenPRs(),
		"explicit false → hide at zero")

	clean, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "always_show_open_prs")

	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(&Config{Dashboard: &DashboardConfig{AlwaysShowOpenPRs: bp(false)}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.False(t, loaded.AlwaysShowOpenPRs(), "the opt-out survives round-trip")
}

// TestRecentPRWindowDays covers the dashboard.recent_pr_window_days resolver:
// absent falls back to the default, 0 means "filter off" (and must survive as
// a real value, not be mistaken for absent), and out-of-range values clamp
// instead of asking GitHub for unbounded history.
func TestRecentPRWindowDays(t *testing.T) {
	ip := func(i int) *int { return &i }
	days := func(p *int) int {
		return (&Config{Dashboard: &DashboardConfig{RecentPRWindowDays: p}}).RecentPRWindowDays()
	}

	assert.Equal(t, RecentPRWindowDaysDefault, (*Config)(nil).RecentPRWindowDays(), "nil → default")
	assert.Equal(t, RecentPRWindowDaysDefault, (&Config{}).RecentPRWindowDays(), "no block → default")
	assert.Equal(t, RecentPRWindowDaysDefault, days(nil), "absent key → default")
	assert.Equal(t, 0, days(ip(0)), "explicit 0 → filter off, not default")
	assert.Equal(t, 7, days(ip(7)))
	assert.Equal(t, RecentPRWindowDaysMax, days(ip(365)), "an over-long window clamps")
	assert.Equal(t, 0, days(ip(-5)), "a negative window reads as off")

	clean, err := json.Marshal(&Config{})
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "recent_pr_window_days")

	t.Setenv("HOME", t.TempDir())
	require.NoError(t, Save(&Config{Dashboard: &DashboardConfig{RecentPRWindowDays: ip(0)}}))
	loaded, err := Load()
	require.NoError(t, err)
	assert.Equal(t, 0, loaded.RecentPRWindowDays(), "an explicit 0 is not lost to omitempty")
}

// TestLinearProxyConfigured covers the predicate the permission catalog uses,
// which is deliberately broader than LinearProxyEnabled.
//
// The two answer different questions. Enabled is "is the operator's global team
// policy set", one half of an authorization decision. Configured is "could the
// Linear proxy work on this host at all" — and that is the right test for
// showing a slug, because a slug the catalog omits is one nobody can grant.
func TestLinearProxyConfigured(t *testing.T) {
	cfg := func(p *LinearProxyConfig) *Config {
		return &Config{Agent: &AgentConfig{LinearProxy: p}}
	}

	assert.False(t, (&Config{}).LinearProxyConfigured(), "nil-safe, and nothing configured")
	assert.False(t, cfg(&LinearProxyConfig{}).LinearProxyConfigured())

	assert.True(t, cfg(&LinearProxyConfig{AllowedTeams: []string{"TCL"}}).LinearProxyConfigured())
	assert.True(t, cfg(&LinearProxyConfig{APIKeyFile: "~/key.txt"}).LinearProxyConfigured(),
		"a key with no allow-list is a scope-only posture, which is supported")
	assert.True(t, cfg(&LinearProxyConfig{
		Workspaces: []LinearWorkspaceConfig{{Name: "acme", APIKeyFile: "~/k", Teams: []string{"ACM"}}},
	}).LinearProxyConfigured())

	assert.False(t, cfg(&LinearProxyConfig{}).LinearProxyEnabled(),
		"Enabled stays what it was: the global team policy alone")
	assert.True(t, cfg(&LinearProxyConfig{AllowedTeams: []string{"TCL"}}).LinearProxyEnabled())
	assert.False(t, cfg(&LinearProxyConfig{APIKeyFile: "~/key.txt"}).LinearProxyEnabled(),
		"a key is not a team policy, which is exactly why Configured exists separately")
}

func TestAWBProxyLegacyAllowedProjectsRemainEffectiveAndRoundTrip(t *testing.T) {
	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"agent":{"awb_proxy":{"url":"https://awb.example","allowed_projects":["AWB"]}}}`), &cfg))

	resolved := cfg.ResolvedAWBProxy()
	assert.Equal(t, []string{"awb"}, resolved.AllowedWorkspaces)

	roundTrip, err := json.Marshal(&cfg)
	require.NoError(t, err)
	assert.Contains(t, string(roundTrip), `"allowed_projects":["AWB"]`,
		"saving an older config must not silently discard its allow-list")
}

func TestAWBReadyPollingNormalizesWorkspaceAndRoundTrips(t *testing.T) {
	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"agent":{"awb_proxy":{"url":"https://awb.example/","username":"worker","allow_write":true,"allowed_workspaces":["TCL"],"ready_polling":{" Builders ":{"workspace":" TCL ","labels":["backend","urgent"],"group":"builders","cwd":"/repo","worktree":true,"monitor_commit":true}}}}}`), &cfg))
	resolved := cfg.ResolvedAWBProxy()
	require.Contains(t, resolved.ReadyPolling, "builders")
	assert.Equal(t, "tcl", resolved.ReadyPolling["builders"].Workspace)
	assert.Equal(t, []string{"backend", "urgent"}, resolved.ReadyPolling["builders"].Labels)
	assert.Equal(t, "builders", resolved.ReadyPolling["builders"].Group)
	assert.True(t, resolved.ReadyPolling["builders"].MonitorCommit)
	assert.Equal(t, "https://awb.example", resolved.URL)
	raw, err := json.Marshal(&cfg)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"ready_polling"`)
	assert.Contains(t, string(raw), `"monitor_commit":true`)
}

func TestAWBReadyPollingNewOptionsRoundTrip(t *testing.T) {
	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"agent":{"awb_proxy":{"ready_polling":{"builders":{"workspace":"tcl","group":"builders","cwd":"/repo","monitor_close":true,"skip_epics":true}}}}}`), &cfg))
	polling := cfg.ResolvedAWBProxy().ReadyPolling["builders"]
	assert.True(t, polling.MonitorClose)
	assert.True(t, polling.SkipEpics)
	raw, err := json.Marshal(&cfg)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"monitor_close":true`)
	assert.Contains(t, string(raw), `"skip_epics":true`)
}

func TestAWBReadyPollingHarnessAcceptsOneNameOrAFallbackChain(t *testing.T) {
	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"agent":{"awb_proxy":{"ready_polling":{`+
		`"single":{"workspace":"tcl","group":"one","cwd":"/one","harness":"codex"},`+
		`"chain":{"workspace":"tcl","labels":["frontend"],"group":"two","cwd":"/two","harness":[" codex ","claude","codex",""]}}}}}`), &cfg))
	resolved := cfg.ResolvedAWBProxy()
	assert.Equal(t, HarnessList{"codex"}, resolved.ReadyPolling["single"].Harness,
		"the historical single-string form keeps working unchanged")
	assert.Equal(t, HarnessList{"codex", "claude"}, resolved.ReadyPolling["chain"].Harness,
		"a chain is trimmed and de-duplicated but keeps the operator's fallback order")

	raw, err := json.Marshal(&cfg)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"harness":"codex"`,
		"a save must not rewrite a single harness into a one-element list")
	assert.Contains(t, string(raw), `"harness":[" codex ","claude","codex",""]`,
		"marshalling reproduces the configured list; normalization is a read-time view")
}

func TestAWBReadyPollingHarnessRejectsANonStringEntry(t *testing.T) {
	var cfg Config
	err := json.Unmarshal([]byte(`{"agent":{"awb_proxy":{"ready_polling":{"one":{"workspace":"tcl","group":"one","cwd":"/one","harness":7}}}}}`), &cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "harness must be a string or a list of strings")
}

func TestValidateAWBReadyPollingRejectsDuplicateNormalizedProcesses(t *testing.T) {
	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"agent":{"awb_proxy":{"ready_polling":{"BUILD":{"workspace":"tcl","group":"one","cwd":"/one"}," build ":{"workspace":"tcl","group":"two","cwd":"/two"}}}}}`), &cfg))
	errs := Validate(&cfg)
	require.NotEmpty(t, errs)
	assert.Contains(t, strings.Join(errs, " | "), "normalize to the same process")
}

func TestValidateAWBReadyPollingAllowsDisjointLabelsForSameWorkspace(t *testing.T) {
	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"agent":{"awb_proxy":{"ready_polling":{"backend":{"workspace":"tcl","labels":["backend"],"group":"one","cwd":"/one"},"frontend":{"workspace":"tcl","labels":["frontend"],"group":"two","cwd":"/two"}}}}}`), &cfg))
	assert.Empty(t, Validate(&cfg))
}

func TestValidateAWBReadyPollingRejectsOverlappingLabelsForSameWorkspace(t *testing.T) {
	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"agent":{"awb_proxy":{"ready_polling":{"one":{"workspace":"tcl","labels":["backend","urgent"],"group":"one","cwd":"/one"},"two":{"workspace":"tcl","labels":["urgent"],"group":"two","cwd":"/two"}}}}}`), &cfg))
	assert.Contains(t, strings.Join(Validate(&cfg), " | "), "disjoint non-empty label filters")
}

// PresentPRNotification is the opt-in gate for the present-pr desktop
// banner: absent config, absent agent block, and an absent key all mean
// off, so an existing config file cannot start notifying on upgrade.
func TestPresentPRNotification(t *testing.T) {
	var nilCfg *Config
	assert.False(t, nilCfg.PresentPRNotification(), "a nil config notifies nothing")
	assert.False(t, (&Config{}).PresentPRNotification(), "no agent block means off")
	assert.False(t, (&Config{Agent: &AgentConfig{}}).PresentPRNotification(), "an absent key means off")
	assert.True(t, (&Config{Agent: &AgentConfig{PresentPRNotification: true}}).PresentPRNotification())
}

func TestAWBReadyPollingModelAndEffort(t *testing.T) {
	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"agent":{"awb_proxy":{"ready_polling":{"builders":{"workspace":"tcl","group":"builders","cwd":"/repo","model":" sonnet ","effort":" high "}}}}}`), &cfg))
	polling := cfg.ResolvedAWBProxy().ReadyPolling["builders"]
	assert.Equal(t, "sonnet", polling.Model)
	assert.Equal(t, "high", polling.Effort)
	raw, err := json.Marshal(polling)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"model":"sonnet"`)
	assert.Contains(t, string(raw), `"effort":"high"`)
}

func TestStatusSnapshotWindowValidation(t *testing.T) {
	for _, ms := range []int{0, 1, 1500, 60000, -1, 60001} {
		c := DefaultConfig()
		c.StatusSnapshot = &StatusSnapshotConfig{FreshnessMS: ms}
		found := false
		for _, problem := range Validate(c) {
			if strings.Contains(problem, "status_snapshot") {
				found = true
			}
		}
		assert.Equal(t, ms < 0 || ms > 60000, found, "freshness %d", ms)
	}
}

func TestCloseTerminalTab(t *testing.T) {
	var nilCfg *Config
	assert.True(t, nilCfg.CloseTerminalTab(TerminalTabSessionEnded, TerminalTabGroupTerminal))
	assert.True(t, nilCfg.CloseTerminalTab(TerminalTabSessionEnded, TerminalTabAgentTerminal))
	assert.False(t, nilCfg.CloseTerminalTab(TerminalTabSessionEnded, TerminalTabAgentWindow))
	assert.False(t, nilCfg.CloseTerminalTab(TerminalTabDetached, TerminalTabGroupTerminal))
	assert.False(t, nilCfg.CloseTerminalTab(TerminalTabSessionEnded, ""), "unknown target → false")

	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(
		`{"dashboard":{"close_terminal_tabs":{"session_ended":{"group_terminal":false,"agent_window":true},"detached":{"agent_terminal":true}}}}`),
		&cfg))
	assert.False(t, cfg.CloseTerminalTab(TerminalTabSessionEnded, TerminalTabGroupTerminal), "explicit opt-out")
	assert.True(t, cfg.CloseTerminalTab(TerminalTabSessionEnded, TerminalTabAgentTerminal), "absent cell keeps default")
	assert.True(t, cfg.CloseTerminalTab(TerminalTabSessionEnded, TerminalTabAgentWindow), "explicit opt-in")
	assert.True(t, cfg.CloseTerminalTab(TerminalTabDetached, TerminalTabAgentTerminal))
	assert.False(t, cfg.CloseTerminalTab(TerminalTabDetached, TerminalTabGroupTerminal))
}

func TestStewardAccessDefaultsAndValidates(t *testing.T) {
	var none *Config
	assert.Equal(t, StewardReadsOperator, none.StewardReads(), "operator-level reads by default")
	assert.Equal(t, StewardWritesMessaging, none.StewardWrites(), "messaging by default")

	c := &Config{Steward: &StewardConfig{Reads: StewardReadsFleet, Writes: StewardWritesWorkers}}
	assert.Equal(t, StewardReadsFleet, c.StewardReads())
	assert.Equal(t, StewardWritesWorkers, c.StewardWrites())
	assert.Empty(t, Validate(c))

	errs := strings.Join(Validate(&Config{Steward: &StewardConfig{Reads: "root", Writes: "all"}}), "\n")
	assert.Contains(t, errs, "steward.reads")
	assert.Contains(t, errs, "steward.writes")

	assert.Empty(t, none.StewardName())
	assert.Empty(t, (&Config{Steward: &StewardConfig{Name: "group:all"}}).StewardName(), "a hand edit cannot alias a group")
	assert.Empty(t, Validate(&Config{Steward: &StewardConfig{Name: "Mr Jeeves"}}))
	for _, name := range []string{"group:all", "a/b", "a  b", "x@y", strings.Repeat("x", MaxStewardNameLen+1)} {
		assert.Contains(t, strings.Join(Validate(&Config{Steward: &StewardConfig{Name: name}}), "\n"), "steward.name", name)
	}

	assert.Empty(t, none.StewardStartupPrompt())
	c = &Config{Steward: &StewardConfig{StartupPrompt: " Reply in Swedish.\n"}}
	assert.Equal(t, "Reply in Swedish.", c.StewardStartupPrompt())
	assert.Empty(t, Validate(c))
	assert.Contains(t, strings.Join(Validate(&Config{Steward: &StewardConfig{StartupPrompt: strings.Repeat("x", MaxStewardStartupPromptLen+1)}}), "\n"), "steward.startup_prompt")
	assert.Contains(t, strings.Join(Validate(&Config{Steward: &StewardConfig{StartupPrompt: "a\x1bb"}}), "\n"), "steward.startup_prompt")
	assert.Contains(t, strings.Join(Validate(&Config{Steward: &StewardConfig{StartupPrompt: "a\r\nb"}}), "\n"), "steward.startup_prompt", "a summon refuses \\r")

	assert.Empty(t, none.StewardDir())
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, "code", "repo"), (&Config{Steward: &StewardConfig{Dir: " ~/code/repo/ "}}).StewardDir())
	assert.Equal(t, "/srv/work", (&Config{Steward: &StewardConfig{Dir: "/srv//work"}}).StewardDir())
	assert.Empty(t, Validate(&Config{Steward: &StewardConfig{Dir: "~/code"}}))
	for _, dir := range []string{"relative/dir", "~other/dir", "/a\x07b"} {
		assert.Contains(t, strings.Join(Validate(&Config{Steward: &StewardConfig{Dir: dir}}), "\n"), "steward.dir", dir)
	}
	assert.Empty(t, (&Config{Steward: &StewardConfig{Dir: "relative"}}).StewardDir(), "an unusable path falls back to the default")

	assert.Empty(t, none.StewardDefaultPermissions())
	c = &Config{Steward: &StewardConfig{DefaultPermissions: []string{" agent.spawn ", ""}}}
	assert.Equal(t, []string{"agent.spawn"}, c.StewardDefaultPermissions())

	// A legacy slug is upgraded here too, with no agent block present.
	c = &Config{Steward: &StewardConfig{DefaultPermissions: []string{"groups.own"}}}
	assert.True(t, canonicalizePermissionNames(c))
	assert.Equal(t, []string{"groups.owners.manage"}, c.Steward.DefaultPermissions)
}

func TestSnapAssist(t *testing.T) {
	assert.True(t, (*Config)(nil).SnapAssist())
	assert.True(t, (&Config{}).SnapAssist())
	assert.False(t, (&Config{Dashboard: &DashboardConfig{NoSnapAssist: true}}).SnapAssist())
}

func TestWindowControls(t *testing.T) {
	var unset *Config
	assert.Equal(t, "auto", unset.WindowControls())
	for _, tc := range []struct{ in, want string }{
		{"", "auto"}, {"auto", "auto"}, {"beos", "auto"}, {"macos", "macos"},
		{"windows", "windows"}, {"linux", "linux"}, {"classic", "classic"},
		{"standard", "standard"}, {"os", "os"},
	} {
		c := &Config{Dashboard: &DashboardConfig{WindowControls: tc.in}}
		assert.Equal(t, tc.want, c.WindowControls(), tc.in)
	}
}

func TestOverlayBackdrop(t *testing.T) {
	var unset *Config
	assert.Equal(t, "dim", unset.OverlayBackdrop())
	for _, tc := range []struct{ in, want string }{{"", "dim"}, {"dim", "dim"}, {"blur", "blur"}, {"both", "both"}, {"none", "none"}, {"bogus", "dim"}} {
		c := &Config{Dashboard: &DashboardConfig{OverlayBackdrop: tc.in}}
		assert.Equal(t, tc.want, c.OverlayBackdrop(), tc.in)
	}
}

// TestDictationSendPhrase covers the default, the explicit off and the
// cleanup of a hand-edited phrase.
func TestDictationSendPhrase(t *testing.T) {
	var nilConfig *Config
	assert.Equal(t, DictationSendPhraseDefault, nilConfig.DictationSendPhrase())
	assert.Equal(t, DictationSendPhraseDefault, (&Config{Dashboard: &DashboardConfig{}}).DictationSendPhrase())
	phrase := func(value string) string {
		return (&Config{Dashboard: &DashboardConfig{DictationSendPhrase: &value}}).DictationSendPhrase()
	}
	assert.Equal(t, "", phrase(""))
	assert.Equal(t, "", phrase("   "))
	assert.Equal(t, "skicka nu", phrase("  skicka \t nu "))
	assert.Len(t, []rune(phrase(strings.Repeat("å", 100))), DictationSendPhraseMaxRunes)
}

// TestVoice covers opt-in staying off, the phrase list and the guards.
func TestVoice(t *testing.T) {
	var nilConfig *Config
	off := nilConfig.Voice()
	assert.False(t, off.WakeEnabled)
	assert.Zero(t, off.SilenceSendSeconds)
	assert.True(t, *off.MarkDictated, "dictated messages are marked by default")
	assert.Equal(t, []VoicePhrase{{Action: VoiceActionSend, Phrase: "send now"}, {Action: VoiceActionWake}, {Action: VoiceActionSteward}, {Action: VoiceActionStop, Phrase: "stop listening"}}, off.Phrases,
		"the send and stop phrases are on by default and the wake phrases off")
	assert.False(t, off.ContinuousEnabled, "continuous mode is off by default")
	assert.Equal(t, ContinuousIdleSecondsDefault, off.ContinuousIdleSeconds)

	voice := func(v VoiceConfig) VoiceConfig { return (&Config{Dashboard: &DashboardConfig{Voice: &v}}).Voice() }
	phrase := func(v VoiceConfig, action string) string {
		for _, p := range v.Phrases {
			if p.Action == action {
				return p.Phrase
			}
		}
		return "missing"
	}
	assert.False(t, *voice(VoiceConfig{MarkDictated: new(false)}).MarkDictated)

	assert.Equal(t, ContinuousIdleSecondsMin, voice(VoiceConfig{ContinuousIdleSeconds: 1}).ContinuousIdleSeconds)
	assert.Equal(t, ContinuousIdleSecondsMax, voice(VoiceConfig{ContinuousIdleSeconds: 90000}).ContinuousIdleSeconds)

	assert.Zero(t, off.CommaPauseSeconds, "pause punctuation is off by default")
	assert.Zero(t, off.PeriodPauseSeconds)
	pauses := voice(VoiceConfig{CommaPauseSeconds: 0.7, PeriodPauseSeconds: 99})
	assert.Equal(t, 0.7, pauses.CommaPauseSeconds)
	assert.Equal(t, VoicePauseSecondsMax, pauses.PeriodPauseSeconds)
	assert.Equal(t, VoicePauseSecondsMin, voice(VoiceConfig{CommaPauseSeconds: 0.01}).CommaPauseSeconds)

	wakeOn := VoicePhrase{Action: VoiceActionWake, Phrase: "hey tofu", Enabled: new(true)}
	on := voice(VoiceConfig{WakeEnabled: true, SilenceSendSeconds: 1, Phrases: []VoicePhrase{wakeOn}})
	assert.True(t, on.WakeEnabled)
	assert.Equal(t, "hey tofu", phrase(on, VoiceActionWake))
	assert.Equal(t, SilenceSendSecondsMin, on.SilenceSendSeconds)
	assert.Equal(t, SilenceSendSecondsMax, voice(VoiceConfig{SilenceSendSeconds: 900}).SilenceSendSeconds)

	wakeSaying := func(words string) VoicePhrase {
		return VoicePhrase{Action: VoiceActionWake, Phrase: words, Enabled: new(true)}
	}
	same := voice(VoiceConfig{WakeEnabled: true, Phrases: []VoicePhrase{wakeSaying("Send  Now")}})
	assert.False(t, same.WakeEnabled, "a wake phrase equal to the send phrase is off")
	assert.Equal(t, "", phrase(same, VoiceActionWake))
	assert.False(t, voice(VoiceConfig{WakeEnabled: true, Phrases: []VoicePhrase{wakeSaying("")}}).WakeEnabled)

	listenerOnly := voice(VoiceConfig{WakeEnabled: true})
	assert.False(t, listenerOnly.WakeEnabled, "the listener needs an active wake phrase")
	phraseOnly := voice(VoiceConfig{Phrases: []VoicePhrase{wakeOn}})
	assert.False(t, phraseOnly.WakeEnabled, "an active wake phrase needs the listener")
	assert.Equal(t, "hey tofu", phrase(phraseOnly, VoiceActionWake))

	stopAs := func(words string) VoicePhrase { return VoicePhrase{Action: VoiceActionStop, Phrase: words} }
	assert.Equal(t, "", phrase(voice(VoiceConfig{Phrases: []VoicePhrase{stopAs("Send Now")}}), VoiceActionStop), "a stop phrase equal to the send phrase is off")
	assert.Equal(t, "", phrase(voice(VoiceConfig{Phrases: []VoicePhrase{wakeOn, stopAs("hey tofu")}}), VoiceActionStop), "a stop phrase equal to the wake phrase is off")

	stewardOn := func(words string) VoicePhrase {
		return VoicePhrase{Action: VoiceActionSteward, Phrase: words, Enabled: new(true)}
	}
	stewardOnly := voice(VoiceConfig{WakeEnabled: true, Phrases: []VoicePhrase{stewardOn("hey stewie")}})
	assert.True(t, stewardOnly.WakeEnabled, "either wake phrase gives the listener something to hear")
	assert.Equal(t, "hey stewie", phrase(stewardOnly, VoiceActionSteward))
	assert.Equal(t, "", phrase(voice(VoiceConfig{Phrases: []VoicePhrase{{Action: VoiceActionSteward, Phrase: "hey stewie"}}}), VoiceActionSteward), "the Steward phrase is off by default")
	assert.Equal(t, "", phrase(voice(VoiceConfig{WakeEnabled: true, Phrases: []VoicePhrase{wakeOn, stewardOn("Hey  Tofu")}}), VoiceActionSteward), "the two wake phrases must differ")
	assert.Equal(t, "", phrase(voice(VoiceConfig{Phrases: []VoicePhrase{stewardOn("stop listening")}}), VoiceActionStop), "a stop phrase equal to the Steward phrase is off")

	sendOff := VoicePhrase{Action: VoiceActionSend, Phrase: "over", Enabled: new(false)}
	assert.Equal(t, "", phrase(voice(VoiceConfig{Phrases: []VoicePhrase{sendOff}}), VoiceActionSend), "an off phrase matches nothing")
	freed := voice(VoiceConfig{WakeEnabled: true, Phrases: []VoicePhrase{sendOff, wakeSaying("over")}})
	assert.True(t, freed.WakeEnabled, "an off send phrase doesn't clash with the wake phrase")
	assert.Equal(t, "over", phrase(freed, VoiceActionWake))
	unset := voice(VoiceConfig{Phrases: []VoicePhrase{{Action: VoiceActionSend, Phrase: "over"}, {Action: VoiceActionWake, Phrase: "yo"}}})
	assert.Equal(t, "over", phrase(unset, VoiceActionSend), "no Enabled keeps the default on")
	assert.Equal(t, "", phrase(unset, VoiceActionWake), "no Enabled keeps the default off")

	legacy := ""
	cfg := &Config{Dashboard: &DashboardConfig{DictationSendPhrase: &legacy}}
	assert.Equal(t, "", phrase(cfg.Voice(), VoiceActionSend), "the earlier key still counts")
	cfg.Dashboard.Voice = &VoiceConfig{Phrases: []VoicePhrase{{Action: VoiceActionSend, Phrase: "over"}, {Action: "unknown", Phrase: "x"}}}
	assert.Equal(t, "over", phrase(cfg.Voice(), VoiceActionSend), "the list wins")
	assert.Len(t, cfg.Voice().Phrases, len(VoicePhraseDefaults))
}

func TestSidePanelTuning(t *testing.T) {
	def := (*Config)(nil).SidePanelTuning()
	assert.Equal(t, SidePanelTuning{
		PredictivePeek: true, GrowingPeek: false, EdgeZonePx: 32, RetractMs: 500,
		PredictMinSpeed: 1200, PredictSpeedDistancePx: 600, PredictMinSpeedFloor: 600,
		PredictMinReadings: 4, MinTravelPx: 80, BrakePercent: 70, PeekMinPx: 48,
	}, def, "nil → today's defaults")
	assert.Equal(t, def, (&Config{Dashboard: &DashboardConfig{}}).SidePanelTuning(), "absent keys → defaults")
	off, big, neg, slow := false, 100000, -5, 300
	got := (&Config{Dashboard: &DashboardConfig{
		SidePanelPredictivePeek: &off, SidePanelGrowingPeek: &off,
		SidePanelEdgeZonePx: &big, SidePanelRetractMs: &neg, SidePanelBrakePercent: &big,
		SidePanelPredictMinSpeed: &slow,
	}}).SidePanelTuning()
	assert.False(t, got.PredictivePeek)
	assert.False(t, got.GrowingPeek)
	on := true
	assert.True(t, (&Config{Dashboard: &DashboardConfig{SidePanelGrowingPeek: &on}}).SidePanelTuning().GrowingPeek,
		"the growing peek is off by default, on when set (tcl-bg5qm1)")
	assert.Equal(t, 200, got.EdgeZonePx, "clamped to the max")
	assert.Equal(t, SidePanelTuningLimits["retract_ms"].Min, got.RetractMs, "clamped to the min")
	assert.Equal(t, 100, got.BrakePercent)
	assert.Equal(t, 300, got.PredictMinSpeedFloor, "the floor never exceeds the minimum speed")
}

// The task board defaults on; an explicit false turns it off. Nil-safe.
func TestTaskboardEnabledDefaultsOn(t *testing.T) {
	var nilCfg *Config
	assert.True(t, nilCfg.TaskboardEnabled())
	assert.True(t, (&Config{}).TaskboardEnabled())
	assert.True(t, (&Config{Features: &FeaturesConfig{}}).TaskboardEnabled())
	assert.True(t, (&Config{Features: &FeaturesConfig{Taskboard: new(true)}}).TaskboardEnabled())
	assert.False(t, (&Config{Features: &FeaturesConfig{Taskboard: new(false)}}).TaskboardEnabled())
}
