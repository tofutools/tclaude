//ci:reads docs/assets/

package agentd_test

// docshots_test.go is the seeded server behind scripts/docs/screenshots.sh,
// which regenerates the dashboard images in README.md and docs/. It holds no
// browser code: the test seeds invented data into the isolated HOME newFlow
// sets up, serves the real dashboard mux and waits. The driver in
// scripts/e2e/drive/docshots captures the pages; it is a nested module so go-rod
// stays out of the main go.mod. Gated so `go test ./...` never serves anything.
//
// The script compiles this binary with a build overlay that freezes the wall
// clock of time.Now at the manifest's frozenTime, so the seeds below stamp
// time.Now() and every age, quota window and cost day in the daemon comes out the
// same on every run.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/common/usageapi"
	"github.com/tofutools/tclaude/pkg/claude/common/usagerules"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processes"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup/fleetbackuptest"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/claude/process/store"
	"github.com/tofutools/tclaude/pkg/claude/remoteaccess"
	"github.com/tofutools/tclaude/pkg/claude/routeadapter"
	"github.com/tofutools/tclaude/pkg/claude/routebroker"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const (
	docRepo   = "https://github.com/acme/webshop"
	learnRepo = "https://github.com/you/my-project"
	// docHome is the fictional operator home every seeded path lives under, so
	// images show tidy paths instead of the test's temp dir.
	docHome      = "/home/dev"
	learnProject = docHome + "/code/my-project"
	learnAlice   = "1ea40000-0000-4000-8000-00000000a11c"
	orgAda       = "0a900000-0000-4000-8000-000000000011"
	orgBen       = "0a900000-0000-4000-8000-000000000012"
	orgCleo      = "0a900000-0000-4000-8000-000000000013"
	orgDora      = "0a900000-0000-4000-8000-000000000014"
	orgSale      = "0a900000-0000-4000-8000-000000000017"
)

// docAgent is one seeded fleet member.
type docAgent struct {
	dir                                       string // "" means by project and startBranch
	conv, title, role, harness, model, effort string
	status, detail                            string // "" leaves the session "running"
	online, owner                             bool
	cost                                      float64
	// startBranch is the launch branch; nowBranch, when set, is the worktree
	// branch the agent moved to; the dashboard stacks the two as INIT/NOW.
	startBranch, nowBranch string
	taskURL, taskLabel     string
	descr                  string
	tags                   []string
	age, last              time.Duration
	project                string // the folder under ~/git; "" means webshop
}

// docPR describes the fake PR the git-info resolver reports for a branch.
type docPR struct {
	number int
	state  string
	checks string // gh statusCheckRollup JSON
}

type learnAgent struct {
	conv, title, model, status, detail string
	dir                                string // "" means learnProject
	branch                             string // "" means main in dir
	age, last                          time.Duration
}

