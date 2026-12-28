package agentd_test

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processes"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/claude/resumeprovenance"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const folderOwner = "cron-folder-owner"

// ownedSchedule is a schedule that starts agents, and the agent in a sandbox that owns it.
type ownedSchedule struct {
	f *testharness.Flow
	// root holds the owner's launch folder "mine" and whatever a test puts beside it.
	root, mine string
	group      *db.AgentGroup
	job        int64
}

type ownedScheduleSetup struct {
	harness, mode, implementation string
	trustDir                      bool
	workerSandbox                 string
	// grants are the rules of the group's sandbox profile, which the owner was launched with too.
	grants func(root string) []db.SandboxFilesystemGrant
}

func inTheLayer() ownedScheduleSetup {
	return ownedScheduleSetup{harness: harness.DefaultName, mode: harness.ClaudeSandboxOff,
		implementation: string(sandboxpolicy.ImplementationTclaudeLayer)}
}

func haveOwnedSchedule(t *testing.T, s ownedScheduleSetup) *ownedSchedule {
	t.Helper()
	f := triggerFlow(t)
	t.Cleanup(agentd.SetTclaudeLayerHostAvailabilityForTest(func() error { return nil }))
	o := &ownedSchedule{f: f, root: testutil.CanonicalTempDir(t), group: f.HaveGroup("workers")}
	o.mine = filepath.Join(o.root, "mine")
	require.NoError(t, os.MkdirAll(o.mine, 0o755))

	f.HaveConvWithTitle(folderOwner, "owner")
	haveSpawnCapableSandboxParent(t, f, "workers", folderOwner, s.harness, s.mode)
	o.ownerRunsIn(t, o.mine, s.implementation)
	if s.grants != nil {
		_, err := db.CreateSandboxProfile(&db.SandboxProfile{Name: "rules", Filesystem: s.grants(o.root)})
		require.NoError(t, err)
		_, err = db.SetAgentGroupSandboxProfile("workers", "rules")
		require.NoError(t, err)
	}
	snapshot, err := db.ResolveEffectiveSandboxSnapshot(o.group.ID, "")
	require.NoError(t, err)
	owner, err := db.AgentIDForConv(folderOwner)
	require.NoError(t, err)
	require.NoError(t, db.SetAgentEffectiveSandboxConfig(owner, &snapshot))

	profile := &db.SpawnProfile{Name: "worker", Harness: s.harness, Sandbox: s.workerSandbox,
		SandboxImplementation: s.implementation}
	if s.trustDir {
		profile.TrustDir = &s.trustDir
	}
	_, err = db.CreateSpawnProfile(profile)
	require.NoError(t, err)
	o.job, err = db.InsertAgentCronJob(&db.AgentCronJob{
		Name: "nightly", OwnerConv: folderOwner, TargetKind: db.CronTargetGroup, GroupID: o.group.ID,
		IntervalSeconds: 3600, Enabled: true, ActionKind: db.CronActionSpawn,
		SpawnProfile: "worker", SpawnInstructionTemplate: "work",
		SpawnConcurrencyPolicy: db.CronConcurrencyAllow, SpawnMaxLiveWorkers: 9,
	})
	require.NoError(t, err)
	return o
}

func (o *ownedSchedule) ownerRunsIn(t *testing.T, dir, implementation string) {
	t.Helper()
	sess, err := db.FindSessionByConvID(folderOwner)
	require.NoError(t, err)
	require.NotNil(t, sess)
	sess.Cwd, sess.SandboxImplementation = dir, implementation
	launch, err := resumeprovenance.Capture(dir)
	require.NoError(t, err)
	provenance, err := resumeprovenance.Encode(launch)
	require.NoError(t, err)
	require.NoError(t, db.SaveSession(sess))
	require.NoError(t, db.SetSessionResumeProvenance(sess.ID, provenance))
}

// startsIn makes dir, sets it as the group's folder and gives what a run of the schedule does.
func (o *ownedSchedule) startsIn(t *testing.T, dir string) (status, detail string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	_, err := db.SetAgentGroupDefaultCwd("workers", dir)
	require.NoError(t, err)
	return runCronNowWithDetail(t, o.f, o.job)
}

func (o *ownedSchedule) mustStartIn(t *testing.T, dir string) {
	t.Helper()
	status, detail := o.startsIn(t, dir)
	require.Equal(t, "spawned", status, detail)
}

