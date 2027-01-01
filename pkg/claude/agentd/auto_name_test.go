package agentd

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

func TestRunAutoNameRefinesFallbackWithContainedOneShot(t *testing.T) {
	setupTestDB(t)
	agentID, _, err := db.EnsureAgentForConv("conv-auto-name", "session-start")
	require.NoError(t, err)
	fallback := session.FreeFloatingAgentName(time.Date(2026, 7, 28, 12, 17, 33, 0, time.UTC), agentID)
	require.NoError(t, db.SetAgentPendingName(agentID, fallback))

	oldRunner := runAutoNameHarness
	t.Cleanup(func() { runAutoNameHarness = oldRunner })
	var gotPlan SeanceExecPlan
	runAutoNameHarness = func(_ context.Context, plan SeanceExecPlan) SeanceExecResult {
		gotPlan = plan
		return SeanceExecResult{Stdout: "repair-session-naming", Started: true}
	}

	runAutoName(agentID, "conv-auto-name", harness.DefaultName, t.TempDir(), fallback, "fix session naming")

	assert.Contains(t, gotPlan.Argv, "--permission-mode")
	assert.Contains(t, gotPlan.Argv, "plan")
	assert.True(t, strings.Contains(strings.Join(gotPlan.Argv, " "), "sandbox"), gotPlan.Argv)
	actor, err := db.GetAgent(agentID)
	require.NoError(t, err)
	assert.Equal(t, "repair-session-naming", actor.PendingName)
}

// pi names a session in an ephemeral one-shot limited to its read-only tools:
// nothing it does can act, and it leaves no conversation behind.
func TestRunAutoNameNamesAPiSessionWithAReadOnlyEphemeralOneShot(t *testing.T) {
	setupTestDB(t)
	agentID, _, err := db.EnsureAgentForConv("conv-auto-name-pi", "session-start")
	require.NoError(t, err)
	fallback := session.FreeFloatingAgentName(time.Date(2026, 7, 28, 12, 17, 33, 0, time.UTC), agentID)
	require.NoError(t, db.SetAgentPendingName(agentID, fallback))

	oldRunner := runAutoNameHarness
	t.Cleanup(func() { runAutoNameHarness = oldRunner })
	var gotPlan SeanceExecPlan
	runAutoNameHarness = func(_ context.Context, plan SeanceExecPlan) SeanceExecResult {
		gotPlan = plan
		return SeanceExecResult{Stdout: "tidy-pi-session-names\n", Started: true}
	}

	runAutoName(agentID, "conv-auto-name-pi", harness.PiName, t.TempDir(), fallback, "tidy session names")

	require.NotEmpty(t, gotPlan.Argv)
	assert.Equal(t, "pi", gotPlan.Argv[0])
	joined := strings.Join(gotPlan.Argv, " ")
	assert.Contains(t, joined, "--print")
	assert.Contains(t, joined, "--no-session", "an ephemeral turn leaves no conversation")
	assert.Contains(t, joined, "--tools read,grep,find,ls", "only read-only tools")
	assert.NotContains(t, joined, "--extension")
	actor, err := db.GetAgent(agentID)
	require.NoError(t, err)
	assert.Equal(t, "tidy-pi-session-names", actor.PendingName)
}