// TestDocShotsManifest runs in CI: each manifest target must exist, and each
// dashboard image the docs embed must come from the manifest. Terminal images
// (term-*.png) are drawn by hand.
func TestDocShotsManifest(t *testing.T) {
	raw, err := os.ReadFile("../../../scripts/docs/shots.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Shots []struct {
			Target string `json:"target"`
		} `json:"shots"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	targets := map[string]bool{}
	for _, s := range manifest.Shots {
		targets[filepath.Base(s.Target)] = true
		if _, err := os.Stat(filepath.Join("../../..", s.Target)); err != nil {
			t.Errorf("manifest target: %v", err)
		}
	}
	assets, err := filepath.Glob("../../../docs/assets/*.png")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range assets {
		name := filepath.Base(a)
		if !targets[name] && !strings.HasPrefix(name, "term-") {
			t.Errorf("docs/assets/%s is not in scripts/docs/shots.json, so it cannot be regenerated", name)
		}
	}
}

// TestDocShotsServe seeds the fixture named by TCLAUDE_DOCSHOTS_FIXTURE, writes
// the server's URL to <TCLAUDE_DOCSHOTS_SERVE>/url and serves until a file named
// stop appears there.
func TestDocShotsServe(t *testing.T) {
	dir := os.Getenv("TCLAUDE_DOCSHOTS_SERVE")
	if dir == "" {
		t.Skip("docs screenshot server: run scripts/docs/screenshots.sh")
	}
	before := time.Now()
	time.Sleep(20 * time.Millisecond)
	if !time.Now().Round(0).Equal(before.Round(0)) {
		t.Fatal("the wall clock is not frozen: build through scripts/docs/screenshots.sh")
	}
	srv, page := seedDocFixture(t, os.Getenv("TCLAUDE_DOCSHOTS_FIXTURE"))
	serveDocFixture(t, dir, srv, page, nil)
}

// seedDocFixture builds the named fixture's world in the isolated HOME newFlow
// sets up and returns the dashboard handler that serves it, warmed so the first
// frame is complete. page reports a fixture served on the popup handler, whose
// pages need the listener's own URL (serveDocFixture sets it). TestSandboxServe
// shares it, adding its own "full" fixture.
func seedDocFixture(t *testing.T, fixture string) (mux http.Handler, page bool) {
	t.Helper()
	f := newFlow(t)
	standInTerminal(t, "printf '> '\nexec cat >/dev/null")
	var (
		repo string
		prs  map[string]docPR
	)
	switch fixture {
	case "fleet", "collab", "steward", "steward-alternative", "steward-switch", "steward-edit", "steward-roster", "page", "chat", "chat-asks", "chat-stuck", "collab-fleet", "collab-quiet", "fleet-limit", "fleet-budget", sandboxFullFixture:
		repo = docRepo
		prs = map[string]docPR{
			"checkout-redesign": {1482, "open", docChecks(14, 0)},
			"search-index-v2":   {1477, "open", docChecks(9, 3)},
			"search-reranker":   {1491, "draft", docChecks(2, 0)},
			"gemini-onboarding": {1488, "open", docChecks(12, 0)},
			"payments-retry":    {1469, "open", docChecks(11, 1, "fail")},
		}
	case "org-cron-results", "org-map", "org", "org-workflow", "org-glance", "org-sandbox", "org-sandbox-real", "org-checkout", "org-route", "org-arrange", "org-topics", "org-chat", "org-chat-ben", "org-chat-thread", "org-chat-waiting", "org-board", "org-board-next", "org-asks", "org-phone", "org-phone-terminal", "story-new", "story-team", "story-split", "story-clone", "story-sale", "story-app", "story-small", "story-back":
		repo = docRepo
		prs = map[string]docPR{
			"checkout-steps": {212, "open", docChecks(8, 0)},
			"search-typos":   {215, "open", docChecks(5, 2)},
			"sale-load-test": {219, "open", docChecks(3, 0)},
		}
	case "learn-library", "learn", "learn-chat", "learn-new", "learn-lead", "learn-setup", "learn-profile", "learn-keep", "learn-power", "learn-find",
		"learn-backups", "learn-link", "learn-link-joined", "learn-link-trusted", "learn-link-shared", "learn-link-admin":
		repo = learnRepo
		prs = map[string]docPR{
			"readme-typos": {12, "open", docChecks(6, 0)},
			"more-tests":   {13, "open", docChecks(4, 2)},
		}
	default:
		t.Fatalf("unknown fixture %q", fixture)
	}
	t.Cleanup(agentd.SetGitInfoResolverWithChecksForTest(
		func(_, branch string) (string, string, int, string, string, string, bool) {
			pr, ok := prs[branch]
			if !ok {
				return repo, "main", 0, "", "", "", true
			}
			return repo, "main", pr.number, repo + "/pull/" + itoa(pr.number), pr.state, pr.checks, true
		}))
	if fixture == "collab-fleet" || fixture == "collab-quiet" {
		seedCollabFleet(t, f, fixture == "collab-quiet")
	} else if strings.HasPrefix(fixture, "org") {
		seedDocOrg(t, f)
		if fixture == "org-workflow" {
			seedDocWorkflow(t, f)
		}
	} else if strings.HasPrefix(fixture, "story") {
		seedStory(t, f, fixture)
	} else if repo == docRepo {
		seedDocFleet(t, f)
	} else if fixture == "learn-new" {
		nameLearnNode(t)
		haveLearnRepo(t, filepath.Join(f.World.HomeDir, "code/my-project"))
	} else if _, linked := linkFixtures[fixture]; linked || fixture == "learn-lead" {
		seedLearnAlone(t, f, learnProject)
	} else if fixture == "learn-library" || fixture == "learn-setup" || fixture == "learn-profile" || fixture == "learn-keep" || fixture == "learn-power" || fixture == "learn-find" {
		// A real folder lets the dashboard restart a stopped agent.
		project := filepath.Join(f.World.HomeDir, "code/my-project")
		haveLearnRepo(t, project)
		seedLearnAlone(t, f, project)
		switch fixture {
		case "learn-library":
			// Mix two local CLIs in one roster so the reader can check
			// the launch settings without calling either provider.
			seedDocProfiles(t)
			if _, err := db.CreateGroupTemplate(&db.GroupTemplate{
				Name: "review-pair", Descr: "Claude Code implements, Codex reviews",
				Agents: []db.GroupTemplateAgent{
					{Ordinal: 0, Name: "builder", Role: "developer", Descr: "Implements the patch", SpawnProfile: "sonnet-dev"},
					{Ordinal: 1, Name: "reviewer", Role: "reviewer", Descr: "Checks the diff independently", SpawnProfile: "sol-codex"},
				},
			}); err != nil {
				t.Fatalf("review pair: %v", err)
			}
		case "learn-keep":
			seedLearnEarlier(t, f)
		case "learn-power":
			const bob = "1ea40000-0000-4000-8000-0000000b0b01"
			seedLearnSession(t, f, learnAgent{conv: bob, title: "bob", model: "Sonnet 5.5", status: "idle", dir: project, age: 10 * time.Minute, last: time.Minute})
			f.HaveMemberWithRole("hello", bob, "developer")
		case "learn-find":
			if err := f.World.CCs.GetByLabel("lbl-alice").WriteUserTurn("checkout.go: Checkout timed out after 30s. Check the payment retry loop."); err != nil {
				t.Fatalf("checkout transcript: %v", err)
			}
		}
	} else {
		seedLearnTeam(t, f)
	}
	t.Cleanup(remoteaccess.SetMachineNamesForTest("devbox", "192.168.1.20"))
	enableDocFeatures(t) // after the teams, which write a config of their own
	switch fixture {
	case "steward-alternative", "steward-switch", "steward-edit", "steward-roster":
		// Keep the role address distinct from both agents in the walkthrough.
		cfg, err := config.Load()
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Join(f.World.HomeDir, "git", "webshop"), 0700))
		cfg.Steward = &config.StewardConfig{Name: "pilot", Dir: "~/git"}
		require.NoError(t, config.Save(cfg))
		pilot := summonDocSteward(t, f, "pilot-3f8ac612")
		if fixture == "steward-roster" {
			f.MarkOffline(rowForStewardTest(t, pilot))
		}
	case "steward":
		seedDocSteward(t, f)
	case "page":
		seedDocPage(t)
	case "chat", "chat-asks", "chat-stuck":
		seedDocChat(t, f, fixture)
	case "fleet-limit":
		seedDocLimit(t, f)
	case "fleet-budget":
		seedDocBudget(t)
	case "learn-backups":
		// Record a completed pass in the fixture's isolated home. The in-memory
		// store needs neither a real backup repository nor a password.
		fleetbackuptest.IsolateHarnessDirs(t)
		enableBackup(t, true)
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fleetbackup.Run(t.Context(), cfg.BackupSettings(), &fleetbackuptest.Store{}); err != nil {
			t.Fatalf("seed backup: %v", err)
		}
	case "learn-chat":
		seedLearnChat(t, f)
	case "org-chat", "org-chat-ben", "org-chat-thread", "org-chat-waiting":
		seedOrgChat(t, f)
	case "org-glance", "org-phone-terminal": // dora waits for the operator
		row, err := db.LoadSession("lbl-dora")
		if err != nil || row == nil {
			t.Fatalf("dora's session: %v", err)
		}
		row.Status, row.StatusDetail = "awaiting_permission", "Bash"
		if err := db.SaveSession(row); err != nil {
			t.Fatalf("dora waits: %v", err)
		}
	case "org-sandbox", "org-sandbox-real": // the webshop works in tclaude's sandbox, under a profile; cleo without one
		folder := docHome + "/Documents"
		if fixture == "org-sandbox-real" { // an agent is started in it: the closed folder has to exist
			folder = testutil.CanonicalTempDir(t)
		}
		closed := []sandboxpolicy.FilesystemGrant{{Path: folder, Access: sandboxpolicy.AccessDeny}}
		profile, err := db.CreateSandboxProfile(&db.SandboxProfile{Name: "private-folders", Filesystem: closed})
		if err != nil {
			t.Fatalf("sandbox profile: %v", err)
		}
		s := &sandboxSeeder{t: t, f: f}
		s.api(http.MethodPut, "/v1/groups/webshop/sandbox-profile", map[string]any{"name": "private-folders"}, nil)
		for _, name := range []string{"ada", "ben", "cleo"} {
			row, err := db.LoadSession("lbl-" + name)
			if err != nil || row == nil {
				t.Fatalf("%s's session: %v", name, err)
			}
			row.OSSandboxState, row.SandboxImplementation = "on", "tclaude-layer"
			row.OSSandboxSource = "tclaude-layer (bubblewrap; host network)"
			applied := []sandboxpolicy.AppliedProfile{{Scope: sandboxpolicy.ScopeGroup, ID: profile, Name: "private-folders"}}
			snapshot := sandboxpolicy.NewSnapshot(sandboxpolicy.EffectiveProfile{Filesystem: closed}, applied)
			row.EffectiveSandbox = &snapshot
			if name == "cleo" {
				row.OSSandboxState, row.HarnessBuiltinMode, row.SandboxImplementation, row.OSSandboxSource = "off", "danger-full-access", "off", ""
				group, err := db.GetAgentGroupByName("webshop")
				if err != nil {
					t.Fatalf("webshop: %v", err)
				}
				omitted := sandboxpolicy.DerivedOmittedProfilesSnapshot()
				omitted.ResolutionGroupID = group.ID
				row.EffectiveSandbox = &omitted
				row.Cwd = testutil.CanonicalTempDir(t) // it is started again there
			}
			if err := db.SaveSession(row); err != nil {
				t.Fatalf("%s's sandbox: %v", name, err)
			}
			agent, err := db.AgentIDForConv(row.ConvID)
			if err == nil {
				err = db.SetAgentEffectiveSandboxConfig(agent, row.EffectiveSandbox)
			}
			if err != nil {
				t.Fatalf("%s's sandbox: %v", name, err)
			}
		}
	case "org-map":
		seedDocFleetMap(t, f)
	case "org-arrange":
		f.HaveGroup("checkout")
	case "org-topics":
		seedOrgChat(t, f)
		s := &sandboxSeeder{t: t, f: f, dash: agentd.BuildDashboardHandlerForTest()}
		for _, name := range []string{"checkout", "returns"} {
			s.agentAPI(orgAda, http.MethodPost, "/v1/chat/channels", map[string]any{"group": "webshop", "name": name}, nil)
		}
	case "org-checkout", "story-clone":
		s := &sandboxSeeder{t: t, f: f}
		s.api(http.MethodPost, "/v1/groups", map[string]any{"name": "checkout", "parent": "webshop", "default_cwd": docHome + "/git/webshop"}, nil)
	case "org-cron-results":
		seedOrgChat(t, f)
		dash := &sandboxSeeder{t: t, f: f, dash: agentd.BuildDashboardHandlerForTest()}
		for _, name := range []string{"standup-ping", "weekly-review"} {
			dash.dashAPI(http.MethodPost, "/api/cron", map[string]any{
				"target": "group:webshop", "interval": "1h", "name": name,
				"body": "Post a short update in the team chat.", "enabled": name == "standup-ping",
			}, nil)
		}
		jobs, err := db.ListAgentCronJobs()
		require.NoError(t, err)
		for _, job := range jobs {
			if job.Name != "standup-ping" {
				continue
			}
			at := time.Now().Add(-3 * time.Hour)
			_, err := db.InsertAgentCronRun(&db.AgentCronRun{JobID: job.ID, FiredAt: at, Status: "send_failed",
				ErrorMsg: "queue message for webshop: database is locked"})
			require.NoError(t, err)
			require.NoError(t, db.UpdateAgentCronJobLastRun(job.ID, at, "send_failed"))
		}
	case "org-route":
		seedOrgRoute(t)
	case "org-board":
		seedOrgChat(t, f)
		seedOrgBoard(t, f)
	case "org-board-next":
		seedOrgChat(t, f)
		s := &sandboxSeeder{t: t, f: f}
		for _, title := range []string{"Gift cards", "Banner: the sale begins on Monday"} {
			s.api(http.MethodPost, "/v1/groups/webshop/taskboard/tasks", map[string]any{"title": title, "stage": "next"}, nil)
		}
	case "org-asks", "org-phone": // on the phone, two questions wait as well
		if fixture == "org-phone" {
			seedOrgChat(t, f)
		}
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Agent == nil {
			cfg.Agent = &config.AgentConfig{}
		}
		cfg.Agent.DefaultPermissions = config.BundledSkillDefaultPermissions // as after the setup in Install
		if err := config.Save(cfg); err != nil {
			t.Fatal(err)
		}
		// ada may not make a group, and asks.
		raiseAccessRequest(&sandboxSeeder{t: t, f: f, dash: agentd.BuildDashboardHandlerForTest()}, orgAda, "300s", "/v1/groups", map[string]any{"name": "newsletter"})
	case sandboxFullFixture:
		seedDocSteward(t, f)
		seedSandboxFull(t, f)
	}

	page = fixture == "page"
	mux = agentd.BuildDashboardHandlerForTest()
	if stage, ok := linkFixtures[fixture]; ok {
		mux = linkLaptop(t, mux, stage)
	}
	switch fixture {
	case "steward-switch", "steward-edit", "steward-roster":
		mux = docStewardSwitch(t, f, mux, fixture == "steward-roster")
	case "learn-lead":
		mux = answered(t, f, mux, aliceAnswers)
	case "learn-setup", "story-team", "story-sale", "story-app", "story-back":
		mux = newAgentsWork(t, f, mux)
	case "learn-profile": // the new agent has done its task
		mux = afterPost(mux, "/spawn", func(body []byte) {
			var spawned struct {
				Label string `json:"label"`
			}
			if err := json.Unmarshal(body, &spawned); err != nil {
				t.Errorf("new agent: %v", err)
				return
			}
			row, err := db.LoadSession(spawned.Label)
			if err != nil {
				t.Errorf("session of the new agent: %v", err)
				return
			}
			row.Status = "idle"
			if err := db.SaveSession(row); err != nil {
				t.Errorf("new agent idle: %v", err)
			}
		})
	case "story-clone":
		mux = copyIsNamed(t, f, mux, "ben-c-1")
	case "story-split":
		mux = copyIsNamed(t, f, mux, "ada-c-1")
	case "learn-keep":
		mux = aliceGoesOn(t, f, mux)
	case "org-chat":
		mux = answered(t, f, mux, adaAnswers)
	case "org-chat-ben":
		mux = answered(t, f, mux, benAnswers)
	case "org-chat-thread":
		mux = benIsDone(t, f, mux)
	case "org-phone-terminal":
		mux = doraMayRun(t, mux)
	}
	if page {
		// The page's origin is a *.ui.localhost host on this same listener.
		mux = agentd.BuildPopupHandlerForTest()
	}
	// Warm the branch-link and CI caches before the browser's first poll so
	// every badge is drawn on the first frame. The in-process fetches need the
	// popup base URL set; it is cleared again before the browser connects.
	restorePopup := agentd.SetPopupBaseURLForTest("http://127.0.0.1:0")
	t.Cleanup(restorePopup)
	_ = fetchDashSnapshot(t, mux)
	agentd.WaitForBackgroundForTest()
	_ = fetchDashSnapshot(t, mux)
	restorePopup()
	return mux, page
}

// enableDocFeatures switches on what a new installation has on, so that every picture shows
// the same tabs as the reader's own dashboard.
func enableDocFeatures(t *testing.T) {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	cfg.Features = &config.FeaturesConfig{Taskboard: new(true), Chat: new(true)}
	if err := config.Save(cfg); err != nil {
		t.Fatalf("config: %v", err)
	}
}

// serveDocFixture serves mux on ln (nil: a random loopback port), writes the
// server's URL to <dir>/url and serves until a file named stop appears there.
func serveDocFixture(t *testing.T, dir string, mux http.Handler, page bool, ln net.Listener) {
	t.Helper()
	srv := httptest.NewUnstartedServer(mux)
	if ln != nil {
		_ = srv.Listener.Close()
		srv.Listener = ln
	}
	srv.Start()
	defer srv.Close()
	if page {
		// A page's origin names the dashboard's port.
		t.Cleanup(agentd.SetPopupBaseURLForTest(srv.URL))
	}
	tmp := filepath.Join(dir, "url.tmp")
	if err := os.WriteFile(tmp, []byte(srv.URL), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "url")); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func seedDocFleet(t *testing.T, f *testharness.Flow) {
	t.Helper()

	// Collapsed neighbours, so the tree reads like a real installation.
	for _, g := range []string{"data-pipeline", "infra"} {
		f.HaveGroup(g)
	}
	main := f.HaveGroup("webshop")
	if _, err := db.SetAgentGroupDefaultCwd("webshop", docHome+"/git/webshop"); err != nil {
		t.Fatalf("group cwd: %v", err)
	}
	for _, sub := range []string{"webshop-release-2.4", "webshop-perf"} {
		g := f.HaveGroup(sub)
		if _, err := db.SetAgentGroupParent(g.ID, "webshop"); err != nil {
			t.Fatalf("nest %s: %v", sub, err)
		}
	}

	agents := []docAgent{
		{conv: "d0c00000-0000-4000-8000-000000000001", title: "lead", descr: "Plans the sprint, reviews and merges", role: "lead", owner: true,
			harness: "claude", model: "Opus 5.5", effort: "high", status: "idle", online: true, cost: 41.20,
			startBranch: "main", taskURL: "https://linear.app/acme/issue/SHOP-212", taskLabel: "SHOP-212",
			age: 26 * time.Hour, last: 4 * time.Minute},
		{conv: "d0c00000-0000-4000-8000-000000000002", title: "checkout-ui", taskURL: "https://linear.app/acme/issue/SHOP-198", taskLabel: "SHOP-198", descr: "Checkout page redesign", role: "dev",
			harness: "claude", model: "Sonnet 5.5", effort: "medium", status: "working", detail: "Edit", online: true, cost: 6.85,
			startBranch: "main", nowBranch: "checkout-redesign", age: 3 * time.Hour, last: 8 * time.Second},
		{conv: "d0c00000-0000-4000-8000-000000000003", title: "search-indexer", taskURL: "https://linear.app/acme/issue/SHOP-205", taskLabel: "SHOP-205", descr: "Search relevance v2", role: "dev",
			harness: "codex", model: "gpt-6.1-sol", effort: "high", status: "working", detail: "Bash", online: true, cost: 12.40,
			startBranch: "search-index-v2", nowBranch: "search-reranker", age: 5 * time.Hour, last: 3 * time.Second},
		{conv: "d0c00000-0000-4000-8000-000000000004", title: "onboarding-copy", taskURL: "https://linear.app/acme/issue/SHOP-219", taskLabel: "SHOP-219", descr: "Onboarding copy refresh", role: "dev",
			harness: "gemini", model: "gemini-3-pro", status: "idle", online: true, cost: 2.10,
			startBranch: "gemini-onboarding", age: 90 * time.Minute, last: 12 * time.Minute},
		{conv: "d0c00000-0000-4000-8000-000000000005", title: "payments-fix", taskURL: "https://linear.app/acme/issue/SHOP-207", taskLabel: "SHOP-207", descr: "Retry failed card payments", role: "dev",
			harness: "copilot", model: "gpt-6-luna", effort: "xhigh", status: "awaiting_permission", online: true, cost: 4.75,
			startBranch: "payments-retry", age: 2 * time.Hour, last: 45 * time.Second},
		{conv: "d0c00000-0000-4000-8000-000000000006", title: "cold-reviewer", descr: "Fresh-eyes PR review", role: "reviewer",
			harness: "opencode", model: "openai/gpt-5.6-sol", effort: "medium", status: "idle", online: true, cost: 1.30,
			startBranch: "main", tags: []string{"review"}, age: 40 * time.Minute, last: 20 * time.Minute},
		{conv: "d0c00000-0000-4000-8000-000000000007", title: "perf-audit", taskURL: "https://linear.app/acme/issue/SHOP-176", taskLabel: "SHOP-176", descr: "Lighthouse budget", role: "dev",
			harness: "claude", model: "Opus 5.5", effort: "medium", online: false, cost: 9.60,
			startBranch: "lighthouse-budget", age: 30 * time.Hour, last: 26 * time.Hour},
	}
	for _, a := range agents {
		seedDocAgent(t, f, main.ID, "webshop", a)
	}
	// A subscription account shows per-agent what-if cost (≈$) only when the
	// operator opts in; do so, as most fleet operators running the dashboard do.
	if err := config.Save(&config.Config{
		Cost:       &config.CostConfig{ShowOnSubscription: true},
		Federation: &config.FederationConfig{Name: "dev@box"},
	}); err != nil {
		t.Fatalf("cost config: %v", err)
	}
	seedDocUsage(t)
	clearLogin, err := agentd.SeedAuthoredOpenPRsForTest("acme-dev", docRepo, []agentd.AuthoredOpenPRForTest{
		{Number: 1491, Title: "Rerank search results with click signals", Draft: true, Passed: 2},
		{Number: 1488, Title: "Refresh onboarding copy", Passed: 12},
		{Number: 1482, Title: "Checkout page redesign", Passed: 14},
		{Number: 1477, Title: "Search index v2", Passed: 9, Pending: 3},
		{Number: 1469, Title: "Retry failed card payments", Passed: 11, Failed: 1},
	})
	if err != nil {
		t.Fatalf("seed open PRs: %v", err)
	}
	t.Cleanup(clearLogin)
	seedDocUsageHistory(t) // the Usage tab only appears once history exists
	seedDocProfiles(t)
	seedDocCostHistory(t, agents)
	seedDocMail(t, f, main.ID, agents)
	seedDocAudit(t, agents)
	seedDocSandboxProfile(t)
	seedDocTemplate(t)
	seedDocProcess(t, f)
}

// seedDocChat has the team talk in the chat, as the sandbox does. In
// "chat" all is calm; in "chat-asks" two questions wait for the operator, and in "chat-stuck" an
// agent is stuck in its terminal too.
func seedDocChat(t *testing.T, f *testharness.Flow, fixture string) {
	t.Helper()
	// One model name, as the chat says it, in all pictures.
	if err := db.UpdateSessionModel("lbl-cold-reviewer", "Haiku 5.5"); err != nil {
		t.Fatalf("model: %v", err)
	}
	if fixture != "chat-stuck" {
		row, err := db.LoadSession("lbl-payments-fix")
		if err != nil || row == nil {
			t.Fatalf("payments-fix: %v", err)
		}
		row.Status = "idle"
		if err := db.SaveSession(row); err != nil {
			t.Fatalf("payments-fix: %v", err)
		}
	}
	s := &sandboxSeeder{t: t, f: f, dash: agentd.BuildDashboardHandlerForTest()}
	seedSandboxDrawingBoards(s) // the board's tasks have some
	seedSandboxTaskboard(s)
	seedSandboxChat(s)
	if fixture != "chat" {
		return
	}
	var asked struct {
		Waiting []struct {
			First struct {
				ID   string `json:"id"`
				Body string `json:"body"`
			} `json:"first"`
		} `json:"waiting"`
	}
	s.api(http.MethodGet, "/v1/chat/waiting?on=operator", nil, &asked)
	if len(asked.Waiting) != 2 {
		t.Fatalf("the team asks two things, and here it is %d", len(asked.Waiting))
	}
	for _, thread := range asked.Waiting {
		answer := "One form, please."
		if strings.Contains(thread.First.Body, "go out") {
			answer = "With 2.4, on Thursday."
		}
		s.api(http.MethodPost, "/v1/chat/posts", map[string]any{"thread": thread.First.ID, "body": answer}, nil)
	}
	s.api(http.MethodPost, "/v1/chat/read", map[string]any{"everything": true}, nil)
}

// standInTerminal has each terminal that is opened run script, with invented output. The real
// attach command runs this process's own binary, which here is the test binary: it would run the
// test suite in the window and show this machine's paths.
func standInTerminal(t *testing.T, script string) {
	t.Helper()
	t.Cleanup(agentd.SetTermWSHookForTest(&agentd.TermWSHook{
		RewriteCommand: func(string, string) (string, string) { return script, "" },
	}))
}

// docStewardSwitch gives the operator a saved local alternative. The fixture
// plays the answering harness, so the real dashboard checks the reply before
// it offers a switch. Nothing contacts either provider.
func docStewardSwitch(t *testing.T, f *testharness.Flow, dash http.Handler, offline bool) http.Handler {
	t.Helper()
	const conv = "d0c00000-0000-4000-8000-0000000000a5"
	team := f.HaveGroup("helpers")
	folder := filepath.Join(f.World.HomeDir, "git", "webshop")
	seedDocAgent(t, f, team.ID, "helpers", docAgent{
		conv: conv, title: "astra", role: "assistant", harness: harness.CodexName, dir: folder,
		model: "gpt-6.1-sol", status: "idle", online: true, startBranch: "main",
		age: time.Hour, last: time.Minute,
	})
	require.NoError(t, db.SetConversationResumeProfile(conv, db.ConversationResumeProfile{
		Version: db.RelaunchProfileVersion, Harness: harness.CodexName, Cwd: folder,
	}))
	id, err := db.AgentIDForConv(conv)
	require.NoError(t, err)
	require.NoError(t, db.SetAgentRelaunchProfile(id, db.AgentRelaunchProfile{
		Version: db.RelaunchProfileVersion, CodexAppServer: new(false),
	}))
	seed := &sandboxSeeder{t: t, f: f, dash: dash}
	seed.dashAPI(http.MethodPost, "/api/steward/alternatives", map[string]string{"agent_id": id}, nil)
	if offline {
		f.MarkOffline(rowForStewardTest(t, conv))
		return dash
	}
	return afterPost(dash, "/steward/check", func(_ []byte) {
		rows, err := db.ListAgentMessagesForConv(conv, 1)
		if err != nil || len(rows) == 0 {
			t.Errorf("no Steward check in astra's inbox: %v", err)
			return
		}
		msg := rows[0]
		_, answer, ok := strings.Cut(msg.Body, "exact text: ")
		if !ok || msg.Subject != "Steward availability check" {
			t.Error("expected a Steward availability check")
			return
		}
		req := testharness.JSONRequest(t, http.MethodPost, fmt.Sprintf("/v1/messages/%d/reply", msg.ID), map[string]string{"body": answer})
		rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(req, conv))
		if rec.Code != http.StatusOK {
			t.Errorf("Steward check reply: %d %s", rec.Code, rec.Body.String())
		}
	})
}

func summonDocSteward(t *testing.T, f *testharness.Flow, title string) string {
	t.Helper()
	stubScribeTerminal(t)
	standInTerminal(t, `printf '$ go test ./...\nok  webshop/cart      0.412s\nok  webshop/checkout  1.204s\nok  webshop/payments  0.873s\n$ '; exec cat`)
	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/scribe", map[string]any{
		"name": "steward", "scope": map[string]any{"kind": "steward"}, "brief": "Help the operator.",
	})))
	if rec.Code != http.StatusOK {
		t.Fatalf("summon the Steward: %d %s", rec.Code, rec.Body.String())
	}
	conv := decodeScribeResp(t, rec).ConvID
	// The summon names it steward-<random>; a fixed title keeps the images stable.
	f.HaveConvWithTitle(conv, title)
	return conv
}

func seedDocSteward(t *testing.T, f *testharness.Flow) {
	t.Helper()
	conv := summonDocSteward(t, f, "steward")
	if _, err := db.InsertHumanMessageWithAttachments(&db.HumanMessage{
		FromConv: conv, FromTitle: "steward", GroupName: "steward",
		Subject:     "Where should the health check live?",
		Body:        "The worker can add it to the existing admin server or start a small new one. The admin server is less code, but it is only reachable from inside the network.",
		Options:     []string{"Admin server", "New server", "Ask the team"},
		Recommended: 1,
		CreatedAt:   time.Now().Add(-2 * time.Minute),
	}, nil); err != nil {
		t.Fatalf("decision: %v", err)
	}
}

// seedDocLimit has the fleet run into a monthly limit: two steps fired before, and the last one, which
// stops everybody, fires for real.
func seedDocLimit(t *testing.T, f *testharness.Flow) {
	t.Helper()
	// lead is woken in the browser, so its folder has to exist.
	folder := filepath.Join(f.World.HomeDir, "git/webshop")
	haveLearnRepo(t, folder)
	lead, err := db.LoadSession("lbl-lead")
	if err != nil || lead == nil {
		t.Fatalf("lead's session: %v", err)
	}
	lead.Cwd = folder
	if err := db.SaveSession(lead); err != nil {
		t.Fatalf("lead's folder: %v", err)
	}
	notify := func(at float64) usagerules.Step {
		return usagerules.Step{At: at, Action: usagerules.ActionNotify, Notify: []usagerules.Target{usagerules.TargetOperator}}
	}
	limit := &db.UsageLimit{Scope: db.UsageScopeGlobal, Enabled: true, Rule: usagerules.Rule{
		Name: "Monthly spend", Metric: usagerules.MetricTotalUSD, Period: usagerules.PeriodMonth, Budget: 65,
		Steps: []usagerules.Step{notify(50), {At: 100, Action: usagerules.ActionWrapUp}, {At: 100, Action: usagerules.ActionBlockSpawn}, {At: 120, Action: usagerules.ActionHardStop}},
	}}
	if err := db.CreateUsageLimit(limit); err != nil {
		t.Fatalf("limit: %v", err)
	}
	now := time.Now()
	for _, before := range []struct {
		step  usagerules.Step
		ago   time.Duration
		value float64
		says  string
	}{
		{limit.Rule.Steps[0], 96 * time.Hour, 33.10, "All agents reached 51% of \"Monthly spend\""},
		{limit.Rule.Steps[1], 25 * time.Hour, 65.40, "All agents asks its agents to wrap up at 101% of \"Monthly spend\""},
		{limit.Rule.Steps[2], 25 * time.Hour, 65.40, "All agents blocks new spawns at 101% of \"Monthly spend\""},
	} {
		at := now.Add(-before.ago)
		if _, err := db.InsertUsageRuleFiring(db.UsageRuleFiring{
			RuleKey: "limit:" + itoa(int(limit.ID)), Subject: "global",
			PeriodKey: usagerules.PeriodKey(usagerules.PeriodMonth, now, time.Time{}) + "|b=65", StepKey: before.step.Key(),
			Action: string(before.step.Action), RuleName: limit.Rule.Name, Value: before.value, Budget: 65, FiredAt: at,
		}, &db.HumanMessage{FromTitle: "Usage limits", Subject: before.says, CreatedAt: at,
			Body: fmt.Sprintf("All agents cost this month: $%.2f of $65.00 (%.0f%%), rule %q from the global limit. Amounts are estimates from the cost ledger.", before.value, before.value/0.65, limit.Rule.Name)}); err != nil {
			t.Fatalf("firing: %v", err)
		}
	}
	agentd.PollUsageRulesForTest(now)
}

// seedDocBudget gives each agent of the webshop 5 dollars a day, which lead has just used up.
func seedDocBudget(t *testing.T) {
	t.Helper()
	profile := &db.UsageProfile{Name: "everyday", Rules: []usagerules.Rule{{
		Name: "Daily budget", Metric: usagerules.MetricTotalUSD, Period: usagerules.PeriodDay, Budget: 5,
		Steps: []usagerules.Step{
			{At: 80, Action: usagerules.ActionNotify, Notify: []usagerules.Target{usagerules.TargetAgent, usagerules.TargetOperator}},
			{At: 100, Action: usagerules.ActionWrapUp},
		},
	}}}
	if err := db.CreateUsageProfile(profile); err != nil {
		t.Fatalf("usage profile: %v", err)
	}
	group, err := db.GetAgentGroupByName("webshop")
	if err != nil || group == nil {
		t.Fatalf("webshop: %v", err)
	}
	if err := db.SetUsageProfileAssignments(db.UsageScopeGroup, db.UsageGroupScopeID(group.ID), []int64{profile.ID}, ""); err != nil {
		t.Fatalf("webshop's budget: %v", err)
	}
	agentd.PollUsageRulesForTest(time.Now())
}

// seedDocCostHistory backfills two weeks of spend, so the month chart has a
// shape. Daily rows carry a cumulative cost per session: each earlier day holds
// a growing share of the agent's total, and today's row is the seeded total.
func seedDocCostHistory(t *testing.T, agents []docAgent) {
	t.Helper()
	d, err := db.Open()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		for back := 14; back > 0; back-- {
			day := time.Now().AddDate(0, 0, -back)
			share := float64(15-back) / 15 * float64(15-back) / 15
			if _, err := d.Exec(`INSERT INTO session_cost_daily
				(session_id, day, conv_id, virtual_cost_usd, updated_at, model, agent_id, harness)
				SELECT session_id, ?, conv_id, ?, ?, model, agent_id, harness
				FROM session_cost_daily WHERE session_id = ? AND day = ?`,
				day.Format("2006-01-02"), a.cost*share, day.UnixNano(), "lbl-"+a.title, time.Now().Format("2006-01-02")); err != nil {
				t.Fatalf("cost history %s: %v", a.title, err)
			}
		}
	}
}

// seedDocMail fills the Messages tab with a short exchange in the group and one
// notification to the operator.
func seedDocMail(t *testing.T, f *testharness.Flow, groupID int64, agents []docAgent) {
	t.Helper()
	lead, ui, search := agents[0].conv, agents[1].conv, agents[2].conv
	base := time.Now().Add(-47 * time.Minute)
	for i, m := range []db.AgentMessage{
		{GroupID: groupID, FromConv: lead, ToConv: ui, Subject: "Checkout redesign: scope for today",
			Body: "Please finish the address step and open a PR. Keep the payment step unchanged; payments-fix is working there."},
		{GroupID: groupID, FromConv: lead, ToConv: search, Subject: "Reranker experiment",
			Body: "Try click signals on top of the v2 index. A draft PR is fine while the numbers are still moving."},
		{GroupID: groupID, FromConv: ui, ToConv: lead, Subject: "Re: Checkout redesign: scope for today",
			Body: "The address step is done and PR #1482 is up. CI is green, 14 of 14 checks.\n\nThe review should take about ten minutes. It adds one new component and changes no payment code."},
		{GroupID: groupID, FromConv: search, ToConv: lead, Subject: "Re: Reranker experiment",
			Body: "Draft PR #1491 is up. Click signals lift the top-three hit rate by four points on the sample queries."},
	} {
		m.CreatedAt = base.Add(time.Duration(i) * 9 * time.Minute)
		if _, err := db.InsertAgentMessage(&m); err != nil {
			t.Fatalf("message: %v", err)
		}
	}
	if _, err := db.InsertHumanMessageWithAttachments(&db.HumanMessage{
		FromConv: lead, FromTitle: "lead", GroupName: "webshop",
		Subject:   "Ready for your review: PR #1482",
		Body:      "The checkout redesign is green and reviewed. Merge it when you have a minute.",
		CreatedAt: time.Now().Add(-6 * time.Minute),
	}, nil); err != nil {
		t.Fatalf("notification: %v", err)
	}
}

// seedDocAudit writes the rows the audit trail shows, led by a refused spawn.
func seedDocAudit(t *testing.T, agents []docAgent) {
	t.Helper()
	for _, e := range []db.AuditLogEntry{
		{At: time.Now().Add(-38 * time.Minute), ActorKind: db.AuditActorHuman, Verb: "spawn", TargetLabel: "cold-reviewer", GroupName: "webshop",
			Detail: "profile=sol-opencode", Method: "POST", Path: "/api/agents/spawn", Status: 200, Source: db.AuditSourceDashboard},
		{At: time.Now().Add(-21 * time.Minute), ActorKind: db.AuditActorAgent, ActorConv: agents[0].conv, ActorLabel: "lead", Verb: "message", TargetLabel: "checkout-ui", GroupName: "webshop",
			Detail: "Checkout redesign: scope for today", Method: "POST", Path: "/v1/agent/messages", Status: 200},
		{At: time.Now().Add(-9 * time.Minute), ActorKind: db.AuditActorAgent, ActorConv: agents[5].conv, ActorLabel: "cold-reviewer", Verb: "spawn", GroupName: "webshop",
			Detail: "denied: agent.spawn not granted", Method: "POST", Path: "/v1/agent/spawn", Status: 403},
	} {
		if _, err := db.InsertAuditLog(e); err != nil {
			t.Fatalf("audit: %v", err)
		}
	}
}

// seedDocSandboxProfile adds a profile whose network section reads like a real
// egress policy. Destinations use the documentation address ranges.
func seedDocSandboxProfile(t *testing.T) {
	t.Helper()
	if _, err := db.CreateSandboxProfile(&db.SandboxProfile{
		Name: "no-telemetry",
		Network: &sandboxpolicy.NetworkRules{Baseline: sandboxpolicy.NetworkBaselineAllow, Deny: []sandboxpolicy.NetworkAllowEntry{
			{Domain: "telemetry.example", IncludeSubdomains: true, Ports: []int{443}},
			{Domain: "metrics.example", Ports: []int{443}},
			{Host: "crash-reports.example.net", Ports: []int{443}},
			{CIDR: "192.0.2.0/28", Ports: []int{443}},
			{CIDR: "203.0.113.0/28"},
			{Loopback: true, Ports: []int{5432}},
		}},
	}); err != nil {
		t.Fatalf("sandbox profile: %v", err)
	}
}

func seedDocTemplate(t *testing.T) {
	t.Helper()
	if _, err := db.CreateGroupTemplate(&db.GroupTemplate{
		Name: "feature-squad", Descr: "A lead with two developers and a cold reviewer", PerAgentWorktrees: true,
		Agents: []db.GroupTemplateAgent{
			{Ordinal: 0, Name: "lead", Role: "lead", Descr: "Plans and merges", IsOwner: true},
			{Ordinal: 1, Name: "dev-1", Role: "dev", Descr: "Implements"},
			{Ordinal: 2, Name: "dev-2", Role: "dev", Descr: "Implements"},
			{Ordinal: 3, Name: "reviewer", Role: "reviewer", Descr: "Reviews diffs cold"},
		},
	}); err != nil {
		t.Fatalf("group template: %v", err)
	}
}

func docProcessStore(t *testing.T, f *testharness.Flow) *store.FS {
	t.Helper()
	root := filepath.Join(f.World.HomeDir, ".tclaude", "processes")
	t.Cleanup(processes.SetProcessStoreRootForTest(root))
	fs, err := store.NewFS(root)
	if err != nil {
		t.Fatalf("process store: %v", err)
	}
	return fs
}

// seedDocWorkflow gives the dashboard a named reviewer to turn into a role
// and a local QA agent to map it to during the import review.
func seedDocWorkflow(t *testing.T, f *testharness.Flow) {
	t.Helper()
	f.HaveMemberWithRole("webshop", orgAgentConv(6), "qa") // summer-sale-tester
	fs := docProcessStore(t, f)
	if _, err := fs.PutTemplate(t.Context(), &model.Template{
		APIVersion: model.APIVersion, Kind: model.Kind,
		ID: "ship-feature", Name: "Ship feature",
		Description: "Ask for a review before shipping.",
		Start:       "start",
		Nodes: map[string]model.Node{
			"start": {Type: model.NodeTypeStart, Next: model.Next{"next": "review"}},
			"review": {
				Type: model.NodeTypeTask, Name: "Review the change",
				Performer: &model.Performer{Kind: model.PerformerAgent, Assignee: "cleo", Prompt: "Review the checkout change. List any blockers."},
				Next:      model.Next{"next": "done"},
			},
			"done": {Type: model.NodeTypeEnd, Result: "success"},
		},
	}); err != nil {
		t.Fatalf("workflow template: %v", err)
	}
}

// seedDocProcess stores a template with a decision fanning out to two tasks that
// join before the end.
func seedDocProcess(t *testing.T, f *testharness.Flow) {
	t.Helper()
	fs := docProcessStore(t, f)
	check := &model.Performer{Kind: model.PerformerProgram, Profile: "safe", Run: "true"}
	if _, err := fs.PutTemplate(t.Context(), &model.Template{
		APIVersion: model.APIVersion, Kind: model.Kind,
		ID: "release-train", Name: "Release train",
		Description: "Check a release candidate, then ship it or fix the findings.",
		Start:       "start",
		Nodes: map[string]model.Node{
			"start": {Type: model.NodeTypeStart, Next: model.Next{"next": "checks-pass"}},
			"checks-pass": {
				Type:      model.NodeTypeDecision,
				Name:      "Checks pass?",
				Performer: &model.Performer{Kind: model.PerformerHuman, Ask: "Do the release checks pass?"},
				Next:      model.Next{"yes": "ship-change", "no": "fix-findings"},
			},
			"ship-change":    {Type: model.NodeTypeTask, Name: "Ship change", Performer: check, Next: model.Next{"next": "record-outcome"}},
			"fix-findings":   {Type: model.NodeTypeTask, Name: "Fix findings", Performer: check, Next: model.Next{"next": "record-outcome"}},
			"record-outcome": {Type: model.NodeTypeTask, Name: "Record outcome", Performer: check, Next: model.Next{"next": "end"}},
			"end":            {Type: model.NodeTypeEnd, Result: "success"},
		},
	}); err != nil {
		t.Fatalf("process template: %v", err)
	}
}

func seedDocAgent(t *testing.T, f *testharness.Flow, groupID int64, group string, a docAgent) {
	t.Helper()
	label := "lbl-" + a.title
	tmux := "tmux-" + a.title
	launch := docHome + "/git/webshop"
	if a.project != "" {
		launch = docHome + "/git/" + a.project
	}
	if a.startBranch != "main" {
		launch = docHome + "/git/webshop-" + a.startBranch
	}
	launch = cmp.Or(a.dir, launch)
	f.HaveAliveSessionOnBranch(a.conv, label, tmux, launch, a.startBranch)
	// The title goes into the transcript too, as a /rename would put it: a
	// freshness read that rescans the .jsonl (the Retire dialog's worktree
	// probe does) would otherwise put back the sim's "session <conv>" summary,
	// and the sandbox's agents would lose their names partway through a run.
	if cc := f.World.CCs.GetByLabel(label); cc != nil {
		if err := cc.WriteCustomTitle(a.title); err != nil {
			t.Fatalf("transcript title %s: %v", a.title, err)
		}
	}
	// Title the conversation without clobbering the branch the .jsonl scan
	// just indexed (HaveConvWithTitle upserts a bare row).
	conv := agentwire.FreshConvRowResolved(a.conv)
	if conv == nil {
		t.Fatalf("conv_index scan for %s", a.title)
	}
	conv.CustomTitle = a.title
	if err := db.UpsertConvIndex(conv); err != nil {
		t.Fatalf("title %s: %v", a.title, err)
	}
	f.HaveMemberWithRole(group, a.conv, a.role)
	if a.nowBranch != "" {
		wt := docHome + "/git/webshop-" + a.nowBranch
		if err := db.UpsertAgentWorkdir(a.conv, wt+"/src", wt, a.nowBranch); err != nil {
			t.Fatalf("workdir %s: %v", a.title, err)
		}
	}

	row, err := db.LoadSession(label)
	if err != nil || row == nil {
		t.Fatalf("load session %s: %v", a.title, err)
	}
	row.Harness = a.harness
	if a.status != "" {
		row.Status = a.status
		row.StatusDetail = a.detail
	}
	row.CreatedAt = time.Now().Add(-a.age)
	row.LastHook = time.Now().Add(-a.last)
	if err := db.SaveSession(row); err != nil {
		t.Fatalf("save session %s: %v", a.title, err)
	}
	if !a.online {
		f.MarkOffline(tmux)
	}
	if err := db.UpdateSessionModel(label, a.model); err != nil {
		t.Fatalf("model %s: %v", a.title, err)
	}
	if a.effort != "" {
		if err := db.UpdateSessionEffort(label, a.effort); err != nil {
			t.Fatalf("effort %s: %v", a.title, err)
		}
	}
	if err := db.UpdateSessionVirtualCost(label, a.cost); err != nil {
		t.Fatalf("cost %s: %v", a.title, err)
	}
	if a.descr != "" {
		if _, err := db.UpdateAgentGroupMember(groupID, a.conv, nil, &a.descr); err != nil {
			t.Fatalf("descr %s: %v", a.title, err)
		}
	}
	if a.owner {
		if err := db.AddAgentGroupOwner(groupID, a.conv, "docshots"); err != nil {
			t.Fatalf("owner %s: %v", a.title, err)
		}
	}
	agentID, err := db.AgentIDForConv(a.conv)
	if err != nil || agentID == "" {
		t.Fatalf("no actor for %s: %v", a.title, err)
	}
	if len(a.tags) > 0 {
		if err := db.ReplaceAgentTags(agentID, a.tags); err != nil {
			t.Fatalf("tags %s: %v", a.title, err)
		}
	}
	if a.taskURL != "" {
		if _, err := db.SetAgentTaskRef(agentID, a.taskURL, a.taskLabel); err != nil {
			t.Fatalf("task %s: %v", a.title, err)
		}
	}
	// Age reads the actor's birth time; backdate it so the column varies.
	d, err := db.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE agents SET created_at = ? WHERE agent_id = ?`,
		time.Now().Add(-a.age).UnixNano(), agentID); err != nil {
		t.Fatalf("age %s: %v", a.title, err)
	}
}

