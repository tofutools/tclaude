package agentd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

func TestPlanSandboxProfileAccessDisclosesUnmaterializedSocketEntries(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	regular := filepath.Join(root, "regular")
	require.NoError(t, os.WriteFile(regular, []byte("not a socket"), 0o600))
	missing := filepath.Join(root, "missing.sock")
	unmatched := filepath.Join(root, "future-*.sock")
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		UnixSockets: &sandboxpolicy.UnixSocketRules{
			Mode: sandboxpolicy.AccessModeList,
			Allow: []sandboxpolicy.SocketAllowEntry{
				{Path: missing},
				{Path: regular},
				{PathGlob: unmatched},
			},
		},
	}}

	notices, failure := planSandboxProfileAccessForLaunch(
		harness.CodexName,
		harness.SandboxManagedProfile,
		snapshot,
		string(sandboxpolicy.ImplementationHarnessBuiltin),
		session.ModelTransportLaunchContext{},
		false,
	)
	require.Nil(t, failure)
	var notice *sandboxpolicy.AccessNotice
	for i := range notices {
		if notices[i].Class == sandboxpolicy.AccessNoticeClassLaunch {
			notice = &notices[i]
			break
		}
	}
	require.NotNil(t, notice)
	require.NotNil(t, snapshot.UnixSocketMaterialization)
	require.Empty(t, snapshot.UnixSocketMaterialization.Paths)
	require.Equal(t, []string{missing, regular, unmatched},
		snapshot.UnixSocketMaterialization.Unmaterialized)
	require.Contains(t, snapshot.Effective.AccessNotices, *notice)
	require.Equal(t, sandboxpolicy.AccessNoticeClassLaunch, notice.Class)
	require.Equal(t, sandboxpolicy.AccessNoticeReasonUnmaterializedEntries, notice.Reason)
	require.Equal(t, []int{0, 1, 2}, notice.Entries)
	for _, selector := range []string{missing, regular, unmatched} {
		require.True(t, strings.Contains(notice.Detail, selector),
			"launch notice must name unmaterialized selector %q: %s",
			selector, notice.Detail)
	}
}

func TestPlanSandboxProfileAccessResolvesInheritedClaudeSandboxSettings(t *testing.T) {
	home := t.TempDir()
	managed := t.TempDir()
	t.Setenv("HOME", home)
	t.Cleanup(harness.SetClaudeManagedSettingsRootForTest(managed))
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		UnixSockets: &sandboxpolicy.UnixSocketRules{Mode: sandboxpolicy.AccessModeOpen},
	}}
	preflight := func() *spawnFailure {
		_, failure := planSandboxProfileAccessForLaunch(
			harness.DefaultName,
			harness.ClaudeSandboxInherit,
			snapshot,
			string(sandboxpolicy.ImplementationHarnessBuiltin),
			session.ModelTransportLaunchContext{Cwd: home},
			false,
		)
		return failure
	}

	require.NotNil(t, preflight(), "an actually unconfigured native sandbox must still fail closed")
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(home, ".claude", "settings.json"),
		[]byte(`{"sandbox":{"enabled":true}}`),
		0o600,
	))
	failure := preflight()
	require.Nil(t, failure,
		"the next preflight must pick up changed Claude settings for inherited builtin sandbox mode")

	project := filepath.Join(home, "project")
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".claude"), 0o755))
	projectSettings := filepath.Join(project, ".claude", "settings.json")
	require.NoError(t, os.WriteFile(projectSettings, nil, 0o600))
	_, failure = planSandboxProfileAccessForLaunch(
		harness.DefaultName,
		harness.ClaudeSandboxInherit,
		snapshot,
		string(sandboxpolicy.ImplementationHarnessBuiltin),
		session.ModelTransportLaunchContext{Cwd: project},
		false,
	)
	require.Nil(t, failure,
		"an empty higher-precedence settings file is a no-op and must not block composition")

	require.NoError(t, os.WriteFile(
		projectSettings,
		[]byte(`{"sandbox":`),
		0o600,
	))
	_, failure = planSandboxProfileAccessForLaunch(
		harness.DefaultName,
		harness.ClaudeSandboxInherit,
		snapshot,
		string(sandboxpolicy.ImplementationHarnessBuiltin),
		session.ModelTransportLaunchContext{Cwd: project},
		false,
	)
	require.NotNil(t, failure,
		"an unreadable higher-precedence settings tier must not count as positive sandbox evidence")
	require.Contains(t, failure.Msg, "higher-precedence Claude settings could not be verified")
}

