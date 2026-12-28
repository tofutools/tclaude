package agentd_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func briefNoteOf(t *testing.T, raw []byte) string {
	t.Helper()
	var out agentwire.SpawnResponse
	require.NoError(t, json.Unmarshal(raw, &out))
	return out.BriefNote
}

// Scenario: agents are started with a briefing above the limit for the first prompt. One that
// can run tclaude is pointed at its inbox; one that cannot gets all of it in the prompt.
func TestSpawn_AnAgentThatCannotRunTclaudeGetsItsWholeBriefing(t *testing.T) {
	brief := strings.Repeat("Paint the shed, but don't paint the door. ", 100) + "The last line."
	for name, tc := range map[string]struct {
		ask   map[string]any
		whole bool
	}{
		"claude":                {map[string]any{}, false},
		"claude dontAsk":        {map[string]any{"approval": "dontAsk", "sandbox": "off"}, true},
		"codex":                 {map[string]any{"harness": "codex"}, false},
		"codex read-only":       {map[string]any{"harness": "codex", "sandbox": harness.SandboxReadOnly}, true},
		"codex workspace-write": {map[string]any{"harness": "codex", "sandbox": harness.SandboxWorkspaceWrite}, true},
		"gemini plan":           {map[string]any{"harness": "gemini", "approval": "plan"}, true},
		"pi read-only":          {map[string]any{"harness": "pi", "approval": "read-only"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			f.HaveGroup("crew")
			tc.ask["name"], tc.ask["initial_message"] = "worker", brief
			spawn := f.AsHuman().SpawnWith("crew", tc.ask)
			require.Equal(t, http.StatusOK, spawn.Code, spawn.Raw)
			assert.Empty(t, briefNoteOf(t, spawn.Raw))
			prompt, ok := f.World.SpawnInitialPrompt(spawn.ConvID)
			require.True(t, ok)
			assert.Equal(t, tc.whole, strings.Contains(prompt, "The last line."), prompt[:min(len(prompt), 600)])
			agentd.WaitForBackgroundForTest()
			msg, err := db.GetAgentMessage(soleInboxMessage(t, spawn.ConvID).ID)
			require.NoError(t, err)
			assert.Equal(t, tc.whole, !msg.ReadAt.IsZero(), "read, as it was in the prompt")
		})
	}
}

// Scenario: a briefing that not even the start line takes. The agent starts, and the answer
// says that it has no task.
func TestSpawn_ABriefingTooLongForTheStartLineIsSaid(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	brief := strings.Repeat("'", agentwire.MaxInitialMessageBytes)
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "one", "harness": "codex", "sandbox": harness.SandboxReadOnly, "initial_message": brief})
	require.Equal(t, http.StatusOK, spawn.Code, spawn.Raw)
	assert.Contains(t, briefNoteOf(t, spawn.Raw), "has not got its startup briefing")
	spawn = f.AsHuman().SpawnWith("crew", map[string]any{"name": "two", "harness": "codex", "initial_message": brief})
	require.Equal(t, http.StatusOK, spawn.Code, spawn.Raw)
	assert.Empty(t, briefNoteOf(t, spawn.Raw), "it reads its inbox")
	spawn = f.AsHuman().SpawnWith("crew", map[string]any{"name": "three", "approval": "dontAsk", "sandbox": "off", "initial_message": brief})
	require.Equal(t, http.StatusOK, spawn.Code, spawn.Raw)
	assert.Contains(t, briefNoteOf(t, spawn.Raw), "only if your settings allow")
	var out agentwire.SpawnResponse
	require.NoError(t, json.Unmarshal(spawn.Raw, &out))
	assert.Contains(t, out.Resolved.Warnings, out.BriefNote, "where the CLI and the console show it")
}