// seedDocUsage fills the header's subscription quota bars for Claude and Codex.
func seedDocUsage(t *testing.T) {
	t.Helper()
	now := time.Now()
	blob, err := json.Marshal(usageapi.CachedUsage{
		FiveHour:      &usageapi.CachedBucket{Pct: 62, ResetsAt: now.Add(2*time.Hour + 41*time.Minute)},
		SevenDay:      &usageapi.CachedBucket{Pct: 46, ResetsAt: now.Add(3*24*time.Hour + 5*time.Hour)},
		FetchedAt:     now,
		LastAttemptAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveUsageCache(blob, now, now); err != nil {
		t.Fatalf("usage cache: %v", err)
	}
	cx, err := json.Marshal(harness.CodexUsage{
		FiveHour: &harness.CodexRateLimitWindow{UsedPercent: 12, ResetsAt: now.Add(4*time.Hour + 10*time.Minute)},
		Weekly:   &harness.CodexRateLimitWindow{UsedPercent: 27, ResetsAt: now.Add(5*24*time.Hour + 2*time.Hour)},
		Observed: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveCodexUsageCacheIfNewer(cx, now, "docshots"); err != nil {
		t.Fatalf("codex usage cache: %v", err)
	}
}

// seedDocProfiles fills the palette dock with one spawn profile per harness.
func seedDocProfiles(t *testing.T) {
	t.Helper()
	for _, p := range []db.SpawnProfile{
		{Name: "opus-high", Descr: "Claude Code lead", Model: "claude-opus-5-5", Effort: "high", AutoCompactWindow: "450000"},
		{Name: "sonnet-dev", Descr: "Claude Code implementer", Model: "claude-sonnet-5-5", Effort: "medium"},
		{Name: "sol-codex", Descr: "Codex implementer", Harness: "codex", Model: "gpt-6.1-sol", Effort: "high", Sandbox: "tclaude-agent"},
		{Name: "gemini-pro", Descr: "Gemini CLI (beta)", Harness: "gemini", Model: "pro"},
		{Name: "luna-copilot", Descr: "Copilot CLI", Harness: "copilot", Model: "gpt-6-luna", Effort: "xhigh"},
		{Name: "sol-opencode", Descr: "OpenCode reviewer", Harness: "opencode", Model: "openai/gpt-5.6-sol", Effort: "medium"},
	} {
		if _, err := db.CreateSpawnProfile(&p); err != nil {
			t.Fatalf("profile %s: %v", p.Name, err)
		}
	}
	for _, r := range []db.Role{
		{Name: "lead", Descr: "Coordinates the group", Brief: "You lead the group."},
		{Name: "dev", Descr: "Implements features", Brief: "You implement features."},
		{Name: "reviewer", Descr: "Cold-reviews diffs", Brief: "You review diffs cold."},
	} {
		if _, err := db.CreateRole(&r); err != nil && !errors.Is(err, db.ErrRoleNameTaken) {
			t.Fatalf("role %s: %v", r.Name, err)
		}
	}
}

// docChecks builds a gh statusCheckRollup with passed successes and pending
// in-progress runs, plus one run with the optional extra conclusion.
func docChecks(passed, pending int, extra ...string) string {
	var runs []map[string]string
	for i := range passed {
		runs = append(runs, map[string]string{"__typename": "CheckRun", "name": "check-" + itoa(i), "status": "COMPLETED", "conclusion": "SUCCESS"})
	}
	for i := range pending {
		runs = append(runs, map[string]string{"__typename": "CheckRun", "name": "pending-" + itoa(i), "status": "IN_PROGRESS"})
	}
	for _, c := range extra {
		if c == "fail" {
			runs = append(runs, map[string]string{"__typename": "CheckRun", "name": "e2e", "status": "COMPLETED", "conclusion": "FAILURE"})
		}
	}
	b, _ := json.Marshal(runs)
	return string(b)
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func seedDocUsageHistory(t *testing.T) {
	t.Helper()
	now := time.Now().UTC()
	fiveHourReset, sevenDayReset := now.Add(2*time.Hour+41*time.Minute), now.Add(3*24*time.Hour+5*time.Hour)
	codexReset := now.Add(5*24*time.Hour + 2*time.Hour)
	// Claude's five-hour window burns fast enough to run dry before it resets;
	// the other two stay on course, so the forecast has something to contrast.
	const samples = 8
	for i := range samples {
		observedAt := now.Add(-time.Duration(samples-1-i) * 20 * time.Minute)
		f := float64(i)
		if _, err := db.SaveSubscriptionUsageSample(db.SubscriptionUsageSample{
			Provider: db.SubscriptionProviderAnthropic, ObservedAt: observedAt, Source: "docshots",
			Windows: []db.SubscriptionUsageWindow{
				{Name: "five_hour", Duration: 5 * time.Hour, UsedPercent: 20 + 6*f, ResetsAt: fiveHourReset},
				{Name: "seven_day", Duration: 7 * 24 * time.Hour, UsedPercent: 44 + 0.1*f, ResetsAt: sevenDayReset},
			},
		}); err != nil {
			t.Fatalf("seed Claude usage history: %v", err)
		}
		if _, err := db.SaveSubscriptionUsageSample(db.SubscriptionUsageSample{
			Provider: db.SubscriptionProviderOpenAI, ObservedAt: observedAt, Source: "docshots",
			Windows: []db.SubscriptionUsageWindow{
				{Name: "seven_day", Duration: 7 * 24 * time.Hour, UsedPercent: 25 + 0.1*f, ResetsAt: codexReset},
			},
		}); err != nil {
			t.Fatalf("seed Codex usage history: %v", err)
		}
	}
}

// seedDocFleetMap seeds two fleet columns drawn by the Steward. The reader can
// propose a move without changing an agent's actual membership.
func seedDocFleetMap(t *testing.T, f *testharness.Flow) {
	t.Helper()
	s := &sandboxSeeder{t: t, f: f, dash: agentd.BuildDashboardHandlerForTest()}
	s.dashAPI(http.MethodPost, "/api/drawing-boards", map[string]string{"id": "staffing", "title": "Staffing", "group": "webshop"}, nil)
	var elements []any
	for i, card := range []struct {
		group, name string
		member      int
	}{
		{"webshop", "ben", 2}, {"search", "eli", 5},
	} {
		id, err := db.AgentIDForConv(orgAgentConv(card.member))
		if err != nil || id == "" {
			t.Fatalf("fleet map: no agent ID for %s: %v", card.name, err)
		}
		x := float64(i * 294)
		col := "fg-" + card.group
		box := sbShape(col, "rectangle", x, 50, 254, 265, "")
		box["strokeStyle"], box["strokeColor"] = "dashed", "#868e96"
		agent := "fa-" + id + "-" + card.group
		tile := sbShape(agent, "rectangle", x+12, 62, 230, 86, "")
		tile["backgroundColor"], tile["fillStyle"] = "#b2f2bb", "solid"
		elements = append(elements, box, sbShape(col+"-label", "text", x, 6, 180, 28, card.group), tile,
			sbShape(agent+"-label", "text", x+24, 72, 178, 54, card.name+"\nworking"))
	}
	s.dashAPI(http.MethodPatch, "/api/drawing-boards/staffing", map[string]any{"elements": elements}, nil)
}

func orgAgentConv(n int) string { return "0a900000-0000-4000-8000-0000000000" + itoa(10+n) }

// seedOrgRoute has ben publish a preview of the shop in webshop, through the real
// broker, so that a shot can open it on the host.
func seedOrgRoute(t *testing.T) {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	if cfg.Features == nil {
		cfg.Features = &config.FeaturesConfig{}
	}
	cfg.Features.GroupsRouteMap = true
	require.NoError(t, config.Save(cfg))

	group, err := db.GetAgentGroupByName("webshop")
	require.NoError(t, err)
	require.NoError(t, db.ReplaceAgentGroupPermissions(group.ID, []string{agentd.PermRoutesPublish}, "docs"))
	group, err = db.GetAgentGroupByID(group.ID) // the change gave it a new route generation
	require.NoError(t, err)
	ben, _, err := db.EnsureAgentForConv(orgBen, "ben")
	require.NoError(t, err)
	shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "webshop preview") }))
	t.Cleanup(shop.Close)
	const launch = "docs-launch"
	route, err := db.CreateAgentRoute(group.ID, ben, orgBen, launch, group.RouteGeneration, "preview", "tcp", "tcp://"+shop.Listener.Addr().String())
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	ours, theirs := net.Pipe()
	var publisher sync.WaitGroup
	t.Cleanup(func() { // before the database goes: an open host endpoint keeps asking it
		agentd.CloseHostRoutesOfForTest(route.ID)
		cancel()
		_ = ours.Close()
		_ = theirs.Close()
		publisher.Wait()
	})
	ready := make(chan error, 1)
	publisher.Go(func() {
		_ = agentd.GroupRouteBroker().AttachPublisherReady(ctx, routebroker.PublisherAuth{
			RouteID: route.ID, AgentID: ben, ConvID: orgBen, LaunchGeneration: launch, GroupGeneration: group.RouteGeneration,
		}, theirs, func(err error) { ready <- err })
	})
	select {
	case err := <-ready:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the broker did not take ben's route")
	}
	publisher.Go(func() { _ = routeadapter.RunPublisher(ctx, ours, route.Target) })
}

// seedDocOrg builds the largest moment of the story in
// docs/changing-organization.md: a webshop with two subgroups, one of them a task
// force, and a second project that shares the reviewer.
func seedDocOrg(t *testing.T, f *testharness.Flow) {
	t.Helper()
	// The header's node chip defaults to the real user@host; pin a fake one.
	if err := config.Save(&config.Config{Federation: &config.FederationConfig{Name: "dev@box"}}); err != nil {
		t.Fatalf("node name: %v", err)
	}
	const day = 24 * time.Hour
	agent := func(n int, title, role, descr, status, branch string, age time.Duration) docAgent {
		a := docAgent{
			conv: orgAgentConv(n), title: title, role: role, descr: descr,
			harness: "claude", model: "Opus 5.6", status: status, online: true, startBranch: "main", nowBranch: branch,
			owner: role == "lead", age: age, last: time.Duration(n+2) * time.Second,
		}
		if status == "working" {
			a.detail = "Edit"
		}
		return a
	}
	cleo := agent(3, "cleo", "reviewer", "Reads each change before it goes in", "idle", "", 5*day)
	cleo.harness, cleo.model = "codex", "gpt-5.5"
	appLead := agent(8, "mobile-app-ada", "lead", "Leads the app", "idle", "", day)
	appDev := agent(9, "mobile-app-ben", "developer", "The first screens", "working", "", day)
	appLead.project, appDev.project = "mobile-app", "mobile-app"
	for _, tm := range []struct {
		name, parent, project string
		agents                []docAgent
	}{
		{"webshop", "", "webshop", []docAgent{
			agent(1, "ada", "lead", "Leads the webshop", "working", "", 9*day),
			agent(2, "ben", "developer", "Checkout in fewer steps", "working", "checkout-steps", 6*day),
			cleo,
		}},
		{"search", "webshop", "webshop", []docAgent{
			agent(4, "dora", "lead", "Search: typos, ranking, speed", "working", "search-typos", 3*day),
			agent(5, "eli", "developer", "Measures how fast search is", "working", "", 4*day),
		}},
		{"summer-sale", "webshop", "webshop", []docAgent{
			agent(6, "summer-sale-tester", "tester", "Load test for the sale", "working", "sale-load-test", 5*time.Hour),
			agent(7, "summer-sale-dev", "developer", "Prices and banners for the sale", "working", "", 5*time.Hour),
		}},
		{"mobile-app", "", "mobile-app", []docAgent{appLead, appDev}},
	} {
		g := f.HaveGroup(tm.name)
		if _, err := db.SetAgentGroupDefaultCwd(tm.name, docHome+"/git/"+tm.project); err != nil {
			t.Fatalf("group cwd %s: %v", tm.name, err)
		}
		if tm.parent != "" {
			if _, err := db.SetAgentGroupParent(g.ID, tm.parent); err != nil {
				t.Fatalf("nest %s: %v", tm.name, err)
			}
		}
		for _, a := range tm.agents {
			seedDocAgent(t, f, g.ID, tm.name, a)
		}
	}
	f.HaveMemberWithRole("mobile-app", cleo.conv, "reviewer")
}

// seedStory is the webshop of "Your organization changes" as each of its sections finds it. Agents
// can start in its folder.
func seedStory(t *testing.T, f *testharness.Flow, fixture string) {
	t.Helper()
	nameLearnNode(t)
	project := filepath.Join(f.World.HomeDir, "git/webshop")
	haveLearnRepo(t, project)
	standInTerminal(t, adaTerminal)
	if fixture == "story-new" { // nobody is there yet
		return
	}
	g := f.HaveGroup("webshop")
	if _, err := db.SetAgentGroupDefaultCwd("webshop", project); err != nil {
		t.Fatalf("group cwd: %v", err)
	}
	agent := func(n int, title, role, status string, age time.Duration) docAgent {
		dir := project + "-" + title
		if out, err := exec.Command("git", "-C", project, "worktree", "add", "-q", "-b", title, dir).CombinedOutput(); err != nil {
			t.Fatalf("worktree of %s: %v\n%s", title, err, out)
		}
		return docAgent{
			conv: "0a900000-0000-4000-8000-0000000000" + itoa(10+n), title: title, role: role, dir: dir,
			harness: "claude", model: "Opus 5.6", status: status, online: true, startBranch: title,
			age: age, last: time.Duration(n) * time.Minute,
		}
	}
	const day = 24 * time.Hour
	if fixture == "story-team" {
		seedDocAgent(t, f, g.ID, "webshop", agent(1, "ada", "", "idle", day))
		return
	}
	ada := agent(1, "ada", "lead", "idle", 9*day)
	ada.owner = true
	ben := agent(2, "ben", "developer", "idle", 5*day)
	cleo := agent(3, "cleo", "reviewer", "idle", 5*day)
	cleo.harness, cleo.model = "codex", "gpt-5.5"
	for _, a := range []docAgent{ada, ben, cleo} {
		seedDocAgent(t, f, g.ID, "webshop", a)
	}
	eli := agent(5, "eli", "developer", "idle", 2*day)
	if fixture == "story-clone" {
		return
	}
	if fixture == "story-split" {
		seedDocAgent(t, f, g.ID, "webshop", eli)
		return
	}
	search := f.HaveGroup("search")
	if _, err := db.SetAgentGroupParent(search.ID, "webshop"); err != nil {
		t.Fatal(err)
	}
	dora := agent(4, "dora", "lead", "idle", 2*day)
	dora.owner = true
	seedDocAgent(t, f, search.ID, "search", dora)
	if fixture != "story-back" {
		seedDocAgent(t, f, search.ID, "search", eli)
	}
	if fixture == "story-sale" {
		if _, err := db.CreateGroupTemplate(&db.GroupTemplate{Name: "sale-team", PerAgentWorktrees: true, Agents: []db.GroupTemplateAgent{
			{Ordinal: 0, Name: "tester", Role: "tester"}, {Ordinal: 1, Name: "dev", Role: "developer"},
		}}); err != nil {
			t.Fatal(err)
		}
		return
	}
	haveLearnRepo(t, filepath.Join(f.World.HomeDir, "git/mobile-app"))
	if fixture != "story-back" {
		sale := f.HaveGroup("summer-sale")
		if _, err := db.SetAgentGroupParent(sale.ID, "webshop"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.SetAgentGroupDeployMeta("summer-sale", "Get the shop ready for the summer sale", "", "sale-team"); err != nil {
			t.Fatal(err)
		}
		seedDocAgent(t, f, sale.ID, "summer-sale", agent(6, "summer-sale-tester", "tester", "idle", day))
		seedDocAgent(t, f, sale.ID, "summer-sale", agent(7, "summer-sale-dev", "developer", "idle", day))
	}
	if fixture == "story-app" {
		return
	}
	app := f.HaveGroup("mobile-app")
	if _, err := db.SetAgentGroupDefaultCwd("mobile-app", docHome+"/git/mobile-app"); err != nil {
		t.Fatal(err)
	}
	for i, role := range []string{"lead", "developer"} {
		a := agent(8+i, []string{"mobile-app-ada", "mobile-app-ben"}[i], role, "idle", day)
		a.owner, a.online = i == 0, fixture != "story-back"
		seedDocAgent(t, f, app.ID, "mobile-app", a)
	}
	f.HaveMemberWithRole("mobile-app", cleo.conv, "reviewer")
	if fixture == "story-back" {
		f.MarkOffline("tmux-ben")
		f.HaveRetiredAgent(ben.conv)
	}
}

// seedLearnTeam builds the team of "Start: one agent, then a team": a group
// "hello" with its startup context, alice leading workers bob and carol, their
// mail and pull requests, and one plain
// session that is not in any group.
func seedLearnTeam(t *testing.T, f *testharness.Flow) {
	t.Helper()
	nameLearnNode(t)
	g := f.HaveGroup("hello")
	if _, err := db.SetAgentGroupDefaultCwd("hello", learnProject); err != nil {
		t.Fatalf("group cwd: %v", err)
	}
	if _, err := db.SetAgentGroupDefaultContext("hello", learnGroupContext); err != nil {
		t.Fatalf("group context: %v", err)
	}
	// alice leads (she owns the group); bob and carol are the workers she
	// spawned, each on a worktree branch with an open pull request.
	const alice = learnAlice
	const bob = "1ea40000-0000-4000-8000-000000000b0b"
	const carol = "1ea40000-0000-4000-8000-0000000ca201"
	for _, a := range []learnAgent{
		{conv: alice, title: "alice", model: "Sonnet 5.5", status: "working", detail: "Read", age: 26 * time.Minute, last: 2 * time.Second},
		{conv: bob, title: "bob", model: "Sonnet 5.5", status: "idle", branch: "readme-typos", age: 9 * time.Minute, last: 40 * time.Second},
		{conv: carol, title: "carol", model: "Sonnet 5.5", status: "working", detail: "Bash", branch: "more-tests", age: 9 * time.Minute, last: 5 * time.Second},
	} {
		seedLearnSession(t, f, a)
		f.HaveMemberWithRole("hello", a.conv, "")
		backdateAgent(t, a.conv, a.age)
	}
	if err := db.AddAgentGroupOwner(g.ID, alice, "docshots"); err != nil {
		t.Fatalf("owner alice: %v", err)
	}

	base := time.Now().Add(-8 * time.Minute)
	for i, m := range []db.AgentMessage{
		{GroupID: g.ID, FromConv: alice, ToConv: bob, Subject: "Fix the README typos",
			Body: "Hi bob! Please fix the typos in README.md on your branch and open a pull request. Reply with its link when it is up."},
		{GroupID: g.ID, FromConv: alice, ToConv: carol, Subject: "Add tests for the config loader",
			Body: "Hi carol! Please add unit tests for the config loader on your branch and open a pull request. Reply with its link when it is up."},
		{GroupID: g.ID, FromConv: bob, ToConv: alice, Subject: "Re: Fix the README typos",
			Body: "Done: fixed four typos in README.md. The pull request is #12, and CI is green."},
	} {
		m.CreatedAt = base.Add(time.Duration(i) * time.Minute)
		if _, err := db.InsertAgentMessage(&m); err != nil {
			t.Fatalf("message: %v", err)
		}
	}

	// A bare `tclaude -d` while the daemon runs: enrolled, in no group.
	plain := learnAgent{conv: "1ea40000-0000-4000-8000-0000000501a0", title: "20261012-1017-1ea40501", model: "Sonnet 5.5", status: "idle", age: time.Minute, last: 30 * time.Second}
	seedLearnSession(t, f, plain)
	f.HaveEnrolledAgent(plain.conv)

	seedLearnEarlier(t, f)
}

// seedLearnEarlier is what "Keep agents going" brings back: bob after it was retired (another
// conversation than the bob of seedLearnTeam), and a conversation started from the shell that
// never became an agent.
func seedLearnEarlier(t *testing.T, f *testharness.Flow) {
	t.Helper()
	retired := "1ea40000-0000-4000-8000-0000000b0b01"
	seedLearnOfflineConv(t, f, retired, "bob")
	f.HaveEnrolledAgent(retired)
	if _, err := db.RetireAgent(retired, "operator", ""); err != nil {
		t.Fatalf("retire bob: %v", err)
	}
	seedLearnOfflineConv(t, f, "1ea40000-0000-4000-8000-0000000c0a01", "fix the flaky login test")
}

// seedLearnChat has the operator ask alice for two things in the channel of
// hello, and alice come back with two pull requests and a question.
func seedLearnChat(t *testing.T, f *testharness.Flow) {
	t.Helper()
	s := &sandboxSeeder{t: t, f: f, dash: agentd.BuildDashboardHandlerForTest()}
	var asked struct {
		ID string `json:"id"`
	}
	s.api(http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:hello/main", "ask": "alice",
		"body": "@alice The README has typos, and the config loader has no tests. Take on two people, each in a worktree of its own, have each open a pull request, and tell me here when I should look."}, &asked)
	aliceAnswers(s, asked.ID)
	s.api(http.MethodPost, "/v1/chat/read", map[string]any{"everything": true}, nil)
}

// aliceAnswers has alice take on bob and carol in the thread, and come back with a question.
func aliceAnswers(s *sandboxSeeder, thread string) {
	s.t.Helper()
	for _, body := range []map[string]any{
		{"body": "On it. bob fixes the README, and carol writes the tests."},
		{"body": "Both are up:\n\n- **README:** four typos fixed, #12, all checks passed.\n- **Config loader:** tests for each setting, #13, checks are running.\n\nShall I retire bob and carol when these are merged?",
			"ask": "operator", "recommend": 1, "options": []map[string]any{
				{"label": "Yes, retire both"}, {"label": "Keep them, there's more to do"}}},
	} {
		body["thread"] = thread
		s.agentAPI(learnAlice, http.MethodPost, "/v1/chat/posts", body, nil)
	}
}

// seedLearnAlone is the group hello as step 1 of "Start" leaves it: alice alone, no owner yet.
func seedLearnAlone(t *testing.T, f *testharness.Flow, dir string) {
	t.Helper()
	nameLearnNode(t)
	f.HaveGroup("hello")
	if _, err := db.SetAgentGroupDefaultCwd("hello", dir); err != nil {
		t.Fatalf("group cwd: %v", err)
	}
	seedLearnSession(t, f, learnAgent{conv: learnAlice, title: "alice", model: "Sonnet 5.5", status: "idle", dir: dir, age: 12 * time.Minute, last: time.Minute})
	f.HaveMemberWithRole("hello", learnAlice, "")
	backdateAgent(t, learnAlice, 12*time.Minute)
}

// benTerminal is what one sees when one opens ben's terminal, and what ben says to a line
// that is typed there.
// The walk-through walk-step-in in shots.json writes on the line of the first "> ": when that
// moves, move it there too.
const benTerminal = `stty -echo
printf 'ben is on the branch checkout-steps.\r\n\r\n'
printf '* Read  checkout/address_form.go\r\n'
printf '* Read  checkout/address_form_test.go\r\n'
printf '* Edit  checkout/address_form.go   +12 -3\r\n\r\n'
printf 'The phone number is optional now. Next I write a test for it.\r\n\r\n> '
read -r line
printf '%s\r\n\r\n' "$line"
printf 'Good point, I leave the country field as it is.\r\n\r\n'
printf '* Edit  checkout/address_form_test.go   +18 -0\r\n\r\n> '
exec cat >/dev/null`

// adaTerminal is ada's first answer, in "Your organization changes".
const adaTerminal = `stty -echo
printf '> Look at the shop, and tell me what the checkout does.\r\n\r\n'
printf '* Read  checkout/cart.go\r\n'
printf '* Read  checkout/address_form.go\r\n'
printf '* Read  checkout/payment.go\r\n\r\n'
printf 'It takes a customer from the basket to a paid order, in five steps.\r\n'
printf 'The address form is the longest: it has eleven fields.\r\n'
printf 'Payment is a step of its own, and its tests pass.\r\n\r\n> '
exec cat >/dev/null`

// doraMayRun has dora ask in its terminal, and work again once the operator said yes there.
func doraMayRun(t *testing.T, next http.Handler) http.Handler {
	t.Helper()
	allowed := filepath.Join(t.TempDir(), "allowed")
	standInTerminal(t, "allowed='"+allowed+"'\n"+doraTerminal)
	var once sync.Once
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if _, err := os.Stat(allowed); err == nil {
			once.Do(func() {
				row, err := db.LoadSession("lbl-dora")
				if err != nil || row == nil {
					t.Errorf("dora's session: %v", err)
					return
				}
				row.Status, row.StatusDetail = "working", ""
				if err := db.SaveSession(row); err != nil {
					t.Errorf("dora works: %v", err)
				}
			})
		}
		next.ServeHTTP(w, req)
	})
}

