package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const startFolderLead = "startfolder-lead-aaaa-bbbb-111111111111"

// startFolderFlow has a stopped agent, owned by startFolderLead, that began in
// root/work.
type startFolderFlow struct {
	*testFlow
	root     string
	agent    testharness.SpawnResp
	observer *observingResumeSpawner
}

func newStartFolderFlow(t *testing.T, sandbox string) *startFolderFlow {
	t.Helper()
	return newStartFolderFlowOf(t, map[string]any{"harness": "claude", "sandbox": sandbox})
}

func newStartFolderFlowOf(t *testing.T, launch map[string]any) *startFolderFlow {
	t.Helper()
	f := &startFolderFlow{testFlow: newFlow(t), root: testutil.CanonicalTempDir(t)}
	for _, dir := range []string{"work", "other", "third"} {
		require.NoError(t, os.Mkdir(f.at(dir), 0o755))
	}
	group := f.HaveGroup("crew")
	require.NoError(t, db.AddAgentGroupOwner(group.ID, startFolderLead, "test"))
	launch["name"], launch["cwd"] = "worker", f.at("work")
	f.agent = f.AsHuman().SpawnWith("crew", launch)
	require.Equal(t, http.StatusOK, f.agent.Code, "%s", f.agent.Raw)
	f.MarkOffline(f.agent.TmuxSession)
	f.observer = installObservingResumeSpawner(t, nil)
	return f
}

func (f *startFolderFlow) at(name string) string { return filepath.Join(f.root, name) }

// lead makes the way to the start folder lead to name.
func (f *startFolderFlow) lead(t *testing.T, name string) {
	t.Helper()
	if info, err := os.Lstat(f.at("work")); err == nil && info.Mode()&os.ModeSymlink != 0 {
		require.NoError(t, os.Remove(f.at("work")))
	} else {
		require.NoError(t, os.Rename(f.at("work"), f.at("work-before")))
	}
	require.NoError(t, os.Symlink(f.at(name), f.at("work")))
}

type startFolderAnswer struct {
	Action, Detail string
	StartFolder    *struct{ Was, Now string } `json:"start_folder"`
}

// resume resumes the agent as caller, "" for the operator.
func (f *startFolderFlow) resume(t *testing.T, caller, accepted string) startFolderAnswer {
	t.Helper()
	path := "/v1/agent/" + f.agent.ConvID + "/resume"
	if accepted != "" {
		path += "?start_folder=" + url.QueryEscape(accepted)
	}
	var rec *httptest.ResponseRecorder
	if caller == "" {
		rec = testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, path, nil)))
	} else {
		rec = agentReq(t, f.testFlow, caller, http.MethodPost, path, nil)
	}
	require.Equal(t, http.StatusOK, rec.Code, "%s", rec.Body)
	var answer startFolderAnswer
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
	return answer
}

func (f *startFolderFlow) startedIn() string {
	f.observer.mu.Lock()
	defer f.observer.mu.Unlock()
	return f.observer.args.Cwd
}

func (f *startFolderFlow) questions(t *testing.T) (found []*db.HumanMessage) {
	t.Helper()
	messages, err := db.ListHumanMessagesPage(db.HumanMessageFilter{}, 0, 50)
	require.NoError(t, err)
	for _, m := range messages {
		if m.Action != "" {
			found = append(found, m)
		}
	}
	return found
}

// Scenario: the way to an agent's start folder leads elsewhere. The operator is
// shown both folders, and the agent starts only in the very one that they agreed
// to. After that nobody is asked, until it changes again.
func TestStartFolder_theOperatorDecides(t *testing.T) {
	f := newStartFolderFlow(t, harness.ClaudeSandboxOn)
	f.lead(t, "other")

	asked := f.resume(t, "", "")
	assert.Equal(t, "error:start_folder_changed", asked.Action)
	require.NotNil(t, asked.StartFolder)
	assert.Equal(t, f.at("work"), asked.StartFolder.Was)
	assert.Equal(t, f.at("other"), asked.StartFolder.Now)
	assert.Empty(t, f.questions(t), "the operator is asked where they are")

	f.lead(t, "third")
	asked = f.resume(t, "", f.at("other"))
	require.NotNil(t, asked.StartFolder, "a yes is for the folder that was shown")
	assert.Equal(t, f.at("third"), asked.StartFolder.Now)
	assert.Empty(t, f.startedIn())

	assert.Equal(t, "resumed", f.resume(t, "", f.at("third")).Action)
	assert.Equal(t, f.at("third"), f.startedIn())

	// That's its start folder from now on, whatever becomes of the old way.
	f.lead(t, "other")
	f.AsHuman().Stop(f.agent.ConvID, true)
	assert.Equal(t, "resumed", f.resume(t, startFolderLead, "").Action)
	assert.Equal(t, f.at("third"), f.startedIn())
	assert.True(t, f.observer.args.CwdDecided, "the launch must not fall back to the conversation's own folder")
}