func (o *ownedSchedule) mustNotStartIn(t *testing.T, dir string) string {
	t.Helper()
	status, detail := o.startsIn(t, dir)
	require.Equal(t, "launch_dir_restricted", status, detail)
	return detail
}

// groupFolderIsWhereItRuns makes the folder that conv was launched in the group's.
func groupFolderIsWhereItRuns(t *testing.T, group, conv string) {
	t.Helper()
	sess, err := db.FindSessionByConvID(conv)
	require.NoError(t, err)
	require.NotNil(t, sess)
	_, err = db.SetAgentGroupDefaultCwd(group, sess.Cwd)
	require.NoError(t, err)
}

// A schedule starts agents in the folder its owner was launched in and below, with trust_dir
// and without, and nowhere else.
func TestScheduledSpawn_StartsWhereItsOwnerCanWrite(t *testing.T) {
	for name, trust := range map[string]bool{"with trust_dir": true, "without": false} {
		t.Run(name, func(t *testing.T) {
			setup := inTheLayer()
			setup.trustDir = trust
			o := haveOwnedSchedule(t, setup)
			o.mustStartIn(t, o.mine)
			o.mustStartIn(t, filepath.Join(o.mine, "sub", "folder"))
			refusal := map[bool]string{true: "trust_dir_restricted", false: "launch_dir_restricted"}[trust]
			for _, elsewhere := range []string{"other", "mine-too"} {
				status, detail := o.startsIn(t, filepath.Join(o.root, elsewhere))
				require.Equal(t, refusal, status, detail)
				assert.Contains(t, detail, filepath.Join(o.root, elsewhere), "it names the folder")
				assert.Contains(t, detail, o.mine, "and where the owner runs")
			}
			status, detail := o.startsIn(t, o.root)
			require.Equal(t, refusal, status, detail)
		})
	}
}

// The sandbox profile's rules count: a folder that it lets the owner write starts agents too,
// one that it denies doesn't, wherever that lies.
func TestScheduledSpawn_KeepsToTheOwnersSandboxRules(t *testing.T) {
	setup := inTheLayer()
	setup.grants = func(root string) []db.SandboxFilesystemGrant {
		for _, dir := range []string{"shared", "read", filepath.Join("mine", "secret")} {
			require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o755))
		}
		return []db.SandboxFilesystemGrant{
			{Path: filepath.Join(root, "shared"), Access: sandboxpolicy.AccessWrite},
			{Path: filepath.Join(root, "read"), Access: sandboxpolicy.AccessRead},
			{Path: filepath.Join(root, "mine", "secret"), Access: sandboxpolicy.AccessDeny},
		}
	}
	o := haveOwnedSchedule(t, setup)
	o.mustStartIn(t, o.mine)
	o.mustStartIn(t, filepath.Join(o.root, "shared", "below"))
	o.mustNotStartIn(t, filepath.Join(o.root, "read"))
	o.mustNotStartIn(t, filepath.Join(o.mine, "secret"))
	o.mustNotStartIn(t, filepath.Join(o.mine, "secret", "below"))

	// Each start asks anew: what the profile denies from now on is denied from now on.
	open := filepath.Join(o.mine, "open")
	o.mustStartIn(t, open)
	profile, err := db.GetSandboxProfile("rules")
	require.NoError(t, err)
	profile.Filesystem = append(profile.Filesystem, db.SandboxFilesystemGrant{Path: open, Access: sandboxpolicy.AccessDeny})
	require.NoError(t, db.UpdateSandboxProfile(profile))
	o.mustNotStartIn(t, open)
}

// Without its profile the owner has the folder that it was launched in, and no more.
func TestScheduledSpawn_OwnerWhoseSandboxProfileIsGone(t *testing.T) {
	setup := inTheLayer()
	setup.grants = func(root string) []db.SandboxFilesystemGrant {
		require.NoError(t, os.MkdirAll(filepath.Join(root, "shared"), 0o755))
		return []db.SandboxFilesystemGrant{{Path: filepath.Join(root, "shared"), Access: sandboxpolicy.AccessWrite}}
	}
	o := haveOwnedSchedule(t, setup)
	o.mustStartIn(t, filepath.Join(o.root, "shared"))
	_, err := db.SetAgentGroupSandboxProfile("workers", "")
	require.NoError(t, err)
	_, err = db.DeleteSandboxProfile("rules")
	require.NoError(t, err)
	o.mustNotStartIn(t, filepath.Join(o.root, "shared"))
	o.mustStartIn(t, o.mine)
}