// doraTerminal asks before it runs a command, as a harness does, and goes on after the key 1.
const doraTerminal = `stty -echo -icanon
printf '* Edit  search/typos.go   +31 -8\r\n\r\n'
printf 'Words with one wrong letter are found\r\nnow. I run the tests of the search.\r\n\r\n'
printf '\033[36mRun this command?\033[0m\r\n\r\n'
printf '  go test ./search/...\r\n\r\n'
printf '\033[36m> 1. Yes\033[0m\r\n'
printf '  2. Yes, and do not ask again\r\n'
printf '  3. No\r\n'
while [ "$(dd bs=1 count=1 2>/dev/null)" != 1 ]; do [ -t 0 ] || exit; done
: >"$allowed"
printf '\033[2J\033[H* Edit  search/typos.go   +31 -8\r\n\r\n'
printf 'Words with one wrong letter are found\r\nnow. I run the tests of the search.\r\n\r\n'
printf '* Run   go test ./search/...\r\n'
printf '  \033[32mok\033[0m  search  1.8s\r\n\r\n'
printf 'All tests pass. Next I look at words\r\nwith two wrong letters.\r\n\r\n'
exec cat >/dev/null`

// seedOrgChat has two teams of the webshop ask the operator something, as on a morning in
// "Working with your agents".
func seedOrgChat(t *testing.T, f *testharness.Flow) {
	t.Helper()
	standInTerminal(t, benTerminal)
	s := &sandboxSeeder{t: t, f: f, dash: agentd.BuildDashboardHandlerForTest()}
	for _, q := range []struct {
		conv    string
		waiting time.Duration // apart, as the clock is frozen and the list has the oldest first
		post    map[string]any
	}{
		{orgDora, 40 * time.Minute, map[string]any{"channel": "ch:search/main", "ask": "operator", "recommend": 1,
			"body":    "Search finds words with typos now. Shall it go live?",
			"options": []map[string]any{{"label": "Yes, today"}, {"label": "Let me try it first"}}}},
		{orgSale, 10 * time.Minute, map[string]any{"channel": "ch:summer-sale/main", "ask": "operator",
			"body": "On which day does the sale begin?"}},
	} {
		var asked struct {
			ID string `json:"id"`
		}
		s.agentAPI(q.conv, http.MethodPost, "/v1/chat/posts", q.post, &asked)
		backdateThread(t, asked.ID, q.waiting)
	}
	for _, task := range []map[string]any{
		{"title": "Fewer fields in the address form", "to": orgBen, "ref": docRepo + "/pull/212"},
		{"title": "Newsletter for the summer sale", "stage": "next"},
	} {
		s.api(http.MethodPost, "/v1/groups/webshop/taskboard/tasks", task, nil)
	}
	// Every agent has this one by default, but not in a test's empty config.
	if err := db.GrantAgentPermission(orgAda, agentd.PermSelfSchedule, "docshots"); err != nil {
		t.Fatalf("ada's right to schedule: %v", err)
	}
	s.agentAPI(orgAda, http.MethodPost, "/v1/cron", map[string]any{"target": ".", "action_kind": "message", "name": "new-issues", "cron_expr": "0 8 * * 1-5",
		"body": "Look through the new issues, and tell the operator in #webshop which ones matter."}, nil)
}

