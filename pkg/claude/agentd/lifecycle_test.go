package agentd

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/paneinput"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

func TestSpawnRowBelongsToLaunchRejectsPredecessorState(t *testing.T) {
	boundary := time.Now()
	predecessor := &db.SessionRow{ConvID: "old-conv", CreatedAt: boundary.Add(-time.Second)}
	current := &db.SessionRow{ConvID: "new-conv", CreatedAt: boundary.Add(time.Second)}

	assert.False(t, spawnRowBelongsToLaunch(predecessor, true, "new-conv", boundary),
		"launch enrollment must not accept a predecessor with the same label")
	assert.True(t, spawnRowBelongsToLaunch(current, true, "new-conv", boundary))
	assert.False(t, spawnRowBelongsToLaunch(predecessor, false, "", boundary),
		"legacy discovery must not accept a row predating the fork")
	assert.True(t, spawnRowBelongsToLaunch(current, false, "", boundary))
}

func TestBackfillPendingSpawnInlineRejectsPredecessorRow(t *testing.T) {
	setupTestDB(t)
	groupID, err := db.CreateAgentGroup("backfill-group", "")
	require.NoError(t, err)
	g, err := db.GetAgentGroupByName("backfill-group")
	require.NoError(t, err)
	require.NotNil(t, g)

	const label = "spwn-collision"
	const pendingAgent = "agt_pending_collision"
	boundary := time.Now()
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID: label, ConvID: "predecessor-conv", TmuxSession: "predecessor-tmux",
		Status: session.StatusWorking, CreatedAt: boundary.Add(-time.Second),
	}))
	require.NoError(t, db.InsertPendingSpawn(&db.PendingSpawn{
		Label: label, AgentID: pendingAgent, GroupID: groupID, Launching: true,
	}))

	backfillPendingSpawnInline(g, spawnParams{AgentID: pendingAgent}, label, nil, boundary, time.Millisecond)

	pending, err := db.GetPendingSpawn(label)
	require.NoError(t, err)
	require.NotNil(t, pending, "a predecessor row must not claim the new reservation")
	assert.True(t, pending.Launching, "a predecessor row must not mark the new launch observed")
	bound, err := db.AgentIDForConv("predecessor-conv")
	require.NoError(t, err)
	assert.NotEqual(t, pendingAgent, bound, "a predecessor conversation must not acquire the pending actor")
}

func TestEnrollSpawnedConv_InlinedBriefingBornConsumed(t *testing.T) {
	setupTestDB(t)
	groupID, err := db.CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NotNil(t, g)
	require.Equal(t, groupID, g.ID)

	msgID, _, fail := enrollSpawnedConv(g, spawnParams{
		InitialMessage: "Investigate the flaky deploy and report back.",
	}, "inlined-conv", true)
	require.Nil(t, fail)
	require.Positive(t, msgID)

	msg, err := db.GetAgentMessage(msgID)
	require.NoError(t, err)
	require.NotNil(t, msg)
	assert.False(t, msg.DeliveredAt.IsZero(),
		"an inlined briefing must be inserted already delivered")
	assert.False(t, msg.ReadAt.IsZero(),
		"an inlined briefing must be inserted already read")
	assert.Equal(t, msg.CreatedAt, msg.DeliveredAt,
		"the archival state must not predate the message itself")
	assert.Equal(t, msg.DeliveredAt, msg.ReadAt,
		"both archival flags should be stamped by the same insert-time decision")

	agentID, err := db.AgentIDForConv("inlined-conv")
	require.NoError(t, err)
	require.NotEmpty(t, agentID)
	queued, err := db.ListUndeliveredForAgent(agentID)
	require.NoError(t, err)
	assert.Empty(t, queued,
		"an inlined briefing must never be visible to the first-delivery nudge queue")
	reminders, err := db.ListDeliveredUnreadAgentMessages()
	require.NoError(t, err)
	assert.Empty(t, reminders,
		"an inlined briefing must never be visible to the unread-reminder sweep")
}