// A folder counts by where its path leads at the start.
func TestScheduledSpawn_FollowsLinksAtEachStart(t *testing.T) {
	o := haveOwnedSchedule(t, inTheLayer())
	inside, outside, link := filepath.Join(o.mine, "inside"), filepath.Join(o.root, "outside"), filepath.Join(o.mine, "link")
	require.NoError(t, os.MkdirAll(inside, 0o755))
	require.NoError(t, os.MkdirAll(outside, 0o755))
	require.NoError(t, os.Symlink(inside, link))
	o.mustStartIn(t, link)
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(outside, link))
	assert.Contains(t, o.mustNotStartIn(t, link), outside, "it says where the link leads")

	// So does the folder that the owner was launched in.
	o.mustStartIn(t, o.mine)
	require.NoError(t, os.Rename(o.mine, o.mine+"-moved"))
	require.NoError(t, os.Symlink(outside, o.mine))
	o.mustNotStartIn(t, o.mine)
	// Another folder of that name is not it either.
	require.NoError(t, os.Remove(o.mine))
	o.mustNotStartIn(t, o.mine)
}

func TestScheduledSpawn_OwnerThatRunsElsewhereNow(t *testing.T) {
	setup := inTheLayer()
	o := haveOwnedSchedule(t, setup)
	o.mustStartIn(t, o.mine)
	other := filepath.Join(o.root, "other")
	require.NoError(t, os.MkdirAll(other, 0o755))
	o.ownerRunsIn(t, other, setup.implementation)
	o.mustNotStartIn(t, o.mine)
	o.mustStartIn(t, other)
}

// haveRepository makes a repository in dir, and a worktree of it.
func haveRepository(t *testing.T, dir, worktree string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for _, args := range [][]string{{"init", "-q"}, {"commit", "-q", "--allow-empty", "-m", "first"}, {"worktree", "add", "-q", worktree}} {
		gitIn(t, dir, args...)
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func assertNoProofLeft(t *testing.T, root string) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		assert.NotContains(t, filepath.Base(path), clcommon.SpawnDirWriteProofPrefix)
		return err
	}))
}

// Starting in a repository gives write access to its shared Git folders too.
func TestScheduledSpawn_NamesTheRepositoryThatRefusesIt(t *testing.T) {
	o := haveOwnedSchedule(t, inTheLayer())
	repo, worktree := filepath.Join(o.root, "repo"), filepath.Join(o.mine, "worktree")
	haveRepository(t, repo, worktree)
	assert.Contains(t, o.mustNotStartIn(t, worktree), "Git repository in "+repo)
}

// An owner that was launched in a repository, or in a worktree of one, starts agents there.
func TestScheduledSpawn_InTheOwnersRepository(t *testing.T) {
	for name, setup := range map[string]ownedScheduleSetup{
		"in the layer": inTheLayer(),
		"in claude's sandbox": {harness: harness.DefaultName, mode: harness.ClaudeSandboxOn,
			implementation: string(sandboxpolicy.ImplementationHarnessBuiltin), workerSandbox: harness.ClaudeSandboxOn},
	} {
		t.Run(name, func(t *testing.T) {
			o := haveOwnedSchedule(t, setup)
			repo, worktree := filepath.Join(o.root, "repo"), filepath.Join(o.root, "worktree")
			haveRepository(t, repo, worktree)
			hidden := filepath.Join(repo, ".worktrees", "feature")
			gitIn(t, repo, "worktree", "add", "-q", hidden)
			for _, launchedIn := range []string{repo, worktree, hidden} {
				o.ownerRunsIn(t, launchedIn, setup.implementation)
				o.mustStartIn(t, launchedIn)
				if setup.implementation == string(sandboxpolicy.ImplementationHarnessBuiltin) {
					o.mustNotStartIn(t, filepath.Join(repo, ".git", "hooks"))
				}
			}
			if setup.implementation == string(sandboxpolicy.ImplementationHarnessBuiltin) {
				apart, data := filepath.Join(o.root, "apart"), filepath.Join(o.root, "data")
				require.NoError(t, os.MkdirAll(apart, 0o755))
				gitIn(t, apart, "init", "-q", "--separate-git-dir", data)
				o.ownerRunsIn(t, apart, setup.implementation)
				o.mustStartIn(t, apart)
				o.mustNotStartIn(t, filepath.Join(data, "hooks"))
			}
			assertNoProofLeft(t, o.root)
		})
	}
}