// seedOrgBoard goes on with webshop's board: cleo has the newsletter and wrote about its draft, one
// task is blocked, and one is done.
func seedOrgBoard(t *testing.T, f *testharness.Flow) {
	t.Helper()
	s := &sandboxSeeder{t: t, f: f}
	var board struct {
		Tasks []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"tasks"`
	}
	s.api(http.MethodGet, "/v1/groups/webshop/taskboard", nil, &board)
	for _, task := range board.Tasks {
		if !strings.HasPrefix(task.Title, "Newsletter") {
			continue
		}
		s.api(http.MethodPost, "/v1/taskboard/tasks/"+task.ID+"/assign", map[string]any{"to": orgCleo}, nil)
		s.agentAPI(orgCleo, http.MethodPost, "/v1/taskboard/tasks/"+task.ID+"/comments", map[string]any{
			"body": "The draft is ready, with three pictures. The second one is a bit dark."}, nil)
	}
	for _, task := range []map[string]any{
		{"title": "Pay by invoice", "to": orgBen, "status": "blocked", "block_reason": "Waits for the bank's test account"},
		{"title": "Prices with tax in the basket", "to": orgAda, "status": "done"},
	} {
		s.api(http.MethodPost, "/v1/groups/webshop/taskboard/tasks", task, nil)
	}
}

// backdateThread has a thread of one post begin that long ago.
func backdateThread(t *testing.T, root string, age time.Duration) {
	t.Helper()
	d, err := db.Open()
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age).UnixNano()
	if _, err := d.Exec(`UPDATE chat_posts SET created_at = ? WHERE id = ?`, at, root); err != nil {
		t.Fatalf("age of %s: %v", root, err)
	}
	if _, err := d.Exec(`UPDATE chat_threads SET updated_at = ? WHERE root_id = ?`, at, root); err != nil {
		t.Fatalf("age of thread %s: %v", root, err)
	}
}

// adaAnswers has ada look into the address form with its team, and ask before anything changes.
func adaAnswers(s *sandboxSeeder, thread string) {
	s.t.Helper()
	for _, body := range []map[string]any{
		{"body": "On it. ben looks at where they stop, and cleo checks the numbers."},
		{"body": "**It's the phone number.** Four of ten who leave stop there, as the form demands one.\n\nCustomers would see the change, so: what shall ben do?",
			"ask": "operator", "recommend": 1, "options": []map[string]any{
				{"label": "Make it optional"}, {"label": "Remove the field"}}},
	} {
		body["thread"] = thread
		s.agentAPI(orgAda, http.MethodPost, "/v1/chat/posts", body, nil)
	}
}

// benAnswers has ben say which of its pull requests is open, in the walk-through of the page Chat.
func benAnswers(s *sandboxSeeder, thread string) {
	s.t.Helper()
	s.agentAPI(orgBen, http.MethodPost, "/v1/chat/posts", map[string]any{"thread": thread,
		"body": "One: #212, fewer fields in the address form. All checks passed, and cleo is reviewing it."}, nil)
}

// benIsDone is where benAnswers ends, and once the operator has answered in that thread, ben
// says that it's done.
func benIsDone(t *testing.T, f *testharness.Flow, next http.Handler) http.Handler {
	t.Helper()
	s := &sandboxSeeder{t: t, f: f, dash: next}
	var asked struct {
		ID string `json:"id"`
	}
	s.api(http.MethodPost, "/v1/chat/posts", map[string]any{"channel": "ch:webshop/main", "body": "@ben Which of your pull requests are still open?"}, &asked)
	benAnswers(s, asked.ID)
	return answered(t, f, next, func(s *sandboxSeeder, _ string) {
		s.agentAPI(orgBen, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": asked.ID, "propose": true, "body": "cleo found nothing, and #212 is merged."}, nil)
	})
}

// afterPost calls then with the answer to each POST of the browser to a path that ends in
// suffix, when it went well, before the browser has it: for what a test's agent can't do itself.
func afterPost(next http.Handler, suffix string, then func(answer []byte)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, suffix) {
			next.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		if rec.Code < 300 {
			then(rec.Body.Bytes())
		}
		maps.Copy(w.Header(), rec.Header())
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	})
}

// answered has an agent answer the first post that the browser starts, so that a walk-through
// can go from writing it to reading what came back.
func answered(t *testing.T, f *testharness.Flow, next http.Handler, answer func(s *sandboxSeeder, thread string)) http.Handler {
	s := &sandboxSeeder{t: t, f: f, dash: next}
	var once sync.Once
	return afterPost(next, "/chat/posts", func(body []byte) {
		var asked struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(body, &asked) == nil && asked.ID != "" {
			once.Do(func() { answer(s, asked.ID) })
		}
	})
}

// newAgentsWork has an agent that the browser starts say on which branch it is, as a harness
// does with each turn. And its worktree is as old as the frozen clock says: one that is newer
// than its record counts as another one, which wasn't made for the agent.
func newAgentsWork(t *testing.T, f *testharness.Flow, next http.Handler) http.Handler {
	t.Helper()
	var made struct{ Path, Branch string }
	next = afterPost(next, "/api/worktrees", func(body []byte) {
		if err := json.Unmarshal(body, &made); err != nil {
			t.Errorf("new worktree: %v", err)
			return
		}
		if err := os.Chtimes(filepath.Join(made.Path, ".git"), time.Now(), time.Now()); err != nil {
			t.Errorf("age of the worktree: %v", err)
		}
	})
	return afterPost(next, "/spawn", func(body []byte) {
		var spawned struct {
			Label string `json:"label"`
			Conv  string `json:"conv_id"`
		}
		if err := json.Unmarshal(body, &spawned); err != nil {
			t.Errorf("new agent: %v", err)
			return
		}
		cc := f.World.CCs.GetByLabel(spawned.Label)
		if cc == nil || made.Branch == "" {
			return
		}
		cc.GitBranch = made.Branch
		made.Branch = "" // the next agent may start without a worktree
		if err := cc.WriteUserTurn("working on " + cc.GitBranch); err != nil {
			t.Errorf("first turn: %v", err)
		}
		if conv := agentwire.FreshConvRowResolved(spawned.Conv); conv != nil {
			if err := db.UpsertConvIndex(conv); err != nil {
				t.Errorf("branch of the new agent: %v", err)
			}
		}
	})
}

// aliceGoesOn does for alice what a test's agent can't do itself. It has a context that is nearly
// full, and that is small once the browser has it compacted. A copy of it gets the name that
// tclaude types into its terminal: that doesn't arrive while the pictures are taken.
func aliceGoesOn(t *testing.T, f *testharness.Flow, next http.Handler) http.Handler {
	t.Helper()
	holds := func(tokens int64) {
		const window = 200_000
		if err := db.UpdateContextSnapshot("lbl-alice", float64(tokens)*100/window, tokens, 0, window); err != nil {
			t.Errorf("alice's context: %v", err)
		}
	}
	holds(172_000)
	next = afterPost(next, "/compact", func([]byte) { holds(24_000) })
	return copyIsNamed(t, f, next, "alice-c-1")
}

// copyIsNamed gives an agent's copy the name that tclaude types into its terminal.
func copyIsNamed(t *testing.T, f *testharness.Flow, next http.Handler, name string) http.Handler {
	t.Helper()
	return afterPost(next, "/clone", func(body []byte) {
		var copied struct {
			Label string `json:"label"`
			Conv  string `json:"new_conv"`
		}
		if json.Unmarshal(body, &copied) == nil && copied.Conv != "" {
			nameLearnConv(t, f, copied.Label, copied.Conv, name)
		}
	})
}

// nameLearnConv names a session's conversation, in its transcript too, so that a rescan keeps
// the name (see seedDocAgent).
func nameLearnConv(t *testing.T, f *testharness.Flow, label, id, title string) {
	t.Helper()
	if cc := f.World.CCs.GetByLabel(label); cc != nil {
		if err := cc.WriteCustomTitle(title); err != nil {
			t.Errorf("transcript title %s: %v", title, err)
		}
	}
	conv := agentwire.FreshConvRowResolved(id)
	if conv == nil {
		t.Errorf("conv_index scan for %s", title)
		return
	}
	conv.CustomTitle = title
	if err := db.UpsertConvIndex(conv); err != nil {
		t.Errorf("title %s: %v", title, err)
	}
}

// nameLearnNode is all that a new installation (the fixture "learn-new") needs: the
// header's node chip defaults to the real user@host, so it pins a fake one.
func nameLearnNode(t *testing.T) {
	t.Helper()
	if err := config.Save(&config.Config{Federation: &config.FederationConfig{Name: "dev@box"}}); err != nil {
		t.Fatalf("node name: %v", err)
	}
}

// haveLearnRepo makes the project folder that the reader is told to pick.
func haveLearnRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=dev", "-c", "user.email=dev@example.invalid", "commit", "-q", "--allow-empty", "-m", "my-project"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// learnGroupContext is the hello group's startup context in team-setup.
const learnGroupContext = `This is my-project, a small CLI written in Go.
Work on your own branch and open a pull request when a change is ready.
Run go test ./... before you push.`

// seedLearnOfflineConv writes a conversation transcript with no live session.
func seedLearnOfflineConv(t *testing.T, f *testharness.Flow, conv, title string) {
	t.Helper()
	cc := testharness.NewCCSimWithID(t, f.World.HomeDir, conv, learnProject)
	if err := cc.Start(); err != nil {
		t.Fatalf("transcript %s: %v", title, err)
	}
	row := agentwire.FreshConvRowAt(conv, learnProject)
	if row == nil {
		t.Fatalf("conv_index scan for %s", title)
	}
	row.CustomTitle = title
	if err := db.UpsertConvIndex(row); err != nil {
		t.Fatalf("title %s: %v", title, err)
	}
}

func seedLearnSession(t *testing.T, f *testharness.Flow, a learnAgent) {
	t.Helper()
	label := "lbl-" + a.title
	cwd, branch := cmp.Or(a.dir, learnProject), "main"
	if a.branch != "" {
		cwd, branch = cwd+"-"+a.branch, a.branch
	}
	f.HaveAliveSessionOnBranch(a.conv, label, "tmux-"+a.title, cwd, branch)
	nameLearnConv(t, f, label, a.conv, a.title)
	row, err := db.LoadSession(label)
	if err != nil || row == nil {
		t.Fatalf("load session %s: %v", a.title, err)
	}
	row.Harness = "claude"
	row.ApprovalPolicy = "auto" // the spawn dialog's recommended one
	row.Status = a.status
	row.StatusDetail = a.detail
	row.CreatedAt = time.Now().Add(-a.age)
	row.LastHook = time.Now().Add(-a.last)
	if err := db.SaveSession(row); err != nil {
		t.Fatalf("save session %s: %v", a.title, err)
	}
	if err := db.UpdateSessionModel(label, a.model); err != nil {
		t.Fatalf("model %s: %v", a.title, err)
	}
}

func backdateAgent(t *testing.T, conv string, age time.Duration) {
	t.Helper()
	agentID, err := db.AgentIDForConv(conv)
	if err != nil || agentID == "" {
		t.Fatalf("no actor for %s: %v", conv, err)
	}
	d, err := db.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE agents SET created_at = ? WHERE agent_id = ?`,
		time.Now().Add(-age).UnixNano(), agentID); err != nil {
		t.Fatalf("age %s: %v", conv, err)
	}
}