func TestPlanSandboxProfileAccessPersistsDetectedProbeWhenVerdictCannotFlip(t *testing.T) {
	oldProbe := probeFilteredNetworkPrerequisite
	oldVerdict := resolveTclaudeLayerAccessVerdict
	t.Cleanup(func() {
		probeFilteredNetworkPrerequisite = oldProbe
		resolveTclaudeLayerAccessVerdict = oldVerdict
	})
	resolveTclaudeLayerAccessVerdict = func(
		string, sandboxpolicy.NetworkPosture, sandboxpolicy.RootPosture,
		sandboxpolicy.NetworkEngine,
	) (harness.LaunchOSSandbox, error) {
		return harness.LaunchOSSandbox{State: "on", Source: "test bwrap"}, nil
	}
	probeFilteredNetworkPrerequisite = func() session.FilteredNetworkPrerequisite {
		return session.FilteredNetworkPrerequisite{
			Detected: true,
			Detail:   "namespace execution passed; pasta and nft executables found; gateway not verified",
		}
	}
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		Network: &sandboxpolicy.NetworkRules{
			Mode: sandboxpolicy.AccessModeList,
			Allow: []sandboxpolicy.NetworkAllowEntry{{
				CIDR: "192.0.2.0/24", Ports: []int{443},
			}},
		},
	}}

	notices, failure := planSandboxProfileAccessForLaunch(
		harness.DefaultName,
		harness.ClaudeSandboxOff,
		snapshot,
		string(sandboxpolicy.ImplementationTclaudeLayer),
		session.ModelTransportLaunchContext{},
		false,
	)
	if runtime.GOOS == "darwin" {
		require.NotNil(t, failure, "macOS never widens a list it can't apply")
		require.Equal(t, harness.DarwinNetworkListRefusal, failure.Msg)
		return
	}
	require.Nil(t, failure)
	require.Len(t, notices, 2)
	require.Equal(t, "no_mechanism", notices[0].Reason,
		"a non-filtered launch verdict must retain the widening authority")
	require.Equal(t, sandboxpolicy.AccessNoticeReasonFilteredPrerequisite, notices[1].Reason)
	require.Contains(t, notices[1].Detail, "prerequisite probe: detected")
	require.Contains(t, notices[1].Detail, "launch cannot consume")
	require.Contains(t, notices[1].Detail, "outbound remains open")
	require.Contains(t, snapshot.Effective.AccessNotices, notices[0])
	require.Contains(t, snapshot.Effective.AccessNotices, notices[1])

	planned, err := sandboxpolicy.PlannedEffectiveAccessAxes(snapshot.Effective)
	require.NoError(t, err)
	require.Equal(t, sandboxpolicy.AccessModeOpen, planned.Network.Mode,
		"a ready probe without a filtered launch verdict must not activate enforcement")
}

func TestPlanSandboxProfileAccessAllowsResolvedOrUnknownOpenCodeProvider(t *testing.T) {
	testharness.ClearModelTransportProxyEnv(t)
	oldProbe := probeFilteredNetworkPrerequisite
	oldVerdict := resolveTclaudeLayerAccessVerdict
	t.Cleanup(func() {
		probeFilteredNetworkPrerequisite = oldProbe
		resolveTclaudeLayerAccessVerdict = oldVerdict
	})
	resolveTclaudeLayerAccessVerdict = func(
		_ string, posture sandboxpolicy.NetworkPosture, _ sandboxpolicy.RootPosture,
		_ sandboxpolicy.NetworkEngine,
	) (harness.LaunchOSSandbox, error) {
		return harness.LaunchOSSandbox{
			State: "on", Source: "test bwrap",
			FilteredNetwork: posture == sandboxpolicy.NetworkFiltered,
		}, nil
	}
	newSnapshot := func() *sandboxpolicy.Snapshot {
		return &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
			Environment: []sandboxpolicy.EnvironmentEntry{{
				Name:  "OPENCODE_CONFIG_CONTENT",
				Value: `{"enabled_providers":["corp"],"provider":{"corp":{"npm":"@ai-sdk/openai-compatible","whitelist":["model"],"models":{"model":{}},"options":{"baseURL":"https://models.example","apiKey":"test-key"}}}}`,
			}},
			Network: &sandboxpolicy.NetworkRules{
				Mode: sandboxpolicy.AccessModeList,
				Allow: []sandboxpolicy.NetworkAllowEntry{{
					Domain: "models.example", Ports: []int{443},
				}},
			},
		}}
	}

	probeFilteredNetworkPrerequisite = func() session.FilteredNetworkPrerequisite {
		return session.FilteredNetworkPrerequisite{
			Detected: false,
			Detail:   "pasta unavailable",
		}
	}
	notices, failure := planSandboxProfileAccessForLaunch(
		harness.OpenCodeName,
		harness.OpenCodeSandboxTclaudeLayer,
		newSnapshot(),
		string(sandboxpolicy.ImplementationTclaudeLayer),
		session.ModelTransportLaunchContext{},
		false,
	)
	require.Nil(t, failure)
	if runtime.GOOS == "darwin" {
		// The proxy applies the list and needs no pasta.
		require.Len(t, notices, 1)
		require.Equal(t, "filtered_model_transport", notices[0].Reason)
	} else {
		require.Len(t, notices, 2)
		require.Equal(t, "no_mechanism", notices[0].Reason)
		require.Contains(t, notices[1].Detail, "prerequisite probe: unavailable")
	}

	probeFilteredNetworkPrerequisite = func() session.FilteredNetworkPrerequisite {
		return session.FilteredNetworkPrerequisite{
			Detected: true,
			Detail:   "namespace, pasta, and nft detected",
		}
	}
	_, failure = planSandboxProfileAccessForLaunch(
		harness.OpenCodeName,
		harness.OpenCodeSandboxTclaudeLayer,
		newSnapshot(),
		string(sandboxpolicy.ImplementationTclaudeLayer),
		session.ModelTransportLaunchContext{Model: "corp/model"},
		false,
	)
	require.Nil(t, failure)

	unknownRoute := newSnapshot()
	unknownRoute.Effective.Environment = nil
	_, failure = planSandboxProfileAccessForLaunch(
		harness.OpenCodeName,
		harness.OpenCodeSandboxTclaudeLayer,
		unknownRoute,
		string(sandboxpolicy.ImplementationTclaudeLayer),
		session.ModelTransportLaunchContext{Model: "openai/gpt-5.6-sol"},
		false,
	)
	require.Nil(t, failure,
		"unknown model-host coverage must not prevent an OpenCode launch")
}