func TestEnrollSpawnedConv_PointerBriefingBornUnread(t *testing.T) {
	setupTestDB(t)
	_, err := db.CreateAgentGroup("alpha", "")
	require.NoError(t, err)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NotNil(t, g)

	msgID, _, fail := enrollSpawnedConv(g, spawnParams{
		InitialMessage: "Read this briefing from the inbox.",
	}, "pointer-conv", false)
	require.Nil(t, fail)
	require.Positive(t, msgID)

	msg, err := db.GetAgentMessage(msgID)
	require.NoError(t, err)
	require.NotNil(t, msg)
	assert.True(t, msg.DeliveredAt.IsZero(),
		"a pointer briefing is not delivered until its welcome lands")
	assert.True(t, msg.ReadAt.IsZero(),
		"a pointer briefing must stay unread until the recipient opens it")

	agentID, err := db.AgentIDForConv("pointer-conv")
	require.NoError(t, err)
	require.NotEmpty(t, agentID)
	queued, err := db.ListUndeliveredForAgent(agentID)
	require.NoError(t, err)
	require.Len(t, queued, 1,
		"a pointer briefing must remain eligible for its first delivery")
	assert.Equal(t, msgID, queued[0].ID)
}

func TestEnrollSpawnedConv_RecordsStableSpawnerLineage(t *testing.T) {
	setupTestDB(t)
	parentID, _, err := db.EnsureAgentForConv("lineage-spawner-old", "spawn")
	require.NoError(t, err)

	// Exercise the synchronous path, which carries the caller conv rather than
	// the pending-spawn row's stable companion.
	_, _, fail := enrollSpawnedConv(nil, spawnParams{
		SpawnedByConv: "lineage-spawner-old",
	}, "lineage-child-direct", false)
	require.Nil(t, fail)
	childID, err := db.AgentIDForConv("lineage-child-direct")
	require.NoError(t, err)
	direct, err := db.IsDirectAgentChild(parentID, childID)
	require.NoError(t, err)
	assert.True(t, direct)

	// The delayed pending-spawn path carries SpawnedByAgent precisely because
	// the recorded conv may have reincarnated before enrollment completes.
	_, _, err = db.EnsureAgentForConv("lineage-spawner-new", "session-start")
	require.NoError(t, err)
	_, err = db.RotateAgentConv("lineage-spawner-old", "lineage-spawner-new", "reincarnate")
	require.NoError(t, err)
	_, _, fail = enrollSpawnedConv(nil, spawnParams{
		SpawnedByConv:  "lineage-spawner-old",
		SpawnedByAgent: parentID,
	}, "lineage-child-delayed", false)
	require.Nil(t, fail)
	delayedID, err := db.AgentIDForConv("lineage-child-delayed")
	require.NoError(t, err)
	direct, err = db.IsDirectAgentChild(parentID, delayedID)
	require.NoError(t, err)
	assert.True(t, direct, "delayed enrollment follows the stable spawner actor")
}