// seedDocPage has checkout-ui showing its checkout mock as a live page, served
// from memory as a dev server would serve it.
func seedDocPage(t *testing.T) {
	t.Helper()
	agentID, err := db.AgentIDForConv("d0c00000-0000-4000-8000-000000000002")
	if err != nil || agentID == "" {
		t.Fatalf("checkout-ui agent: %v", err)
	}
	site := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, docPageHTML)
	})
	agentd.OpenLivePageForTest(agentID, "checkout", "Checkout redesign", ":5173", "port",
		docHome+"/git/webshop-checkout-redesign", "/checkout", agentd.HandlerTransport{Handler: site})
	t.Cleanup(agentd.CloseAllLivePagesForTest)
}

const docPageHTML = `<!doctype html><html><head><meta charset="utf-8"><title>Checkout</title>
<style>
body{margin:0;font:15px/1.5 "Noto Sans",sans-serif;background:#f6f7f9;color:#1d2433}
header{display:flex;align-items:center;gap:12px;padding:14px 28px;background:#fff;border-bottom:1px solid #e3e6eb}
header b{font-size:18px}header span{color:#6b7385}
main{display:grid;grid-template-columns:1.3fr 1fr;gap:24px;max-width:980px;margin:28px auto;padding:0 28px}
section{background:#fff;border:1px solid #e3e6eb;border-radius:10px;padding:20px 22px}
h2{margin:0 0 14px;font-size:16px}
label{display:block;margin:10px 0 4px;font-size:13px;color:#4a5263}
input{width:100%;box-sizing:border-box;padding:9px 11px;border:1px solid #cfd4dc;border-radius:7px;font:inherit}
.row{display:grid;grid-template-columns:1fr 1fr;gap:12px}
.item{display:flex;justify-content:space-between;padding:8px 0;border-bottom:1px dashed #e3e6eb}
.total{display:flex;justify-content:space-between;margin-top:12px;font-weight:700;font-size:17px}
button{margin-top:18px;width:100%;padding:12px;border:0;border-radius:8px;background:#2f6fed;color:#fff;font:600 15px "Noto Sans",sans-serif}
</style></head><body>
<header><b>Webshop</b><span>Checkout · step 2 of 3</span></header>
<main>
<section><h2>Shipping</h2>
<label>Full name</label><input value="Robin Svensson">
<label>Street address</label><input value="Storgatan 12">
<div class="row"><div><label>Postcode</label><input value="114 51"></div><div><label>City</label><input value="Stockholm"></div></div>
<label>Email</label><input value="robin@example.com">
<button>Continue to payment</button></section>
<section><h2>Your order</h2>
<div class="item"><span>Trail runner, size 42</span><span>1 290 kr</span></div>
<div class="item"><span>Merino socks ×2</span><span>238 kr</span></div>
<div class="item"><span>Shipping</span><span>49 kr</span></div>
<div class="total"><span>Total</span><span>1 577 kr</span></div></section>
</main></body></html>`