// Where a rule denies the folder around the owner's worktree, its launch opens the worktree
// and not the main checkout.
func TestScheduledSpawn_WorktreeUnderADeniedFolder(t *testing.T) {
	setup := inTheLayer()
	setup.grants = func(root string) []db.SandboxFilesystemGrant {
		return []db.SandboxFilesystemGrant{{Path: root, Access: sandboxpolicy.AccessDeny}}
	}
	o := haveOwnedSchedule(t, setup)
	repo, worktree := filepath.Join(o.root, "repo"), filepath.Join(o.root, "worktree")
	haveRepository(t, repo, worktree)
	o.ownerRunsIn(t, worktree, setup.implementation)
	assert.Contains(t, o.mustNotStartIn(t, repo), "can't write in the folder "+repo)
	o.ownerRunsIn(t, repo, setup.implementation)
	o.mustStartIn(t, repo)
}

// Of an owner in its harness's own sandbox only its launch folder counts, for workers of that
// sandbox. One that can write nothing starts nothing that can.
func TestScheduledSpawn_OwnerInItsHarnesssOwnSandbox(t *testing.T) {
	builtin := string(sandboxpolicy.ImplementationHarnessBuiltin)
	t.Run("claude", func(t *testing.T) {
		o := haveOwnedSchedule(t, ownedScheduleSetup{harness: harness.DefaultName, mode: harness.ClaudeSandboxOn,
			implementation: builtin, workerSandbox: harness.ClaudeSandboxOn})
		o.mustStartIn(t, o.mine)
		o.mustStartIn(t, filepath.Join(o.mine, "sub"))
		o.mustNotStartIn(t, filepath.Join(o.root, "other"))
		o.mustNotStartIn(t, filepath.Join(o.mine, ".claude"))
		o.mustNotStartIn(t, filepath.Join(o.mine, "sub", ".git", "hooks"))
	})
	t.Run("codex read-only", func(t *testing.T) {
		o := haveOwnedSchedule(t, ownedScheduleSetup{harness: harness.CodexName, mode: harness.SandboxReadOnly,
			implementation: builtin, workerSandbox: harness.SandboxReadOnly, trustDir: true})
		assert.Contains(t, o.mustNotStartIn(t, o.mine), "read-only")
	})
}