func TestPlanSandboxProfileAccessPrivateNetworkReportsExactProbeFailure(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("private routed networking is Linux-only")
	}
	oldProbe := probeFilteredNetworkPrerequisite
	t.Cleanup(func() { probeFilteredNetworkPrerequisite = oldProbe })
	probeFilteredNetworkPrerequisite = func() session.FilteredNetworkPrerequisite {
		return session.FilteredNetworkPrerequisite{
			Detail: "rootless pasta is required: executable file not found in $PATH",
		}
	}
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		Network: &sandboxpolicy.NetworkRules{
			Mode:      sandboxpolicy.AccessModeOpen,
			Namespace: sandboxpolicy.NetworkNamespacePrivate,
		},
	}}

	_, failure := planSandboxProfileAccessForLaunch(
		harness.OpenCodeName,
		harness.OpenCodeSandboxTclaudeLayer,
		snapshot,
		string(sandboxpolicy.ImplementationTclaudeLayer),
		session.ModelTransportLaunchContext{},
		false,
	)
	require.NotNil(t, failure)
	require.Contains(t, failure.Msg,
		"rootless pasta is required: executable file not found in $PATH")
}

func TestPlanSandboxProfileAccessPrivateDenyAllSkipsRoutedGatewayProbe(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("private networking is Linux-only")
	}
	oldProbe := probeFilteredNetworkPrerequisite
	oldVerdict := resolveTclaudeLayerAccessVerdict
	t.Cleanup(func() {
		probeFilteredNetworkPrerequisite = oldProbe
		resolveTclaudeLayerAccessVerdict = oldVerdict
	})
	probeFilteredNetworkPrerequisite = func() session.FilteredNetworkPrerequisite {
		t.Fatal("deny-all must not probe the routed pasta/nft gateway")
		return session.FilteredNetworkPrerequisite{}
	}
	var gotPosture sandboxpolicy.NetworkPosture
	resolveTclaudeLayerAccessVerdict = func(
		_ string, posture sandboxpolicy.NetworkPosture, _ sandboxpolicy.RootPosture,
		_ sandboxpolicy.NetworkEngine,
	) (harness.LaunchOSSandbox, error) {
		gotPosture = posture
		return harness.LaunchOSSandbox{State: "on", Source: "test isolated bwrap"}, nil
	}
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		Network: &sandboxpolicy.NetworkRules{
			Mode:      sandboxpolicy.AccessModeClosed,
			Namespace: sandboxpolicy.NetworkNamespacePrivate,
		},
	}}

	notices, failure := planSandboxProfileAccessForLaunch(
		harness.CodexName, harness.SandboxDangerFull, snapshot,
		string(sandboxpolicy.ImplementationTclaudeLayer),
		session.ModelTransportLaunchContext{}, false,
	)
	require.Nil(t, failure)
	assert.Empty(t, notices)
	assert.Equal(t, sandboxpolicy.NetworkIsolatedWithAgentd, gotPosture)
}