func TestRecordSpawnLineage_RequiresChildIdentityForAgentSpawn(t *testing.T) {
	setupTestDB(t)
	parentID, _, err := db.EnsureAgentForConv("lineage-required-parent", "spawn")
	require.NoError(t, err)

	err = recordSpawnLineage("", parentID, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no stable actor")
}

func TestRollbackSpawnEnrollment_RemovesUnlaunchedLineageEdge(t *testing.T) {
	setupTestDB(t)
	parentID, _, err := db.EnsureAgentForConv("lineage-rollback-parent", "spawn")
	require.NoError(t, err)

	_, actorCreated, fail := enrollSpawnedConv(nil, spawnParams{
		SpawnedByAgent: parentID,
	}, "lineage-rollback-child", false)
	require.Nil(t, fail)
	require.True(t, actorCreated)
	childID, err := db.AgentIDForConv("lineage-rollback-child")
	require.NoError(t, err)
	direct, err := db.IsDirectAgentChild(parentID, childID)
	require.NoError(t, err)
	require.True(t, direct)

	rollbackSpawnEnrollment(nil, "lineage-rollback-child", 0, true)
	direct, err = db.IsDirectAgentChild(parentID, childID)
	require.NoError(t, err)
	assert.False(t, direct, "a launch that never started must not retain authorization ancestry")
	got, err := db.AgentIDForConv("lineage-rollback-child")
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestEnsurePendingSpawnLineageBound_RepairsAlreadyEnrolledEdge(t *testing.T) {
	setupTestDB(t)
	parentID, _, err := db.EnsureAgentForConv("lineage-repair-parent", "spawn")
	require.NoError(t, err)
	childID, _, err := db.EnsureAgentForConv("lineage-repair-child", "spawn")
	require.NoError(t, err)

	settled := ensurePendingSpawnLineageBound("lineage-repair-child", &db.PendingSpawn{
		Label:          "lineage-repair-pending",
		SpawnedByAgent: parentID,
	})
	require.True(t, settled)
	direct, err := db.IsDirectAgentChild(parentID, childID)
	require.NoError(t, err)
	assert.True(t, direct)
}

func TestEnrollSpawnedConv_PersistsResolvedRelaunchProfile(t *testing.T) {
	setupTestDB(t)

	_, actorCreated, fail := enrollSpawnedConv(nil, spawnParams{
		Harness:                "claude",
		HarnessBuiltinMode:     "danger-full-access",
		ApprovalPolicy:         "auto",
		AutoReview:             true,
		Model:                  "opus[1m]",
		Effort:                 "high",
		AskUserQuestionTimeout: "5m",
		RemoteControl:          true,
		AutoMemory:             true,
	}, "durable-spawn-conv", false)
	require.Nil(t, fail)
	assert.True(t, actorCreated)

	profile, err := db.AgentRelaunchProfileForConv("durable-spawn-conv")
	require.NoError(t, err)
	require.NotNil(t, profile)
	require.NotNil(t, profile.HarnessBuiltinMode)
	assert.Equal(t, "danger-full-access", *profile.HarnessBuiltinMode)
	require.NotNil(t, profile.ApprovalPolicy)
	assert.Equal(t, "auto", *profile.ApprovalPolicy)
	require.NotNil(t, profile.ApprovalAutoReview)
	assert.True(t, *profile.ApprovalAutoReview)
	require.NotNil(t, profile.ModelID)
	assert.Equal(t, "opus", *profile.ModelID)
	require.NotNil(t, profile.ContextWindowSize)
	assert.EqualValues(t, oneMillionContextWindow, *profile.ContextWindowSize)
	require.NotNil(t, profile.Effort)
	assert.Equal(t, "high", *profile.Effort)
	require.NotNil(t, profile.AskUserQuestionTimeout)
	assert.Equal(t, "5m", *profile.AskUserQuestionTimeout)
	require.NotNil(t, profile.RemoteControl)
	assert.True(t, *profile.RemoteControl)
	require.NotNil(t, profile.AutoMemory)
	assert.True(t, *profile.AutoMemory)
}

func TestEnrollSpawnedConv_PromotesConversationFallbackForPendingSpawn(t *testing.T) {
	setupTestDB(t)

	model := "gpt-5.4"
	effort := "xhigh"
	harnessBuiltinMode := "workspace-write"
	approvalPolicy := "never"
	autoReview := false
	contextWindowSize := int64(200_000)
	askTimeout := ""
	remoteControl := false
	autoMemory := false
	fallback := db.AgentRelaunchProfile{
		Version:                db.RelaunchProfileVersion,
		HarnessBuiltinMode:     &harnessBuiltinMode,
		ApprovalPolicy:         &approvalPolicy,
		ApprovalAutoReview:     &autoReview,
		ModelID:                &model,
		Effort:                 &effort,
		ContextWindowSize:      &contextWindowSize,
		AskUserQuestionTimeout: &askTimeout,
		RemoteControl:          &remoteControl,
		AutoMemory:             &autoMemory,
	}
	require.NoError(t, db.SetConversationResumeProfile("pending-spawn-conv", db.ConversationResumeProfile{
		Version:          db.RelaunchProfileVersion,
		Harness:          "codex",
		Cwd:              t.TempDir(),
		FallbackRelaunch: &fallback,
	}))

	_, _, fail := enrollSpawnedConv(nil, spawnParams{Harness: "codex"}, "pending-spawn-conv", false)
	require.Nil(t, fail)
	profile, err := db.AgentRelaunchProfileForConv("pending-spawn-conv")
	require.NoError(t, err)
	require.NotNil(t, profile)
	require.NotNil(t, profile.ModelID)
	assert.Equal(t, model, *profile.ModelID)
	require.NotNil(t, profile.Effort)
	assert.Equal(t, effort, *profile.Effort)
	require.NotNil(t, profile.HarnessBuiltinMode)
	assert.Equal(t, harnessBuiltinMode, *profile.HarnessBuiltinMode)
	require.NotNil(t, profile.ApprovalPolicy)
	assert.Equal(t, approvalPolicy, *profile.ApprovalPolicy)
}

func TestComposeAgentRelaunchProfile_AgentOverridesFallbackFieldByField(t *testing.T) {
	fallbackSandbox := "on"
	fallbackApproval := "auto"
	fallbackTools := "allow"
	fallbackModel := "sonnet"
	agentModel := "opus"
	agentEffort := "high"
	agentTools := "deny"
	fallback := &db.AgentRelaunchProfile{
		Version: db.RelaunchProfileVersion, HarnessBuiltinMode: &fallbackSandbox,
		ApprovalPolicy: &fallbackApproval, ToolGovernance: &fallbackTools, ModelID: &fallbackModel,
	}
	agent := &db.AgentRelaunchProfile{
		Version: db.RelaunchProfileVersion, ToolGovernance: &agentTools, ModelID: &agentModel, Effort: &agentEffort,
	}

	merged := composeAgentRelaunchProfile(fallback, agent)
	require.NotNil(t, merged)
	require.NotNil(t, merged.HarnessBuiltinMode)
	assert.Equal(t, fallbackSandbox, *merged.HarnessBuiltinMode)
	require.NotNil(t, merged.ApprovalPolicy)
	assert.Equal(t, fallbackApproval, *merged.ApprovalPolicy)
	require.NotNil(t, merged.ToolGovernance)
	assert.Equal(t, agentTools, *merged.ToolGovernance)
	require.NotNil(t, merged.ModelID)
	assert.Equal(t, agentModel, *merged.ModelID)
	require.NotNil(t, merged.Effort)
	assert.Equal(t, agentEffort, *merged.Effort)
	assert.Equal(t, fallbackModel, *fallback.ModelID, "composition must not mutate stored fallback")
	assert.Equal(t, fallbackTools, *fallback.ToolGovernance, "composition must not mutate stored fallback")
}

func TestRelaunchProfileForSpawn_FreezesToolGovernance(t *testing.T) {
	profile := relaunchProfileForSpawn(spawnParams{
		Harness: "opencode", ToolGovernance: "ask",
	})
	require.NotNil(t, profile.ToolGovernance)
	assert.Equal(t, "ask", *profile.ToolGovernance)
}

func TestRelaunchProfileForSpawn_FreezesCodexStateRoot(t *testing.T) {
	fastAtLaunch := true
	profile := relaunchProfileForSpawn(spawnParams{
		Harness: harness.CodexName, CodexStateRoot: "/host/codex-state",
		CodexStateRootSource: codexStateRootSourceCodexHome,
		FastModeAtLaunch:     &fastAtLaunch,
	})
	require.NotNil(t, profile.CodexStateRoot)
	assert.Equal(t, "/host/codex-state", *profile.CodexStateRoot)
	require.NotNil(t, profile.CodexStateRootSource)
	assert.Equal(t, codexStateRootSourceCodexHome, *profile.CodexStateRootSource)
	assert.Nil(t, profile.FastMode,
		"an inherited effective state must not become a relaunch override")
	require.NotNil(t, profile.FastModeAtLaunch)
	assert.True(t, *profile.FastModeAtLaunch)
}

func TestRelaunchProfileForSpawn_FreezesSandboxImplementation(t *testing.T) {
	for _, tc := range []struct {
		name           string
		implementation string
		want           string
	}{
		{
			name: "default",
			want: string(sandboxpolicy.ImplementationHarnessBuiltin),
		},
		{
			name:           "tclaude layer",
			implementation: string(sandboxpolicy.ImplementationTclaudeLayer),
			want:           string(sandboxpolicy.ImplementationTclaudeLayer),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := relaunchProfileForSpawn(spawnParams{
				SandboxImplementation: tc.implementation,
			})
			require.NotNil(t, profile.SandboxImplementation)
			assert.Equal(t, tc.want, *profile.SandboxImplementation)
		})
	}
}

// TestBuildSpawnWelcome_IncludesIdentityFields confirms the welcome
// composition surfaces every identity field that's set, and skips
// the ones that aren't, so the new agent gets a single-line summary
// of who it is. The exact wording is not load-bearing — we just
// guard against a future refactor accidentally dropping a field.
func TestBuildSpawnWelcome_IncludesIdentityFields(t *testing.T) {
	tests := []struct {
		name              string
		agentName         string
		role              string
		descr             string
		groupName         string
		spawnContextMsgID int64
		hasInitialMessage bool
		worktreePath      string
		worktreeBranch    string
		spawnedBy         string
		mustContain       []string
		mustOmit          []string
	}{
		{
			name:      "all fields",
			agentName: "tclaude-devs-product-owner",
			role:      "product-owner",
			descr:     "receives feature requests",
			groupName: "tclaude-devs",
			mustContain: []string{
				"tclaude-devs-product-owner",
				"product-owner",
				"receives feature requests",
				"tclaude-devs",
				"whoami / --help / inbox ls",
				"[system:",
				"]",
			},
		},
		{
			name:        "name + group only",
			agentName:   "worker",
			groupName:   "alpha",
			mustContain: []string{"worker", "alpha"},
			mustOmit:    []string{"role:", "Descr:", "worktree"},
		},
		{
			name:        "no name, no group",
			mustContain: []string{"spawned by the human"},
			mustOmit:    []string{"as ", "in group ", "worktree"},
		},
		{
			// An agent-initiated spawn: the welcome attributes the
			// spawning agent by name, NOT "the human".
			name:        "agent spawner is attributed by name",
			agentName:   "worker",
			groupName:   "alpha",
			spawnedBy:   "tclaude-PO",
			mustContain: []string{"spawned by tclaude-PO"},
			mustOmit:    []string{"spawned by the human"},
		},
		{
			// Spawner whose name couldn't be resolved: resolveSpawnerTitle
			// hands buildSpawnWelcome "another agent" rather than ""; the
			// welcome must still not claim the human did it.
			name:        "unresolved agent spawner falls back to 'another agent'",
			agentName:   "worker",
			groupName:   "alpha",
			spawnedBy:   "another agent",
			mustContain: []string{"spawned by another agent"},
			mustOmit:    []string{"spawned by the human"},
		},
		{
			name:           "sub-repo worktree",
			agentName:      "worker",
			groupName:      "alpha",
			worktreePath:   "/home/dev/monorepo/cat/actual-repo-feature-x",
			worktreeBranch: "feature-x",
			mustContain: []string{
				"/home/dev/monorepo/cat/actual-repo-feature-x",
				"feature-x",
				"worktree",
			},
		},
		{
			name:         "worktree path without branch",
			agentName:    "worker",
			worktreePath: "/home/dev/monorepo/cat/actual-repo-wt",
			mustContain:  []string{"/home/dev/monorepo/cat/actual-repo-wt", "worktree"},
			mustOmit:     []string{"(branch "},
		},
		{
			// No startup-context message at all → agent sits idle.
			name:        "no startup context tells the agent to wait",
			agentName:   "worker",
			groupName:   "alpha",
			mustContain: []string{"Wait for the first instruction"},
			mustOmit:    []string{"inbox read"},
		},
		{
			// A briefing with a task brief → point at the inbox message
			// and tell the agent to act on the brief.
			name:              "task brief points at the inbox message and says act",
			agentName:         "worker",
			groupName:         "alpha",
			spawnContextMsgID: 42,
			hasInitialMessage: true,
			mustContain:       []string{"message #42", "tclaude agent inbox read 42", "act on the brief"},
			mustOmit:          []string{"Wait for the first instruction"},
		},
		{
			// A briefing with only the group's shared context (no task
			// brief) → point at the inbox message, then tell it to wait.
			name:              "group context only points at the inbox message then waits",
			agentName:         "worker",
			groupName:         "alpha",
			spawnContextMsgID: 7,
			hasInitialMessage: false,
			mustContain:       []string{"message #7", "tclaude agent inbox read 7", "wait for the"},
			mustOmit:          []string{"act on the brief"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildSpawnWelcome(tt.agentName, tt.role, tt.descr, tt.groupName,
				tt.spawnContextMsgID, tt.hasInitialMessage, tt.worktreePath, tt.worktreeBranch,
				tt.spawnedBy)
			for _, s := range tt.mustContain {
				assert.Contains(t, got, s, "welcome should contain %q", s)
			}
			for _, s := range tt.mustOmit {
				assert.NotContains(t, got, s, "welcome should NOT contain %q", s)
			}
		})
	}
}

// TestBuildSpawnWelcome_SingleLineNoControlChars guards the
// invariant that the welcome can be safely passed through tmux
// send-keys. Newlines / tabs would each become a submit and split
// the prompt into multiple turns — same gate paneinput.ValidFollowUp
// enforces for cross-agent slash follow-ups. (The startup briefing
// itself rides in via the inbox, not the welcome, so it is free to
// be multi-line — but the welcome that announces it is not.)
func TestBuildSpawnWelcome_SingleLineNoControlChars(t *testing.T) {
	cases := []struct {
		spawnContextMsgID int64
		hasInitialMessage bool
		spawnedBy         string
	}{
		{0, false, ""},           // no briefing, human spawner
		{42, true, ""},           // briefing with a task brief, human spawner
		{7, false, ""},           // briefing with group context only
		{42, true, "tclaude-PO"}, // agent-attributed welcome
	}
	for _, c := range cases {
		got := buildSpawnWelcome(
			"my-agent",
			"reviewer",
			"reviews PRs and posts notes",
			"reviewers",
			c.spawnContextMsgID,
			c.hasInitialMessage,
			"/home/dev/monorepo/services/api-feature-x",
			"feature-x",
			c.spawnedBy,
		)
		assert.False(t, strings.ContainsAny(got, "\n\t\r"), "welcome must be a single line, got %q", got)
		assert.True(t, paneinput.ValidFollowUp(got), "welcome should pass paneinput.ValidFollowUp; got %q", got)
	}
}

// TestBuildSpawnLaunchPrompt covers the launch-enrollment prompt builder:
// inline the briefing when it's short, fall back to the single-line pointer
// welcome otherwise. The fallback must be byte-identical to buildSpawnWelcome
// so the legacy and over-cap paths stay consistent.
func TestBuildSpawnLaunchPrompt(t *testing.T) {
	const (
		name      = "worker"
		role      = "reviewer"
		descr     = "reviews PRs"
		groupName = "alpha"
	)

	t.Run("short task brief is inlined", func(t *testing.T) {
		body := "Your task brief:\n\nAudit the auth module and report back."
		got := buildSpawnLaunchPrompt(name, role, descr, groupName, 42, true,
			body, "", "", "", 2000)
		assert.Contains(t, got, body, "the whole briefing rides inline, newlines and all")
		assert.Contains(t, got, "[system:", "still opens with the system welcome")
		assert.Contains(t, got, "tclaude agent", "keeps the coordination pointer")
		assert.Contains(t, got, "message #42", "notes the inbox copy by id")
		assert.Contains(t, got, "act on the brief", "a task brief tells the agent to act")
		assert.NotContains(t, got, "inbox read", "an inlined brief needs no inbox round-trip")
	})

	t.Run("group-context-only inline tells the agent to wait", func(t *testing.T) {
		body := "Group \"alpha\" startup context — shared guidance:\n\nSmall commits, tests first."
		got := buildSpawnLaunchPrompt(name, role, descr, groupName, 7, false,
			body, "", "", "", 2000)
		assert.Contains(t, got, body, "context inlined")
		assert.Contains(t, got, "wait for the first instruction", "no brief → wait")
		assert.NotContains(t, got, "act on the brief", "no brief → don't say act")
	})

	t.Run("over-cap brief falls back to the pointer welcome", func(t *testing.T) {
		body := "Your task brief:\n\n" + strings.Repeat("x", 5000)
		got := buildSpawnLaunchPrompt(name, role, descr, groupName, 42, true,
			body, "", "", "", 2000)
		want := buildSpawnWelcome(name, role, descr, groupName, 42, true, "", "", "")
		assert.Equal(t, want, got, "over-cap must be byte-identical to the pointer welcome")
		assert.NotContains(t, got, "xxxxx", "the long brief must not be inlined")
	})

	t.Run("inlining disabled (<=0) falls back to the pointer welcome", func(t *testing.T) {
		body := "Your task brief:\n\nshort"
		got := buildSpawnLaunchPrompt(name, role, descr, groupName, 42, true,
			body, "", "", "", 0)
		want := buildSpawnWelcome(name, role, descr, groupName, 42, true, "", "", "")
		assert.Equal(t, want, got, "disabled inlining must use the pointer welcome")
	})

	t.Run("empty body falls back to the pointer welcome", func(t *testing.T) {
		got := buildSpawnLaunchPrompt(name, role, descr, groupName, 0, false,
			"   ", "", "", "", 2000)
		want := buildSpawnWelcome(name, role, descr, groupName, 0, false, "", "", "")
		assert.Equal(t, want, got, "no briefing → pointer welcome (which says wait)")
		assert.Contains(t, got, "Wait for the first instruction")
	})

	t.Run("inline without inbox id omits the inbox note", func(t *testing.T) {
		// Edge case: the inbox insert failed (spawnContextMsgID <= 0) but the
		// caller still has the body. Inlining is then the agent's only copy, so
		// we must not claim a non-existent inbox message.
		body := "Your task brief:\n\ndo the thing"
		got := buildSpawnLaunchPrompt(name, role, descr, groupName, 0, true,
			body, "", "", "", 2000)
		assert.Contains(t, got, body, "brief still inlined")
		assert.Contains(t, got, "act on the brief")
		assert.NotContains(t, got, "saved to your inbox", "no inbox id → no inbox-copy claim")
		assert.NotContains(t, got, "message #", "no inbox id → no message-number reference")
	})
}

// TestSpawnBriefingFitsLaunch covers the predicate that decides whether a
// briefing can be delivered in full by the launch prompt (so no post-connect
// welcome is needed): empty, or short enough to inline.
func TestSpawnBriefingFitsLaunch(t *testing.T) {
	assert.True(t, spawnBriefingFitsLaunch("", 2000), "empty briefing fits (just 'wait')")
	assert.True(t, spawnBriefingFitsLaunch("   \n  ", 2000), "whitespace-only briefing fits")
	assert.True(t, spawnBriefingFitsLaunch("short brief", 2000), "short briefing fits")
	assert.True(t, spawnBriefingFitsLaunch(strings.Repeat("x", 2000), 2000), "exactly at the cap fits")
	assert.False(t, spawnBriefingFitsLaunch(strings.Repeat("x", 2001), 2000), "over the cap does not fit")
	// Disabling inlining (<=0) makes a non-empty briefing not fit, but an empty
	// one still fits (the welcome is just "wait" — no inlining involved).
	assert.False(t, spawnBriefingFitsLaunch("short brief", 0), "cap 0 → non-empty doesn't fit")
	assert.True(t, spawnBriefingFitsLaunch("", 0), "cap 0 → empty still fits (just 'wait')")
}

// TestBuildSpawnSeedPrompt covers the Codex launch-seed builder: a short/empty
// briefing rides in the seed in full (looking like the CC launch prompt, but
// with NO inbox-message id — the row doesn't exist at launch); a long briefing
// gets a stand-by seed whose real pointer welcome is injected post-connect.
func TestBuildSpawnSeedPrompt(t *testing.T) {
	const (
		name      = "codex-worker"
		role      = "reviewer"
		descr     = "reviews PRs"
		groupName = "crew"
	)

	t.Run("short briefing inlines in the seed without an inbox id", func(t *testing.T) {
		body := "Your task brief:\n\nAudit the auth module."
		got := buildSpawnSeedPrompt(name, role, descr, groupName, true,
			body, "", "", "", 2000)
		assert.Contains(t, got, body, "the short briefing rides inline in the seed")
		assert.Contains(t, got, "[system:", "seed opens with the system welcome")
		assert.Contains(t, got, "tclaude agent", "seed keeps the coordination pointer")
		assert.Contains(t, got, "act on the brief", "a task brief tells the agent to act")
		// No conv-id at launch → no inbox-message id, and no `inbox read`.
		assert.NotContains(t, got, "message #", "Codex seed has no inbox-message id at launch")
		assert.NotContains(t, got, "inbox read", "an inlined seed needs no inbox round-trip")
	})

	t.Run("empty briefing seeds a clean wait welcome (no [tclaude])", func(t *testing.T) {
		got := buildSpawnSeedPrompt(name, role, descr, groupName, false,
			"", "", "", "", 2000)
		assert.Contains(t, got, "[system:", "seed is a clean system welcome")
		assert.Contains(t, got, "Wait for the first instruction")
		assert.NotContains(t, got, "[tclaude]", "the old inert placeholder is gone")
	})

	t.Run("long briefing seeds a stand-by welcome, not the brief", func(t *testing.T) {
		body := "Your task brief:\n\n" + strings.Repeat("x", 5000)
		got := buildSpawnSeedPrompt(name, role, descr, groupName, true,
			body, "", "", "", 2000)
		assert.Contains(t, got, "[system:", "stand-by seed is a system welcome")
		assert.Contains(t, got, "stand by", "stand-by seed tells the agent to wait for the inbox briefing")
		assert.Contains(t, got, "tclaude agent inbox", "points the agent at its inbox")
		assert.NotContains(t, got, "xxxxx", "the long brief is NOT inlined into the seed")
		assert.NotContains(t, got, "[tclaude]", "the old inert placeholder is gone")
	})
}

func TestUngroupedReservationSurvivesHookFirst(t *testing.T) {
	setupTestDB(t)
	t.Cleanup(SetWaitTimingsForTest(0, 0))
	t.Cleanup(WaitForBackgroundForTest)
	const label = "spwn-alternative"
	const conv = "codex-unknown-until-start"
	p := spawnParams{AgentID: db.NewAgentID(), Name: "astra", retainStartedIdentity: true, Harness: harness.CodexName}
	reserved, held, fail := reserveLaunch(nil, &p, label, "", "", false)
	require.Nil(t, fail)
	require.True(t, reserved && held)
	pending, err := db.GetPendingSpawn(label)
	require.NoError(t, err)
	require.NotNil(t, pending)
	require.Equal(t, p.AgentID, pending.AgentID)
	require.Zero(t, pending.GroupID)
	// The synchronous poll can time out before the operator clears the
	// startup gate. A later click still names the first attempt.
	fail = &spawnFailure{Kind: "timeout"}
	settleFailedReservation(label, p.retainStartedIdentity, fail)
	require.Equal(t, core.SpawnUnconfirmedKind, fail.Kind)
	path, err := stewardChoicesPath()
	require.NoError(t, err)
	require.NoError(t, writeStewardChoices(path, []stewardAlternative{{ID: "saved", Name: p.Name, AgentID: p.AgentID}}))
	_, err = startStewardChoice("saved", "")
	require.ErrorContains(t, err, label)
	choices, err := readStewardChoices(path)
	require.NoError(t, err)
	require.Equal(t, p.AgentID, choices[0].AgentID)

	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID: label, ConvID: conv, Status: session.StatusIdle, Harness: harness.CodexName, CreatedAt: time.Now(),
	}))
	id, _, err := db.EnsureAgentForConv(conv, "session-start")
	require.NoError(t, err)
	require.Equal(t, p.AgentID, id)
	// The reaper can win the claim too, including after daemon restart.
	sweepOnePendingSpawn(pending)
	got, err := db.GetPendingSpawn(label)
	require.NoError(t, err)
	require.Nil(t, got)
	who, err := db.GetAgentByConv(conv)
	require.NoError(t, err)
	require.NotNil(t, who)
	require.Equal(t, "astra", who.PendingName)
	require.Equal(t, p.AgentID, who.AgentID)
}

func TestLateIdentityReservationScope(t *testing.T) {
	setupTestDB(t)
	regular := spawnParams{}
	held, _, fail := reserveLaunch(nil, &regular, "normal", "", "", false)
	require.Nil(t, fail)
	require.False(t, held, "ordinary ungrouped synchronous spawns defer ID allocation")
	pre := spawnParams{AgentID: db.NewAgentID()}
	held, _, fail = reserveLaunch(nil, &pre, "preset", "existing-conv", "", true)
	require.Nil(t, fail)
	require.False(t, held, "pre-enrollment already bound the stable id")
	async := spawnParams{AgentID: db.NewAgentID(), Async: true}
	_, _, fail = reserveLaunch(nil, &async, "async", "", "", false)
	require.NotNil(t, fail, "ungrouped async is still unsupported")

	held, _, fail = reserveLaunch(nil, &pre, "failed-before-fork", "", "", false)
	require.Nil(t, fail)
	require.True(t, held)
	failed := &spawnFailure{Kind: "spawn"}
	settleFailedReservation("failed-before-fork", false, failed)
	require.Equal(t, "spawn", failed.Kind)
	stored, err := db.GetPendingSpawn("failed-before-fork")
	require.NoError(t, err)
	require.Nil(t, stored)
}