// Scenario: an agent wakes one whose start folder leads elsewhere. It isn't started,
// whatever the caller says, and the operator is asked once for each new folder.
func TestStartFolder_anyoneElseIsRefusedAndTheOperatorAskedOnce(t *testing.T) {
	f := newStartFolderFlow(t, harness.ClaudeSandboxOn)
	pushed := make(chan string, 8)
	t.Cleanup(agentd.SetPushSubjectNotifierForTest(func(subject string) { pushed <- subject }))
	require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{ConvID: f.agent.ConvID, CustomTitle: "the quincunx plan", IndexedAt: time.Now()}))
	agent, err := db.AgentIDForConv(f.agent.ConvID)
	require.NoError(t, err)
	require.NoError(t, db.SetAgentPendingName(agent, ""))
	f.lead(t, "other")
	for _, accepted := range []string{"", f.at("other"), ""} {
		refused := f.resume(t, startFolderLead, accepted)
		assert.Equal(t, "error:start_folder_changed", refused.Action)
		assert.Contains(t, refused.Detail, "the operator has been asked")
	}
	assert.Empty(t, f.startedIn())
	questions := f.questions(t)
	require.Len(t, questions, 1)
	assert.Equal(t, "the quincunx plan's start folder leads elsewhere now", questions[0].Subject)
	select {
	case subject := <-pushed:
		assert.Equal(t, "work's start folder leads elsewhere now", subject)
	case <-time.After(10 * time.Second):
		t.Fatal("no notification about the start folder")
	}
	assert.Contains(t, questions[0].Body, "was: "+f.at("work")+"\nnow leads to: "+f.at("other"))

	f.lead(t, "third")
	f.resume(t, startFolderLead, "")
	assert.Len(t, f.questions(t), 2)

	assert.Equal(t, "resumed", f.resume(t, "", f.at("third")).Action)
}

// Scenario: a folder that is new at the same path, and an agent without a sandbox,
// ask nothing.
func TestStartFolder_asksOnlyForAChangedWayUnderASandbox(t *testing.T) {
	t.Run("new folder", func(t *testing.T) {
		f := newStartFolderFlow(t, harness.ClaudeSandboxOn)
		require.NoError(t, os.Rename(f.at("work"), f.at("work-before")))
		require.NoError(t, os.Mkdir(f.at("work"), 0o755))
		assert.Equal(t, "resumed", f.resume(t, startFolderLead, "").Action)
		assert.Equal(t, f.at("work"), f.startedIn())
	})
	t.Run("no sandbox", func(t *testing.T) {
		f := newStartFolderFlow(t, harness.ClaudeSandboxOff)
		f.lead(t, "other")
		assert.Equal(t, "resumed", f.resume(t, startFolderLead, "").Action)
		assert.Empty(t, f.questions(t))
	})
}