func TestRunAutoNameUsesVibeWithoutToolsAndRemovesItsSession(t *testing.T) {
	setupTestDB(t)
	home := t.TempDir()
	t.Setenv("VIBE_HOME", home)
	agentID, _, err := db.EnsureAgentForConv("conv-auto-name-vibe", "session-start")
	require.NoError(t, err)
	fallback := session.FreeFloatingAgentName(time.Date(2026, 7, 28, 12, 17, 33, 0, time.UTC), agentID)
	require.NoError(t, db.SetAgentPendingName(agentID, fallback))

	oldRunner := runAutoNameHarness
	t.Cleanup(func() { runAutoNameHarness = oldRunner })
	var argv []string
	stored, ranIn, project := "", "", t.TempDir()
	require.NoError(t, os.MkdirAll(config.DataDir(), 0o700))
	runAutoNameHarness = func(_ context.Context, plan SeanceExecPlan) SeanceExecResult {
		argv = plan.Argv
		at := slices.Index(argv, "--session-id")
		require.GreaterOrEqual(t, at, 0)
		stored = filepath.Join(home, "logs", "session", "unified", argv[at+1])
		require.NoError(t, os.MkdirAll(stored, 0o700))
		ranIn = plan.Cwd
		entries, err := os.ReadDir(ranIn)
		require.NoError(t, err)
		assert.Empty(t, entries, "the naming turn's folder")
		return SeanceExecResult{Stdout: "tidy-vibe-session-names\n", Started: true}
	}

	runAutoName(agentID, "conv-auto-name-vibe", harness.VibeName, project, fallback, "tidy session names")

	require.Contains(t, argv, "vibe")
	assert.Contains(t, argv, "--disabled-tools=*")
	assert.Equal(t, harness.VibeApprovalAsk, argv[slices.Index(argv, "--approval-policy")+1])
	assert.True(t, strings.HasPrefix(argv[len(argv)-1], "--prompt="), "headless: %q", argv[len(argv)-1])
	assert.Equal(t, config.DataDir(), filepath.Dir(ranIn), "not in the project, whose hooks Vibe would run")
	assert.NoDirExists(t, ranIn)
	assert.NoDirExists(t, stored, "the naming turn leaves no conversation")
	actor, err := db.GetAgent(agentID)
	require.NoError(t, err)
	assert.Equal(t, "tidy-vibe-session-names", actor.PendingName)
}

func TestRunAutoNameRejectsMalformedOutputAndPreservesExplicitRename(t *testing.T) {
	setupTestDB(t)
	agentID, _, err := db.EnsureAgentForConv("conv-auto-name", "session-start")
	require.NoError(t, err)
	fallback := session.FreeFloatingAgentName(time.Now(), agentID)
	require.NoError(t, db.SetAgentPendingName(agentID, fallback))

	oldRunner := runAutoNameHarness
	t.Cleanup(func() { runAutoNameHarness = oldRunner })
	runAutoNameHarness = func(_ context.Context, _ SeanceExecPlan) SeanceExecResult {
		return SeanceExecResult{Stdout: "Here is a name: bad output.", Started: true}
	}
	runAutoName(agentID, "conv-auto-name", harness.CodexName, t.TempDir(), fallback, "fix naming")
	actor, err := db.GetAgent(agentID)
	require.NoError(t, err)
	assert.Equal(t, fallback, actor.PendingName)

	require.NoError(t, db.SetAgentPendingName(agentID, "human-chosen-name"))
	runAutoNameHarness = func(_ context.Context, _ SeanceExecPlan) SeanceExecResult {
		return SeanceExecResult{Stdout: "valid-model-name", Started: true}
	}
	runAutoName(agentID, "conv-auto-name", harness.CodexName, t.TempDir(), fallback, "fix naming")
	actor, err = db.GetAgent(agentID)
	require.NoError(t, err)
	assert.Equal(t, "human-chosen-name", actor.PendingName)
}

func TestRunAutoNameKeepsUniqueFallbackOnGeneratedNameCollision(t *testing.T) {
	setupTestDB(t)
	firstID, _, err := db.EnsureAgentForConv("conv-first", "session-start")
	require.NoError(t, err)
	secondID, _, err := db.EnsureAgentForConv("conv-second", "session-start")
	require.NoError(t, err)
	firstFallback := session.FreeFloatingAgentName(time.Date(2026, 7, 28, 12, 17, 33, 0, time.UTC), firstID)
	secondFallback := session.FreeFloatingAgentName(time.Date(2026, 7, 28, 12, 17, 33, 0, time.UTC), secondID)
	require.NoError(t, db.SetAgentPendingName(firstID, firstFallback))
	require.NoError(t, db.SetAgentPendingName(secondID, secondFallback))

	oldRunner := runAutoNameHarness
	t.Cleanup(func() { runAutoNameHarness = oldRunner })
	runAutoNameHarness = func(_ context.Context, _ SeanceExecPlan) SeanceExecResult {
		return SeanceExecResult{Stdout: "fix-session-naming", Started: true}
	}

	runAutoName(firstID, "conv-first", harness.DefaultName, t.TempDir(), firstFallback, "fix naming")
	runAutoName(secondID, "conv-second", harness.DefaultName, t.TempDir(), secondFallback, "fix naming")

	first, err := db.GetAgent(firstID)
	require.NoError(t, err)
	second, err := db.GetAgent(secondID)
	require.NoError(t, err)
	assert.Equal(t, "fix-session-naming", first.PendingName)
	assert.Equal(t, secondFallback, second.PendingName,
		"a colliding generated title must preserve the actor's unique fallback")
}