func TestPlanSandboxProfileAccessRootOnlyUsesConstructedRootAndRefusesUnsupportedTargets(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("explicit constructed roots are Linux-only")
	}
	oldVerdict := resolveTclaudeLayerAccessVerdict
	t.Cleanup(func() { resolveTclaudeLayerAccessVerdict = oldVerdict })
	var gotRoot sandboxpolicy.RootPosture
	resolveTclaudeLayerAccessVerdict = func(
		_ string, _ sandboxpolicy.NetworkPosture, root sandboxpolicy.RootPosture,
		_ sandboxpolicy.NetworkEngine,
	) (harness.LaunchOSSandbox, error) {
		gotRoot = root
		return harness.LaunchOSSandbox{State: "on", Source: "test constructed root"}, nil
	}
	newSnapshot := func() *sandboxpolicy.Snapshot {
		return &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
			FilesystemRoot: sandboxpolicy.FilesystemRootSeparate,
		}}
	}

	_, failure := planSandboxProfileAccessForLaunch(
		harness.CodexName, harness.SandboxDangerFull, newSnapshot(),
		string(sandboxpolicy.ImplementationTclaudeLayer),
		session.ModelTransportLaunchContext{}, false,
	)
	require.Nil(t, failure)
	assert.Equal(t, sandboxpolicy.RootConstructed, gotRoot)

	for _, implementation := range []sandboxpolicy.Implementation{
		sandboxpolicy.ImplementationHarnessBuiltin,
		sandboxpolicy.ImplementationResourceOnly,
		sandboxpolicy.ImplementationOff,
	} {
		_, failure = planSandboxProfileAccessForLaunch(
			harness.CodexName, harness.SandboxDangerFull, newSnapshot(),
			string(implementation), session.ModelTransportLaunchContext{}, false,
		)
		require.NotNil(t, failure, "implementation %s", implementation)
		assert.Equal(t, harness.SandboxCapabilityFilesystemRoot, failure.Kind)
	}
}

// TestPlanSandboxProfileAccessEnforcesOpenCodeLinuxDenyRows pins the launch
// side of the OpenCode deny activation: a default-allow profile carrying a deny
// row must resolve the filtered posture and keep that row, instead of omitting
// it and settling for host-open.
func TestPlanSandboxProfileAccessEnforcesOpenCodeLinuxDenyRows(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("filtered gateway capability is Linux-only")
	}
	testharness.ClearModelTransportProxyEnv(t)
	oldProbe := probeFilteredNetworkPrerequisite
	oldVerdict := resolveTclaudeLayerAccessVerdict
	t.Cleanup(func() {
		probeFilteredNetworkPrerequisite = oldProbe
		resolveTclaudeLayerAccessVerdict = oldVerdict
	})
	probeFilteredNetworkPrerequisite = func() session.FilteredNetworkPrerequisite {
		return session.FilteredNetworkPrerequisite{
			Detected: true,
			Detail:   "namespace, pasta, and nft detected",
		}
	}
	var resolvedPostures []sandboxpolicy.NetworkPosture
	resolveTclaudeLayerAccessVerdict = func(
		_ string, posture sandboxpolicy.NetworkPosture, _ sandboxpolicy.RootPosture,
		_ sandboxpolicy.NetworkEngine,
	) (harness.LaunchOSSandbox, error) {
		resolvedPostures = append(resolvedPostures, posture)
		return harness.LaunchOSSandbox{
			State: "on", Source: "test bwrap",
			FilteredNetwork: posture == sandboxpolicy.NetworkFiltered,
		}, nil
	}
	deny := []sandboxpolicy.NetworkAllowEntry{
		{CIDR: "192.0.2.0/24", Ports: []int{443}},
		{Domain: "blocked.example"},
	}
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		Environment: []sandboxpolicy.EnvironmentEntry{{
			Name:  "OPENCODE_CONFIG_CONTENT",
			Value: `{"enabled_providers":["corp"],"provider":{"corp":{"npm":"@ai-sdk/openai-compatible","whitelist":["model"],"models":{"model":{}},"options":{"baseURL":"https://models.example","apiKey":"test-key"}}}}`,
		}},
		Network: &sandboxpolicy.NetworkRules{
			Mode: sandboxpolicy.AccessModeOpen,
			Deny: deny,
		},
	}}
	notices, failure := planSandboxProfileAccessForLaunch(
		harness.OpenCodeName,
		harness.OpenCodeSandboxTclaudeLayer,
		snapshot,
		string(sandboxpolicy.ImplementationTclaudeLayer),
		session.ModelTransportLaunchContext{Model: "corp/model"},
		false,
	)
	require.Nil(t, failure)
	require.Contains(t, resolvedPostures, sandboxpolicy.NetworkFiltered,
		"an enforced deny must reach the filtered launch path")
	for _, notice := range notices {
		assert.NotEqual(t, "deny_selector_unsupported", notice.Reason)
		assert.NotEqual(t, "deny_ports_unsupported", notice.Reason)
	}
	planned, err := sandboxpolicy.PlannedEffectiveAccessAxes(snapshot.Effective)
	require.NoError(t, err)
	assert.Equal(t, deny, planned.Network.Deny,
		"the authored deny rows must survive capability planning intact")
}