// Scenario: "start all" with one such agent in the group. The others start, and it
// is listed with its reason.
func TestStartFolder_startAllStartsTheOthers(t *testing.T) {
	f := newStartFolderFlow(t, harness.ClaudeSandboxOn)
	second := f.AsHuman().SpawnWith("crew", map[string]any{"name": "second", "harness": "claude", "sandbox": harness.ClaudeSandboxOn, "cwd": f.at("other")})
	require.Equal(t, http.StatusOK, second.Code, "%s", second.Raw)
	f.MarkOffline(second.TmuxSession)
	f.lead(t, "other")

	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/groups/crew/resume", nil)))
	require.Equal(t, http.StatusOK, rec.Code, "%s", rec.Body)
	var out struct {
		Members []struct {
			ConvID string `json:"conv_id"`
			startFolderAnswer
		}
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	actions := map[string]string{}
	for _, member := range out.Members {
		actions[member.ConvID] = member.Action
		if member.ConvID == f.agent.ConvID {
			assert.Contains(t, member.Detail, f.at("other"))
		}
	}
	assert.Equal(t, "resumed", actions[second.ConvID])
	assert.Equal(t, "error:start_folder_changed", actions[f.agent.ConvID])
}

// Scenario: a running agent wants to start anew, and is cloned, after the way to its
// folder changed. It goes on as it is, and the operator's yes lets both through.
func TestStartFolder_reincarnationAndClone(t *testing.T) {
	f := newStartFolderFlow(t, harness.ClaudeSandboxOn)
	require.Equal(t, "resumed", f.resume(t, "", "").Action)
	f.lead(t, "other")
	conv := f.agent.ConvID

	own := agentReq(t, f.testFlow, conv, http.MethodPost, "/v1/whoami/reincarnate", map[string]any{"follow_up": "go on", "start_folder": f.at("other")})
	assert.Equal(t, http.StatusConflict, own.Code, "%s", own.Body)
	questions := f.questions(t)
	require.Len(t, questions, 1)
	assert.Contains(t, questions[0].Body, "went on as it was")
	a := &actionFlow{t: t, dash: dashMessageMux(t)}
	assert.Contains(t, a.view(questions[0].ID).Unavailable, "once it's stopped")

	dashboard := testharness.Serve(a.dash, testharness.JSONRequest(t, http.MethodPost, "/api/agents/"+conv+"/clone", map[string]any{}))
	assert.Equal(t, http.StatusConflict, dashboard.Code, "%s", dashboard.Body)
	assert.Contains(t, dashboard.Body.String(), `"decide":true`, "the dashboard's operator is asked there")

	group := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/groups/crew/clone", map[string]any{})))
	assert.Contains(t, group.Body.String(), "stop the agent and wake it to decide", "a group's clone says of each member what helps")

	for _, verb := range []string{"clone", "reincarnate"} {
		path := "/v1/agent/" + conv + "/" + verb
		body := map[string]any{"follow_up": "go on"}
		rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, path, body)))
		require.Equal(t, http.StatusConflict, rec.Code, "%s: %s", verb, rec.Body)
		var refusal struct {
			Code        string                    `json:"code"`
			StartFolder struct{ Was, Now string } `json:"start_folder"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &refusal))
		assert.Equal(t, "start_folder_changed", refusal.Code)
		assert.Equal(t, f.at("other"), refusal.StartFolder.Now)

		body["start_folder"] = refusal.StartFolder.Now
		rec = testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, path, body)))
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", verb, rec.Body)
		assert.Equal(t, f.at("other"), f.startedIn(), verb)
	}
	assert.Len(t, f.questions(t), 1)
}

// Scenario: the message's button asks as long as there is something to decide and
// the agent is stopped.
func TestStartFolder_theMessagesButton(t *testing.T) {
	f := newStartFolderFlow(t, harness.ClaudeSandboxOn)
	f.lead(t, "other")
	f.resume(t, startFolderLead, "")
	button := func() *actionView {
		t.Helper()
		dash := dashMessageMux(t)
		a := &actionFlow{t: t, dash: dash}
		return a.view(f.questions(t)[0].ID)
	}
	view := button()
	require.NotNil(t, view)
	assert.Equal(t, "Decide…", view.Label)
	assert.Empty(t, view.Unavailable)

	f.lead(t, "third")
	assert.Contains(t, button().Unavailable, "nothing to decide")
}

// Scenario: a running agent is to be restarted, by hand or for another sandbox, after
// the way to its folder changed. It's refused before the agent is stopped.
func TestStartFolder_aRestartLeavesTheAgentRunning(t *testing.T) {
	for _, sandbox := range []string{harness.ClaudeSandboxOn, harness.ClaudeSandboxOff} {
		t.Run(sandbox, func(t *testing.T) {
			f := newStartFolderFlow(t, sandbox)
			require.Equal(t, "resumed", f.resume(t, "", "").Action)
			f.SetSessionStatus(f.agent.ConvID, "idle")
			f.lead(t, "other")
			dash := agentd.BuildDashboardHandlerForTest()
			refused := func(path string, body map[string]any) {
				t.Helper()
				rec := testharness.Serve(dash, dashReq(t, http.MethodPost, "/api/agents/"+f.agent.ConvID+path, body))
				assert.Equal(t, http.StatusConflict, rec.Code, "%s: %s", path, rec.Body)
				assert.Contains(t, rec.Body.String(), "start_folder_changed", path)
			}
			_, code, body := assignSandboxImpl(t, f.testFlow, f.agent.ConvID, map[string]any{"implementation": "tclaude-layer", "restart": true})
			assert.Equal(t, http.StatusConflict, code, body)
			assert.Contains(t, body, "start_folder_changed")
			if sandbox == harness.ClaudeSandboxOn {
				refused("/sandbox-restart", map[string]any{"action": "unlock"})
				refused("/restart", nil)
				refused("/export", map[string]any{})
				assert.Len(t, f.questions(t), 1)
			} else {
				assert.Empty(t, f.questions(t))
			}
			assert.Equal(t, "skipped:already_online", f.resume(t, "", "").Action)
		})
	}
}

// Scenario: a harness that goes on with a conversation only in its own folder. A yes
// would lose the conversation, so there is none, and the refusal says what helps.
func TestStartFolder_aConversationThatStaysInItsFolder(t *testing.T) {
	f := newStartFolderFlowOf(t, map[string]any{"harness": harness.GeminiName, "sandbox_implementation": "tclaude-layer"})
	f.lead(t, "other")
	refused := f.resume(t, "", f.at("other"))
	assert.Equal(t, "error:start_folder_changed", refused.Action)
	assert.Contains(t, refused.Detail, "only in its own folder")
	assert.Empty(t, f.startedIn())

	require.NoError(t, os.Remove(f.at("work")))
	require.NoError(t, os.Rename(f.at("work-before"), f.at("work")))
	assert.Equal(t, "resumed", f.resume(t, "", "").Action)
}