// Scenario: such a Codex agent waits at a startup gate, so it is enrolled later, by the sweeper.
// It has its briefing already: nothing is typed into its pane.
func TestSpawn_AWholeBriefingIsNotRepeatedByTheSweeper(t *testing.T) {
	f := newFlow(t)
	t.Cleanup(agentd.SetAsyncSpawnInlineGraceForTest(time.Nanosecond))
	gated := &gatedCodexSpawner{t: t, w: f.World, inner: f.World.DefaultMocks(t).Spawner, sims: map[string]*testharness.CodexSim{}}
	prev := agentd.Spawn
	agentd.Spawn = gated
	t.Cleanup(func() { agentd.Spawn = prev })
	f.HaveGroup("crew")
	resp, _ := runSpawnCLI(t, f, &agent.SpawnParams{Group: "crew", Name: "worker", Harness: "codex", Sandbox: harness.SandboxReadOnly,
		InitialMessage: strings.Repeat("Paint the shed. ", 200)})
	require.Empty(t, resp.ConvID)
	convID := gated.firstTurn(t, resp.Label)
	agentd.RunPendingSpawnSweepForTest()
	agentd.WaitForBackgroundForTest()
	msg, err := db.GetAgentMessage(soleInboxMessage(t, convID).ID)
	require.NoError(t, err)
	assert.False(t, msg.ReadAt.IsZero())
	for _, sent := range f.World.Tmux.Sent() {
		assert.NotContains(t, sent.Text, "inbox read")
	}
}

// Scenario: with the old way of typing the welcome, the briefing is never in the prompt. The
// answer says so for an agent that cannot read its inbox, however short the briefing is.
func TestSpawn_ATypedWelcomeSaysThatTheBriefingIsNotRead(t *testing.T) {
	f := newFlow(t)
	legacy := true
	require.NoError(t, config.Save(&config.Config{Agent: &config.AgentConfig{SpawnLegacyInjection: &legacy}}))
	f.HaveGroup("crew")
	for approval, want := range map[string]bool{"read-only": true, "ask": false} {
		spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "pi-" + approval, "harness": "pi", "approval": approval, "initial_message": "Paint the shed."})
		require.Equal(t, http.StatusOK, spawn.Code, spawn.Raw)
		assert.Equal(t, want, briefNoteOf(t, spawn.Raw) != "", approval)
	}
}

// Scenario: Codex agents wait at a startup gate and are enrolled later. The briefing of one is
// short but for its attached files: it is pointed at its inbox, where the files are named. The
// other's fits, and it is told nothing twice.
func TestSpawn_TheSweeperGoesByWhatTheLaunchDid(t *testing.T) {
	for name, tc := range map[string]struct {
		task   string
		points bool
	}{
		"above the limit with its files": {strings.Repeat("x", 1900), true},
		"below it":                       {"Paint the shed", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			t.Cleanup(agentd.SetAsyncSpawnInlineGraceForTest(time.Nanosecond))
			gated := &gatedCodexSpawner{t: t, w: f.World, inner: f.World.DefaultMocks(t).Spawner, sims: map[string]*testharness.CodexSim{}}
			prev := agentd.Spawn
			agentd.Spawn = gated
			t.Cleanup(func() { agentd.Spawn = prev })
			f.HaveGroup("crew")
			file := filepath.Join(testutil.CanonicalTempDir(t), strings.Repeat("plan", 30)+".txt")
			require.NoError(t, os.WriteFile(file, []byte("red"), 0o600))
			spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "harness": "codex", "async": true, "initial_message": tc.task, "attachments": []string{file}})
			require.Equal(t, http.StatusOK, spawn.Code, string(spawn.Raw))
			require.Empty(t, spawn.ConvID)
			convID := gated.firstTurn(t, spawn.Label)
			agentd.RunPendingSpawnSweepForTest()
			agentd.WaitForBackgroundForTest()

			msg, err := db.GetAgentMessage(soleInboxMessage(t, convID).ID)
			require.NoError(t, err)
			assert.Contains(t, msg.Body, filepath.Base(file))
			assert.Equal(t, tc.points, msg.ReadAt.IsZero())
			pointed := false
			for _, sent := range f.World.Tmux.Sent() {
				pointed = pointed || strings.Contains(sent.Text, "inbox read")
			}
			assert.Equal(t, tc.points, pointed)
		})
	}
}