func TestPlanSandboxProfileAccessMintsModelTransportFromLaunchContext(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("filtered gateway capability is Linux-only")
	}
	testharness.ClearModelTransportProxyEnv(t)
	oldProbe := probeFilteredNetworkPrerequisite
	oldVerdict := resolveTclaudeLayerAccessVerdict
	t.Cleanup(func() {
		probeFilteredNetworkPrerequisite = oldProbe
		resolveTclaudeLayerAccessVerdict = oldVerdict
	})
	probeFilteredNetworkPrerequisite = func() session.FilteredNetworkPrerequisite {
		return session.FilteredNetworkPrerequisite{
			Detected: true,
			Detail:   "namespace, pasta, and nft detected",
		}
	}
	resolveTclaudeLayerAccessVerdict = func(
		string, sandboxpolicy.NetworkPosture, sandboxpolicy.RootPosture,
		sandboxpolicy.NetworkEngine,
	) (harness.LaunchOSSandbox, error) {
		return harness.LaunchOSSandbox{
			State: "on", Source: "test filtered bwrap", FilteredNetwork: true,
		}, nil
	}
	codexHome := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(codexHome, "auth.json"), []byte(
		`{"auth_mode":"apikey","OPENAI_API_KEY":"test-key"}`), 0o600))
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		Environment: []sandboxpolicy.EnvironmentEntry{{
			Name: "CODEX_HOME", Value: codexHome,
		}},
		Network: &sandboxpolicy.NetworkRules{
			Mode: sandboxpolicy.AccessModeList,
			Allow: []sandboxpolicy.NetworkAllowEntry{
				{Domain: "api.openai.com", Ports: []int{443}},
			},
		},
	}}

	notices, failure := planSandboxProfileAccessForLaunch(
		harness.CodexName,
		harness.SandboxDangerFull,
		snapshot,
		string(sandboxpolicy.ImplementationTclaudeLayer),
		session.ModelTransportLaunchContext{
			Model: "gpt-5.4", Cwd: t.TempDir(),
		},
		false,
	)
	require.Nil(t, failure)
	var found bool
	for _, notice := range notices {
		if notice.Reason == sandboxpolicy.AccessNoticeReasonFilteredModelTraffic {
			found = true
			require.Contains(t, notice.Detail, "api.openai.com:443")
			require.Contains(t, notice.Detail, "empirically audited")
		}
	}
	require.True(t, found, "resolved launch must persist the model-transport why-clause")
}

func TestSandboxProfileCapabilityFailureRequiresClaudeOnWithDeny(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		Filesystem: []sandboxpolicy.FilesystemGrant{{Path: root, Access: sandboxpolicy.AccessDeny}},
	}}

	require.Nil(t, sandboxProfileCapabilityFailure(harness.DefaultName, harness.ClaudeSandboxOn, snapshot))
	for _, mode := range []string{harness.ClaudeSandboxOff, harness.ClaudeSandboxInherit, ""} {
		failure := sandboxProfileCapabilityFailure(harness.DefaultName, mode, snapshot)
		require.NotNil(t, failure)
		require.Contains(t, failure.Msg, `require sandbox "on"`)
	}
}

func TestSandboxProfileCapabilityFailureDefersTclaudeLayerPolicyToOuterApplier(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		Filesystem: []sandboxpolicy.FilesystemGrant{
			{Path: root, Access: sandboxpolicy.AccessDeny},
		},
		NetworkAccess: sandboxpolicy.NetworkAccessNone,
	}}
	require.Nil(t, sandboxProfileCapabilityFailure(
		harness.DefaultName,
		harness.ClaudeSandboxOff,
		snapshot,
		string(sandboxpolicy.ImplementationTclaudeLayer),
	))
	require.Nil(t, sandboxProfileCapabilityFailure(
		harness.CodexName,
		harness.SandboxDangerFull,
		snapshot,
		string(sandboxpolicy.ImplementationTclaudeLayer),
	))
	require.Nil(t, sandboxProfileCapabilityFailure(
		harness.OpenCodeName,
		harness.OpenCodeSandboxTclaudeLayer,
		snapshot,
		string(sandboxpolicy.ImplementationTclaudeLayer),
	))
}

func TestSandboxProfileCapabilityFailureGatesReopenUnderDeny(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	workspace := filepath.Join(root, "workspace")
	require.NoError(t, os.MkdirAll(workspace, 0o755))
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		Filesystem: []sandboxpolicy.FilesystemGrant{
			{Path: root, Access: sandboxpolicy.AccessDeny},
			{Path: workspace, Access: sandboxpolicy.AccessRead},
		},
	}}
	require.Nil(t, sandboxProfileCapabilityFailure(harness.DefaultName, harness.ClaudeSandboxOn, snapshot))
	for _, tc := range []struct{ harness, mode string }{
		{harness.DefaultName, harness.ClaudeSandboxInherit},
		{harness.CodexName, harness.SandboxReadOnly},
	} {
		failure := sandboxProfileCapabilityFailure(tc.harness, tc.mode, snapshot)
		require.NotNil(t, failure)
		require.Equal(t, harness.SandboxCapabilityReopenUnderDeny, failure.Kind)
	}
}