func TestBrokeredAutoNameTargetRejectsForeignConversation(t *testing.T) {
	setupTestDB(t)
	require.NoError(t, session.SaveSessionState(&session.SessionState{
		ID:      "broker-caller",
		ConvID:  "caller-conv",
		Harness: harness.CodexName,
		Cwd:     t.TempDir(),
		Status:  session.StatusWorking,
	}))

	_, _, ok := brokeredAutoNameTarget("broker-caller", "victim-conv")
	assert.False(t, ok, "an ignored foreign-conversation hook must not continue into naming")

	gotHarness, gotCwd, ok := brokeredAutoNameTarget("broker-caller", "caller-conv")
	assert.True(t, ok)
	assert.Equal(t, harness.CodexName, gotHarness)
	assert.NotEmpty(t, gotCwd)
}

func TestAutoNameHarnessCoverageAndUnsupportedNoCall(t *testing.T) {
	oldRunner := runAutoNameHarness
	t.Cleanup(func() { runAutoNameHarness = oldRunner })
	runAutoNameHarness = func(_ context.Context, _ SeanceExecPlan) SeanceExecResult {
		t.Fatal("unsupported auto-naming must not launch a model")
		return SeanceExecResult{}
	}
	for _, name := range harness.Names() {
		if name == harness.DefaultName || name == harness.CodexName || name == harness.PiName || name == harness.VibeName {
			continue
		}
		require.NotEmpty(t, autoNameUnsupported[name], "declare an unattended naming posture or reason for %s", name)
		runAutoName("agent", "conv", name, t.TempDir(), "fallback", "prompt")
	}
}

// The naming turn would carry the prompt to this node's default model, which
// such a session may not reach.
func TestRunAutoNameSkipsASessionWithARestrictedNetwork(t *testing.T) {
	for name, tc := range map[string]struct {
		network *sandboxpolicy.NetworkRules
		gateway string
		named   bool
	}{
		"no rules": {named: true},
		"open":     {network: &sandboxpolicy.NetworkRules{Mode: sandboxpolicy.AccessModeOpen}, named: true},
		"gateway":  {gateway: "lab@peer"},
		"closed":   {network: &sandboxpolicy.NetworkRules{Mode: sandboxpolicy.AccessModeClosed}},
		"list": {network: &sandboxpolicy.NetworkRules{Mode: sandboxpolicy.AccessModeList,
			Allow: []sandboxpolicy.NetworkAllowEntry{{Domain: "example.com", Ports: []int{443}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			setupTestDB(t)
			agentID, _, err := db.EnsureAgentForConv("conv-auto-name-net", "session-start")
			require.NoError(t, err)
			fallback := session.FreeFloatingAgentName(time.Now(), agentID)
			require.NoError(t, db.SetAgentPendingName(agentID, fallback))
			snapshot := sandboxpolicy.EmptySnapshot()
			snapshot.Effective.Network = tc.network
			require.NoError(t, db.SetAgentEffectiveSandboxConfig(agentID, &snapshot))
			require.NoError(t, db.SetAgentRelaunchProfile(agentID, db.AgentRelaunchProfile{Version: db.RelaunchProfileVersion, ModelProxy: &tc.gateway}))

			oldRunner := runAutoNameHarness
			t.Cleanup(func() { runAutoNameHarness = oldRunner })
			ran := false
			runAutoNameHarness = func(context.Context, SeanceExecPlan) SeanceExecResult {
				ran = true
				return SeanceExecResult{Stdout: "some-session-name", Started: true}
			}
			runAutoName(agentID, "conv-auto-name-net", harness.DefaultName, t.TempDir(), fallback, "a prompt")
			assert.Equal(t, tc.named, ran)
		})
	}
}