// Scenario: an agent that perhaps cannot run tclaude, and one that can, are cloned with a long
// handoff, get a long mail, and have their context cleared. The first gets every text whole; the
// other is pointed at its inbox.
func TestSpawn_WhatComesLaterIsWholeForAnAgentThatCannotReadItsInbox(t *testing.T) {
	long := func(what string) string { return what + " " + strings.Repeat("and the door, ", 400) + "end of " + what }
	for approval, whole := range map[string]bool{"dontAsk": true, "auto": false} {
		t.Run(approval, func(t *testing.T) {
			f := newFlow(t)
			f.HaveGroup("crew")
			_, err := db.SetAgentGroupDefaultContext("crew", "Use brushes.")
			require.NoError(t, err)
			spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "approval": approval, "sandbox": "off", "initial_message": long("task")})
			require.Equal(t, http.StatusOK, spawn.Code, string(spawn.Raw))
			agentd.WaitForBackgroundForTest()

			id, err := db.InsertAgentMessage(&db.AgentMessage{FromConv: "peer-aaaa-bbbb-cccc", ToConv: spawn.ConvID, Subject: "more", Body: long("mail")})
			require.NoError(t, err)
			nudge := agentd.MessageNudgeTextForTest(id)
			assert.Equal(t, whole, strings.Contains(nudge, "end of mail"))
			assert.Equal(t, !whole, strings.Contains(nudge, "inbox read"))

			c := f.AsHuman().CloneWith(spawn.ConvID, map[string]any{"no_copy_conv": true, "follow_up": long("handoff")})
			require.Equal(t, http.StatusOK, c.Code, string(c.Raw))
			prompt, ok := f.World.SpawnInitialPrompt(c.NewConv)
			require.True(t, ok)
			assert.Equal(t, whole, strings.Contains(prompt, "end of handoff"))

			_, err = db.SetAgentGroupDefaultContext("crew", "Use rollers.")
			require.NoError(t, err)

			require.Equal(t, http.StatusOK, postReincarnate(t, reincDashMux(t), spawn.ConvID, map[string]any{"mode": "clear"}).Code)
			agentd.WaitForBackgroundForTest()
			agentID, err := db.AgentIDForConv(spawn.ConvID)
			require.NoError(t, err)
			after, err := db.GetAgent(agentID)
			require.NoError(t, err)
			require.NotEqual(t, spawn.ConvID, after.CurrentConvID)
			prompt, ok = f.World.SpawnInitialPrompt(after.CurrentConvID)
			require.True(t, ok)
			assert.Equal(t, whole, strings.Contains(prompt, "end of task"))
			assert.Contains(t, prompt, "Use rollers.", "the group's context as it is now")
		})
	}
}

// Scenario: an OpenCode agent whose tools are denied is cloned. The session row does not keep the
// tools, so the clone's own record must: by it the daemon knows that it cannot read its inbox.
func TestSpawn_ACloneKeepsItsToolsOnRecord(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("crew")
	spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "harness": "opencode", "tools": "deny"})
	require.Equal(t, http.StatusOK, spawn.Code, string(spawn.Raw))
	c := f.AsHuman().CloneWith(spawn.ConvID, map[string]any{"no_copy_conv": true})
	require.Equal(t, http.StatusOK, c.Code, string(c.Raw))
	profile, err := db.AgentRelaunchProfileForConv(c.NewConv)
	require.NoError(t, err)
	require.NotNil(t, profile)
	require.NotNil(t, profile.ToolGovernance)
	assert.Equal(t, "deny", *profile.ToolGovernance)
	id, err := db.InsertAgentMessage(&db.AgentMessage{FromConv: "peer-aaaa-bbbb-cccc", ToConv: c.NewConv, Subject: "more", Body: strings.Repeat("and the door\r\n", 400) + "to the end"})
	require.NoError(t, err)
	assert.Contains(t, agentd.MessageNudgeTextForTest(id), "to the end")
}