func TestSandboxProfileCapabilityFailureIgnoresMissingAllowRulesButRejectsMissingDeny(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	missing := filepath.Join(root, "future")
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		Filesystem: []sandboxpolicy.FilesystemGrant{{
			Path: missing, Access: sandboxpolicy.AccessRead,
		}},
	}}

	require.Nil(t, sandboxProfileCapabilityFailure(harness.DefaultName, harness.ClaudeSandboxOff, snapshot))
	require.Nil(t, sandboxProfileCapabilityFailure(harness.CodexName, harness.SandboxReadOnly, snapshot))
	snapshot.Effective.Filesystem[0].Access = sandboxpolicy.AccessDeny
	failure := sandboxProfileCapabilityFailure(harness.DefaultName, harness.ClaudeSandboxOn, snapshot)
	require.NotNil(t, failure)
	require.Contains(t, failure.Msg, "cannot be enforced")
}

func TestSandboxProfilesDisabledForExplicitNoContainmentModes(t *testing.T) {
	require.True(t, sandboxProfilesDisabled(harness.CodexName, harness.SandboxDangerFull, ""))
	for _, name := range []string{harness.DefaultName, harness.CodexName, harness.OpenCodeName} {
		require.True(t, sandboxProfilesDisabled(
			name, "", string(sandboxpolicy.ImplementationOff)))
	}
	require.False(t, sandboxProfilesDisabled(harness.OpenCodeName, harness.OpenCodeSandboxOff, ""))
	require.False(t, sandboxProfilesDisabled(harness.CodexName, harness.SandboxManagedProfile, ""))
	require.False(t, sandboxProfilesDisabled(harness.CodexName, harness.SandboxReadOnly, ""))
	require.False(t, sandboxProfilesDisabled(harness.DefaultName, harness.ClaudeSandboxOff, ""))
	require.False(t, sandboxProfilesDisabled(harness.OpenCodeName, harness.OpenCodeSandboxAccessControl, ""))
	require.False(t, sandboxProfilesDisabled(harness.OpenCodeName, harness.OpenCodeSandboxTclaudeLayer, ""))
	require.False(t, sandboxProfilesDisabled(harness.OpenCodeName, "", ""))
	for _, name := range harness.Names() {
		for _, mode := range []string{"", harness.SandboxManagedProfile, harness.SandboxDangerFull, harness.ClaudeSandboxOff} {
			require.False(t, sandboxProfilesDisabled(name, mode, string(sandboxpolicy.ImplementationTclaudeLayer)),
				"tclaude's sandbox enforces the profiles for %s, whatever its own mode %q", name, mode)
		}
	}

}

func TestOpenCodeHarnessBuiltinModeAndImplementationMustAgree(t *testing.T) {
	require.Nil(t, sandboxProfileCapabilityFailure(
		harness.OpenCodeName,
		harness.OpenCodeSandboxTclaudeLayer,
		nil,
		string(sandboxpolicy.ImplementationTclaudeLayer),
	))
	for _, tc := range []struct {
		mode           string
		implementation string
	}{
		{harness.OpenCodeSandboxTclaudeLayer, string(sandboxpolicy.ImplementationHarnessBuiltin)},
		{harness.OpenCodeSandboxOff, string(sandboxpolicy.ImplementationTclaudeLayer)},
	} {
		failure := sandboxProfileCapabilityFailure(
			harness.OpenCodeName, tc.mode, nil, tc.implementation)
		require.NotNil(t, failure)
		require.Equal(t, "invalid_sandbox", failure.Kind)
	}
}

func TestOpenCodePolicyRepresentabilityUsesAccessControlAndFailsClosedOtherwise(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		Filesystem: []sandboxpolicy.FilesystemGrant{{Path: root, Access: sandboxpolicy.AccessRead}},
	}}
	require.Nil(t, sandboxProfileCapabilityFailure(
		harness.OpenCodeName, harness.OpenCodeSandboxAccessControl, snapshot))
	for _, mode := range []string{harness.OpenCodeSandboxOff, "", "unknown"} {
		failure := sandboxProfileCapabilityFailure(harness.OpenCodeName, mode, snapshot)
		require.NotNil(t, failure)
		require.Equal(t, "unsupported_sandbox_profile_filesystem", failure.Kind)
		require.Contains(t, failure.Msg, harness.OpenCodeSandboxAccessControl)
	}
}