// The operator's schedules start agents in any folder.
func TestScheduledSpawn_TheOperatorsStartsAnywhere(t *testing.T) {
	o := haveOwnedSchedule(t, inTheLayer())
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE agent_cron_jobs SET operator_authored = 1, owner_agent = '' WHERE id = ?`, o.job)
	require.NoError(t, err)
	o.mustStartIn(t, filepath.Join(o.root, "other"))
}

// Nothing is left behind in the folder, whether an agent started in it or not.
func TestScheduledSpawn_RemovesItsProof(t *testing.T) {
	o := haveOwnedSchedule(t, inTheLayer())
	o.mustStartIn(t, o.mine)
	assertNoProofLeft(t, o.root)

	t.Cleanup(agentd.SetHumanMessageNotifierForTest(func(_, _, _, _, _ string) {}))
	const spender = "cron-folder-spender"
	o.f.HaveMember("workers", spender)
	seedAgentCostSession(t, "spender-session", spender, 30)
	blockSpawnLimit(t, db.UsageScopeGroup, o.group.ID, 25)
	agentd.PollUsageRulesForTest(time.Now())
	told := len(o.ownerInbox(t))
	status, detail := o.startsIn(t, o.mine)
	require.NotEqual(t, "spawned", status)
	require.Contains(t, detail, "cap")
	assertNoProofLeft(t, o.root)
	assert.Len(t, o.ownerInbox(t), told, "a limit passes by itself")
}

func (o *ownedSchedule) ownerInbox(t *testing.T) []string {
	t.Helper()
	inbox, err := db.ListAgentMessagesForConv(folderOwner, 50)
	require.NoError(t, err)
	var bodies []string
	for _, m := range inbox {
		bodies = append(bodies, m.Subject+"\n"+m.Body)
	}
	return bodies
}

// The owner and the operator hear once of a refusal that repeats, and again after a start.
func TestScheduledSpawn_ARefusalThatStaysIsToldOnce(t *testing.T) {
	o := haveOwnedSchedule(t, inTheLayer())
	other := filepath.Join(o.root, "other")
	o.mustNotStartIn(t, other)
	o.mustNotStartIn(t, other)
	told := o.ownerInbox(t)
	require.Len(t, told, 1)
	assert.Contains(t, told[0], `schedule "nightly" stopped`)
	assert.Contains(t, told[0], other)
	assert.Contains(t, told[0], "Change the folder of the group")
	assert.Len(t, operatorNotices(t), 1)

	o.mustStartIn(t, o.mine)
	o.mustNotStartIn(t, other)
	assert.Len(t, o.ownerInbox(t), 2)
}

// An agent is told at once when what it saves could start nothing. Switching off, another time
// and another name always work.
func TestScheduledSpawn_AnAgentSavesOnlyWhatCanStart(t *testing.T) {
	o := haveOwnedSchedule(t, inTheLayer())
	other := filepath.Join(o.root, "other")
	require.NoError(t, os.MkdirAll(other, 0o755))
	folder := func(dir string) {
		_, err := db.SetAgentGroupDefaultCwd("workers", dir)
		require.NoError(t, err)
	}
	require.NoError(t, db.GrantAgentPermission(folderOwner, agentd.PermGroupsMessagesSchedule, "test"))
	path := fmt.Sprintf("/v1/cron/%d", o.job)
	call := func(method, path string, body any, want int) string {
		t.Helper()
		rec := agentReq(t, o.f, folderOwner, method, path, body)
		require.Equal(t, want, rec.Code, rec.Body.String())
		return rec.Body.String()
	}
	add := map[string]any{"name": "second", "target": "group:workers", "interval": "8h", "action_kind": "spawn",
		"spawn_profile": "worker", "spawn_instruction_template": "work"}
	count := func() int {
		jobs, err := db.ListAgentCronJobs()
		require.NoError(t, err)
		return len(jobs)
	}

	folder(other)
	says := call(http.MethodPost, "/v1/cron", add, http.StatusForbidden)
	assert.Contains(t, says, "launch_dir_restricted")
	assert.Contains(t, says, "Ask-Human")
	assert.Equal(t, 1, count(), "nothing is saved")
	call(http.MethodPatch, path, map[string]any{"spawn_instruction_template": "other work"}, http.StatusForbidden)
	call(http.MethodPatch, path, map[string]any{"name": "nightly-2", "interval": "2h"}, http.StatusOK)
	call(http.MethodPost, path+"/disable", nil, http.StatusNoContent)
	call(http.MethodPost, path+"/enable", nil, http.StatusForbidden)
	call(http.MethodPatch, path, map[string]any{"enabled": true}, http.StatusForbidden)
	job, err := db.GetAgentCronJob(o.job)
	require.NoError(t, err)
	assert.False(t, job.Enabled)
	assert.Equal(t, "work", job.SpawnInstructionTemplate)

	// The operator saves it all the same, and is told.
	rec := testharness.Serve(o.f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, path+"/enable", nil)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "can't start agents as things are")

	folder(o.mine)
	call(http.MethodPost, path+"/disable", nil, http.StatusNoContent)
	call(http.MethodPost, path+"/enable", nil, http.StatusNoContent)
	assert.NotContains(t, call(http.MethodPost, "/v1/cron", add, http.StatusOK), "warnings")
	assert.Equal(t, 2, count())
}

// With --ask-human the operator decides, about this one thing: it is the agent's schedule still.
func TestScheduledSpawn_TheOperatorLetsItBeSaved(t *testing.T) {
	o := haveOwnedSchedule(t, inTheLayer())
	other := filepath.Join(o.root, "other")
	require.NoError(t, os.MkdirAll(other, 0o755))
	_, err := db.SetAgentGroupDefaultCwd("workers", other)
	require.NoError(t, err)
	require.NoError(t, db.GrantAgentPermission(folderOwner, agentd.PermGroupsMessagesSchedule, "test"))
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	change := func() (int, string) {
		req := testharness.JSONRequest(t, http.MethodPatch, fmt.Sprintf("/v1/cron/%d", o.job),
			map[string]any{"spawn_instruction_template": "other work"})
		req.Header.Set("X-Tclaude-Ask-Human", "30s")
		rec := testharness.Serve(o.f.Mux, agentd.AsAgentPeer(req, folderOwner))
		return rec.Code, rec.Body.String()
	}
	no := agentd.StubApprovalForTest(false)
	code, says := change()
	no()
	assert.Equal(t, http.StatusForbidden, code, says)
	asked, restore := agentd.StubCountingApprovalForTest(true)
	t.Cleanup(restore)
	code, says = change()
	require.Equal(t, http.StatusOK, code, says)
	assert.EqualValues(t, 1, asked())
	assert.Contains(t, says, "saved, not run")
	assert.Contains(t, says, "the operator has to own it")
	job, err := db.GetAgentCronJob(o.job)
	require.NoError(t, err)
	assert.Equal(t, "other work", job.SpawnInstructionTemplate)
	assert.False(t, job.OperatorAuthored)
	o.mustNotStartIn(t, other)
}

// A trigger that an agent owns keeps to the same rule, and says so to who saves it.
func TestTriggeredSpawn_StartsWhereItsOwnerCanWrite(t *testing.T) {
	o := haveOwnedSchedule(t, inTheLayer())
	f, other := o.f, filepath.Join(o.root, "other")
	require.NoError(t, os.MkdirAll(other, 0o755))
	f.HaveConvWithTitle(refusalAuthor, "author")
	f.HaveMember("workers", refusalAuthor)
	require.NoError(t, db.GrantAgentPermission(folderOwner, agentd.PermGroupsTriggersManage, "test"))
	owner, err := db.AgentIDForConv(folderOwner)
	require.NoError(t, err)
	ruleID, err := db.InsertTriggerRule(&db.TriggerRule{Name: "reviews", Enabled: true, OwnerAgent: owner,
		ScopeKind: db.TriggerScopeGroup, GroupID: o.group.ID, Source: db.TriggerSourcePROpened,
		DraftFilter: db.TriggerDraftExclude, Actions: []db.TriggerAction{{Type: db.TriggerActionSpawn,
			Spawn: &db.TriggerSpawnAction{Profile: "worker", InstructionTemplate: "Review {{pr.url}}.", MaxLiveWorkers: 5}}}})
	require.NoError(t, err)
	folder := func(dir string) {
		_, err := db.SetAgentGroupDefaultCwd("workers", dir)
		require.NoError(t, err)
	}
	saved := func() string {
		rec := testharness.Serve(agentd.BuildDashboardHandlerForTest(), dashReq(t, http.MethodPatch,
			fmt.Sprintf("/api/triggers/%d", ruleID), map[string]any{"cooldown_seconds": 0, "row_version": triggerVersion(t, ruleID)}))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return rec.Body.String()
	}
	folder(other)
	assert.Contains(t, saved(), "can't start agents as things are")
	assert.Equal(t, "launch_dir_restricted", openPR(t, ruleID, 1).Outcome)
	assert.Len(t, o.ownerInbox(t), 1)
	folder(o.mine)
	assert.NotContains(t, saved(), "warnings")
	outcome := openPR(t, ruleID, 2)
	assert.Equal(t, "spawned", outcome.Outcome, outcome.Detail)
}

func triggerVersion(t *testing.T, id int64) int64 {
	t.Helper()
	rule, err := db.GetTriggerRule(id)
	require.NoError(t, err)
	return rule.RowVersion
}

// So does a process: a run whose step only a worker could take is refused at its start, and one
// that a member can take has a warning.
func TestProcessSpawn_StartsWhereItsOwnerCanWrite(t *testing.T) {
	o := haveOwnedSchedule(t, inTheLayer())
	root := filepath.Join(o.f.World.HomeDir, ".tclaude", "process-runtime-authoring")
	t.Cleanup(processes.SetProcessStoreRootForTest(root))
	t.Cleanup(processes.ResetProcessRunRuntimeForTest())
	performer := model.Performer{Kind: model.PerformerAgent, Profile: "worker", Prompt: "Do it.", Spawn: model.SpawnAllowed}
	putProcessRuntimeTemplate(t, root, performerTemplate("work", performer, nil))
	require.NoError(t, db.GrantAgentPermission(folderOwner, agentd.PermProcessRunsStart, "test"))
	other := filepath.Join(o.root, "other")
	require.NoError(t, os.MkdirAll(other, 0o755))
	start := func(dir, id string) (int, string) {
		_, err := db.SetAgentGroupDefaultCwd("workers", dir)
		require.NoError(t, err)
		rec := agentReq(t, o.f, folderOwner, http.MethodPost, "/v1/process/runs", map[string]any{
			"id": id, "templateId": "work", "group": "workers", "authorizeProgramProfiles": []string{}})
		processes.WaitForProcessDispatchForTest()
		return rec.Code, rec.Body.String()
	}
	code, says := start(other, "run_refused")
	assert.Equal(t, http.StatusForbidden, code, says)
	assert.Contains(t, says, other)
	_, err := db.GetProcessRun("run_refused")
	assert.ErrorIs(t, err, db.ErrProcessRunNotFound)

	code, says = start(o.mine, "run_spawns")
	require.Equal(t, http.StatusCreated, code, says)
	assert.Equal(t, "spawned", showPerformerRun(t, o.f, "run_spawns").Commands[0].Performer.Resolution)

	havePerformerAgent(t, o.f, "workers", "process-member-conv", "helper", "worker", "idle")
	code, says = start(other, "run_member")
	require.Equal(t, http.StatusCreated, code, says)
	assert.Contains(t, says, "no worker spawned as things are")
}

// A node that waits is asked again on each sweep. Its owner hears once, also while another
// spawn profile starts agents for it.
func TestProcessSpawn_AWaitingNodeIsToldOnce(t *testing.T) {
	setup := inTheLayer()
	setup.trustDir = true
	o := haveOwnedSchedule(t, setup)
	root := filepath.Join(o.f.World.HomeDir, ".tclaude", "process-runtime-authoring")
	t.Cleanup(processes.SetProcessStoreRootForTest(root))
	t.Cleanup(processes.ResetProcessRunRuntimeForTest())
	trusts := false
	_, err := db.CreateSpawnProfile(&db.SpawnProfile{Name: "plain", Harness: setup.harness,
		SandboxImplementation: setup.implementation, TrustDir: &trusts})
	require.NoError(t, err)
	_, err = db.SetAgentGroupDefaultProfile("workers", "worker")
	require.NoError(t, err)
	shared := filepath.Join(o.root, "shared")
	require.NoError(t, os.MkdirAll(shared, 0o755))
	require.NoError(t, db.GrantAgentPermission(folderOwner, agentd.PermProcessRunsStart, "test"))
	for _, profile := range []string{"", "plain"} {
		putProcessRuntimeTemplate(t, root, performerTemplate("work"+profile,
			model.Performer{Kind: model.PerformerAgent, Role: "nobody", Prompt: "Do it.",
				Fallback: &model.PerformerFallback{Action: model.FallbackSpawn, Profile: profile}}, nil))
	}
	start := func(profile, id string) {
		rec := agentReq(t, o.f, folderOwner, http.MethodPost, "/v1/process/runs", map[string]any{
			"id": id, "templateId": "work" + profile, "group": "workers", "authorizeProgramProfiles": []string{}})
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		processes.WaitForProcessDispatchForTest()
	}
	refusals := func() (n int) {
		for _, m := range o.ownerInbox(t) {
			if strings.Contains(m, "stopped") {
				n++
			}
		}
		return n
	}
	// The owner may write in the shared folder, but trust_dir isn't for it: "plain" starts there,
	// the group's default profile doesn't.
	profile := &db.SandboxProfile{Name: "wide", Filesystem: []db.SandboxFilesystemGrant{{Path: shared, Access: sandboxpolicy.AccessWrite}}}
	_, err = db.CreateSandboxProfile(profile)
	require.NoError(t, err)
	_, err = db.SetAgentGroupSandboxProfile("workers", "wide")
	require.NoError(t, err)
	snapshot, err := db.ResolveEffectiveSandboxSnapshot(o.group.ID, "")
	require.NoError(t, err)
	owner, err := db.AgentIDForConv(folderOwner)
	require.NoError(t, err)
	require.NoError(t, db.SetAgentEffectiveSandboxConfig(owner, &snapshot))
	_, err = db.SetAgentGroupDefaultCwd("workers", shared)
	require.NoError(t, err)

	start("", "run_waits")
	for i := range 3 {
		start("plain", fmt.Sprintf("run_plain_%d", i))
		processes.SweepProcessAgentDispatchesForTest()
		assert.Equal(t, "spawned", showPerformerRun(t, o.f, fmt.Sprintf("run_plain_%d", i)).Commands[0].Performer.Resolution)
	}
	assert.Equal(t, 1, refusals())
}