// Scenario: the enrollment of a waiting agent fails after it has become a member of its group, at
// one of its later writes or at the briefing itself. Meanwhile the operator changes the agent. The
// next sweep delivers the briefing and leaves the changes; one after that, nothing twice.
func TestSpawn_ARetriedEnrollmentDeliversTheBriefing(t *testing.T) {
	for name, trigger := range map[string]string{
		"a write before it": `CREATE TRIGGER busy BEFORE UPDATE OF effective_sandbox_config ON agents BEGIN SELECT RAISE(ABORT, 'busy'); END`,
		"the briefing":      `CREATE TRIGGER busy BEFORE INSERT ON agent_messages BEGIN SELECT RAISE(ABORT, 'busy'); END`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			t.Cleanup(agentd.SetAsyncSpawnInlineGraceForTest(time.Nanosecond))
			gated := &gatedCodexSpawner{t: t, w: f.World, inner: f.World.DefaultMocks(t).Spawner, sims: map[string]*testharness.CodexSim{}}
			prev := agentd.Spawn
			agentd.Spawn = gated
			t.Cleanup(func() { agentd.Spawn = prev })
			g := f.HaveGroup("crew")
			spawn := f.AsHuman().SpawnWith("crew", map[string]any{"name": "worker", "harness": "codex", "async": true, "role": "painter",
				"task_ref_url": "https://example.com/shed", "initial_message": strings.Repeat("Paint the shed. ", 200),
				"permission_overrides": map[string]any{agentd.PermHumanNotify: "grant"}})
			require.Equal(t, http.StatusOK, spawn.Code, string(spawn.Raw))
			require.Empty(t, spawn.ConvID)
			row, err := db.GetPendingSpawn(spawn.Label)
			require.NoError(t, err)
			require.NotEmpty(t, row.PermissionOverrides)
			require.NotEmpty(t, row.TaskURL)
			convID := gated.firstTurn(t, spawn.Label)
			pointers := func() (n int) {
				agentd.WaitForBackgroundForTest()
				for _, sent := range f.World.Tmux.Sent() {
					n += strings.Count(sent.Text, "inbox read")
				}
				return n
			}

			database, err := db.Open()
			require.NoError(t, err)
			_, err = database.Exec(trigger)
			require.NoError(t, err)
			agentd.RunPendingSpawnSweepForTest()
			require.Len(t, f.ListGroupMembers("crew"), 1, "it is a member already")
			has, err := db.HasStartupContext(convID)
			require.NoError(t, err)
			require.False(t, has)
			assert.Zero(t, pointers())
			back, err := db.GetPendingSpawn(spawn.Label)
			require.NoError(t, err)
			require.NotNil(t, back, "it is tried again")

			require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{GroupID: g.ID, ConvID: convID, Role: "carpenter"}))
			_, err = db.SetAgentTaskRef(row.AgentID, "https://example.com/door", "")
			require.NoError(t, err)
			require.NoError(t, db.SetAgentPermissionOverride(convID, agentd.PermHumanNotify, db.PermEffectDeny, "operator"))
			_, err = database.Exec(`DROP TRIGGER busy`)
			require.NoError(t, err)
			agentd.RunPendingSpawnSweepForTest()
			soleInboxMessage(t, convID)
			assert.Equal(t, 1, pointers())
			m, err := db.FindMemberInGroup(g.ID, convID)
			require.NoError(t, err)
			assert.Equal(t, "carpenter", m.Role)
			ref, err := db.GetAgentTaskRef(row.AgentID)
			require.NoError(t, err)
			assert.Equal(t, "https://example.com/door", ref.URL)
			overrides, err := db.ListAgentPermissionOverridesForConv(convID)
			require.NoError(t, err)
			assert.Equal(t, db.PermEffectDeny, overrides[agentd.PermHumanNotify])

			require.NoError(t, db.InsertPendingSpawn(row))
			agentd.RunPendingSpawnSweepForTest()
			soleInboxMessage(t, convID)
			assert.Equal(t, 1, pointers())
			gone, err := db.GetPendingSpawn(spawn.Label)
			require.NoError(t, err)
			assert.Nil(t, gone)
		})
	}
}