func TestOpenCodeSandboxLineageClassifiesLayerAccessControlOffAndUnknown(t *testing.T) {
	openCodeOff := spawnLineageSandbox{Harness: harness.OpenCodeName, HarnessBuiltinMode: harness.OpenCodeSandboxOff}
	require.True(t, spawnSandboxLineageAllowed(openCodeOff, openCodeOff))
	require.False(t, spawnSandboxLineageAllowed(
		spawnLineageSandbox{Harness: harness.DefaultName, HarnessBuiltinMode: harness.ClaudeSandboxOn},
		openCodeOff,
	))

	access := spawnLineageSandbox{Harness: harness.OpenCodeName, HarnessBuiltinMode: harness.OpenCodeSandboxAccessControl}
	layer := spawnLineageSandbox{Harness: harness.OpenCodeName, HarnessBuiltinMode: harness.OpenCodeSandboxTclaudeLayer}
	require.True(t, spawnSandboxLineageAllowed(access, access))
	require.True(t, spawnSandboxLineageAllowed(access, layer))
	require.True(t, spawnSandboxLineageAllowed(layer, layer))
	require.False(t, spawnSandboxLineageAllowed(layer, access))
	require.True(t, spawnSandboxLineageAllowed(access,
		spawnLineageSandbox{Harness: harness.DefaultName, HarnessBuiltinMode: harness.ClaudeSandboxOn}))
	require.True(t, spawnSandboxLineageAllowed(access,
		spawnLineageSandbox{Harness: harness.CodexName, HarnessBuiltinMode: harness.SandboxManagedProfile}))
	require.False(t, spawnSandboxLineageAllowed(access, openCodeOff))
	require.False(t, spawnSandboxLineageAllowed(
		spawnLineageSandbox{Harness: harness.OpenCodeName, HarnessBuiltinMode: ""},
		access,
	))
	require.False(t, spawnSandboxLineageAllowed(
		access,
		spawnLineageSandbox{Harness: harness.OpenCodeName, HarnessBuiltinMode: "unknown"},
	))
}

func TestConfinedShellCanBeSpawnedByConfinedAgent(t *testing.T) {
	shell := spawnLineageSandbox{
		Harness: harness.ShellName, HarnessBuiltinMode: harness.ShellSandboxOff,
		Implementation: sandboxpolicy.ImplementationTclaudeLayer,
	}
	for _, parent := range []spawnLineageSandbox{
		{Harness: harness.DefaultName, HarnessBuiltinMode: harness.ClaudeSandboxInherit},
		{Harness: harness.DefaultName, HarnessBuiltinMode: harness.ClaudeSandboxOn},
		{Harness: harness.CodexName, HarnessBuiltinMode: harness.SandboxManagedProfile},
		{Harness: harness.OpenCodeName, HarnessBuiltinMode: harness.OpenCodeSandboxAccessControl},
		{Harness: harness.OpenCodeName, HarnessBuiltinMode: harness.OpenCodeSandboxTclaudeLayer},
	} {
		require.Truef(t, spawnSandboxLineageAllowed(parent, shell), "parent %#v", parent)
	}
	require.False(t, spawnSandboxLineageAllowed(
		spawnLineageSandbox{Harness: harness.DefaultName, HarnessBuiltinMode: harness.ClaudeSandboxOn},
		spawnLineageSandbox{Harness: harness.ShellName, HarnessBuiltinMode: harness.ShellSandboxOff,
			Implementation: sandboxpolicy.ImplementationHarnessBuiltin},
	))
}

func TestConfinedShellCanDelegateOnlyConfinedChildren(t *testing.T) {
	parent := spawnLineageSandbox{
		Harness: harness.ShellName, HarnessBuiltinMode: harness.ShellSandboxOff,
		Implementation: sandboxpolicy.ImplementationTclaudeLayer,
	}
	for _, child := range []spawnLineageSandbox{
		parent,
		{Harness: harness.DefaultName, HarnessBuiltinMode: harness.ClaudeSandboxOn},
		{Harness: harness.DefaultName, HarnessBuiltinMode: harness.ClaudeSandboxOff,
			Implementation: sandboxpolicy.ImplementationTclaudeLayer},
		{Harness: harness.CodexName, HarnessBuiltinMode: harness.SandboxManagedProfile},
		{Harness: harness.CodexName, HarnessBuiltinMode: harness.SandboxDangerFull,
			Implementation: sandboxpolicy.ImplementationTclaudeLayer},
		{Harness: harness.CopilotName, HarnessBuiltinMode: harness.CopilotSandboxOff,
			Implementation: sandboxpolicy.ImplementationTclaudeLayer},
	} {
		require.Truef(t, spawnSandboxLineageAllowed(parent, child), "child %#v", child)
	}
	for _, child := range []spawnLineageSandbox{
		{Harness: harness.ShellName, HarnessBuiltinMode: harness.ShellSandboxOff,
			Implementation: sandboxpolicy.ImplementationOff},
		{Harness: harness.DefaultName, HarnessBuiltinMode: harness.ClaudeSandboxOff,
			Implementation: sandboxpolicy.ImplementationOff},
		{Harness: harness.DefaultName, HarnessBuiltinMode: harness.ClaudeSandboxInherit},
		{Harness: harness.CodexName, HarnessBuiltinMode: harness.SandboxDangerFull,
			Implementation: sandboxpolicy.ImplementationOff},
		{Harness: harness.OpenCodeName, HarnessBuiltinMode: harness.OpenCodeSandboxTclaudeLayer,
			Implementation: sandboxpolicy.ImplementationTclaudeLayer},
	} {
		require.Falsef(t, spawnSandboxLineageAllowed(parent, child), "child %#v", child)
	}
	for _, implementation := range []sandboxpolicy.Implementation{
		sandboxpolicy.ImplementationOff, sandboxpolicy.ImplementationHarnessBuiltin,
	} {
		unconfined := parent
		unconfined.Implementation = implementation
		require.Falsef(t, spawnSandboxLineageAllowed(unconfined, parent),
			"unconfined shell parent with implementation %q", implementation)
	}
}

func TestShellParentSpawnGuardsUseItsRecordedPosture(t *testing.T) {
	setupTestDB(t)
	const convID = "confined-shell-parent"
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID: "sess-" + convID, ConvID: convID, Cwd: t.TempDir(),
		Harness: harness.ShellName, HarnessBuiltinMode: harness.ShellSandboxOff,
		SandboxImplementation: string(sandboxpolicy.ImplementationTclaudeLayer),
		ApprovalPolicy:        "", // the shell's valid, sole approval posture
	}))
	for _, child := range []struct {
		harness, mode, implementation, approval string
	}{
		{harness.ShellName, harness.ShellSandboxOff,
			string(sandboxpolicy.ImplementationTclaudeLayer), ""},
		{harness.DefaultName, harness.ClaudeSandboxOff,
			string(sandboxpolicy.ImplementationTclaudeLayer), "auto"},
		{harness.CodexName, harness.SandboxDangerFull,
			string(sandboxpolicy.ImplementationTclaudeLayer), harness.ApprovalNever},
	} {
		require.Nilf(t, spawnSandboxLineageFailure(convID, child.harness, child.mode,
			child.implementation), "sandbox child %#v", child)
		require.Nilf(t, spawnApprovalLineageFailure(convID, child.harness,
			child.approval, false), "approval child %#v", child)
	}
	require.Equal(t, "sandbox_restricted", spawnSandboxLineageFailure(convID,
		harness.ShellName, harness.ShellSandboxOff,
		string(sandboxpolicy.ImplementationOff)).Kind)
	require.Equal(t, "approval_restricted", spawnApprovalLineageFailure(convID,
		harness.DefaultName, "bypassPermissions", false).Kind)
}

func TestSandboxProfileCapabilityFailureRejectsUnsupportedNetworkOnlyProfile(t *testing.T) {
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		NetworkAccess: sandboxpolicy.NetworkAccessInternet,
	}}

	require.Nil(t, sandboxProfileCapabilityFailure(harness.CodexName, harness.SandboxManagedProfile, snapshot))
	require.Nil(t, sandboxProfileCapabilityFailure(harness.OpenCodeName, harness.OpenCodeSandboxAccessControl, snapshot))
	for _, tc := range []struct {
		harness string
		mode    string
	}{
		{harness.DefaultName, harness.ClaudeSandboxOn},
		{harness.CodexName, harness.SandboxReadOnly},
		{harness.CodexName, harness.SandboxDangerFull},
		{harness.OpenCodeName, harness.OpenCodeSandboxOff},
	} {
		failure := sandboxProfileCapabilityFailure(tc.harness, tc.mode, snapshot)
		require.NotNil(t, failure)
		require.Equal(t, "unsupported_sandbox_profile_network", failure.Kind)
	}

	snapshot.Effective.NetworkAccess = sandboxpolicy.NetworkAccessNone
	failure := sandboxProfileCapabilityFailure(harness.CodexName, harness.SandboxManagedProfile, snapshot)
	if runtime.GOOS == "linux" {
		require.NotNil(t, failure)
		require.Equal(t, "unsupported_sandbox_profile_network", failure.Kind)
		require.Contains(t, failure.Msg, "agentd Unix socket")
	} else {
		require.Nil(t, failure)
	}
}

// The spawn API names the missing capability itself, so a caller that authors a
// file rule against an implementation that cannot bind one gets the refusal
// back from the request rather than watching the pane die.
func TestSandboxProfileCapabilityFailureRefusesFileGrantWithoutMountNamespace(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	gitconfig := filepath.Join(root, "gitconfig")
	require.NoError(t, os.WriteFile(gitconfig, []byte("[user]\n"), 0o600))
	snapshot := &sandboxpolicy.Snapshot{Effective: sandboxpolicy.EffectiveProfile{
		Filesystem: []sandboxpolicy.FilesystemGrant{
			{Path: gitconfig, Access: sandboxpolicy.AccessRead},
		},
	}}

	failure := sandboxProfileCapabilityFailure(
		harness.DefaultName, harness.ClaudeSandboxOn, snapshot,
		string(sandboxpolicy.ImplementationHarnessBuiltin),
	)
	require.NotNil(t, failure)
	assert.Equal(t, "unsupported_sandbox_profile_file_grant", failure.Kind)
	assert.Contains(t, failure.Msg, gitconfig)

	if runtime.GOOS == "linux" {
		assert.Nil(t, sandboxProfileCapabilityFailure(
			harness.DefaultName, harness.ClaudeSandboxOff, snapshot,
			string(sandboxpolicy.ImplementationTclaudeLayer),
		), "the Linux tclaude-layer is the one implementation that binds a single file")
	}
}
