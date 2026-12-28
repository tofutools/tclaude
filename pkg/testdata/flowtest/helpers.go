package flowtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processes"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type aboutSeen struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	About   string `json:"about"`
	Emoji   string `json:"emoji"`
	Color   string `json:"color"`
	Picture string `json:"picture"`
	Status  *struct{ Emoji, Text, Until string }
}

func AboutPath(who string) string { return "/v1/about/" + url.PathEscape(who) }

func (h *ChatFlow) SetAbout(conv, who string, change map[string]any) *httptest.ResponseRecorder {
	return h.Call(conv, http.MethodPatch, AboutPath(who), change)
}

func (h *ChatFlow) About(conv, who string) (out aboutSeen) {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, AboutPath(who), nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (h *ChatFlow) SendPicture(conv, who string, data []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, AboutPath(who)+"/picture", bytes.NewReader(data))
	if conv == "" {
		return testharness.Serve(h.F.Mux, agentd.AsHumanPeer(req))
	}
	return testharness.Serve(h.F.Mux, agentd.AsAgentPeer(req, conv))
}

type HttpResult struct {
	Code int
	Body string
}

// spawnArgsRecorder wraps the flow's simulator spawner and keeps every
// SpawnArgs it is handed. fail, when set, refuses every launch with it.
type spawnArgsRecorder struct {
	inner   agentd.Spawner
	Fail    error
	News    []clcommon.SpawnArgs
	Resumes []clcommon.SpawnArgs
}

func (r *spawnArgsRecorder) SpawnNew(args clcommon.SpawnArgs) error {
	r.News = append(r.News, args)
	if r.Fail != nil {
		return r.Fail
	}
	return r.inner.SpawnNew(args)
}

func (r *spawnArgsRecorder) SpawnResume(args clcommon.SpawnArgs) error {
	r.Resumes = append(r.Resumes, args)
	if r.Fail != nil {
		return r.Fail
	}
	return r.inner.SpawnResume(args)
}

func RecordSpawnArgs(t *testing.T) *spawnArgsRecorder {
	t.Helper()
	r := &spawnArgsRecorder{inner: agentd.Spawn}
	agentd.Spawn = r
	t.Cleanup(func() { agentd.Spawn = r.inner })
	return r
}

func CreateCronAsHuman(t *testing.T, f *testharness.Flow, body map[string]any) *db.AgentCronJob {
	t.Helper()
	// These tests exercise immediate/cadence semantics, not offline policy.
	// Preserve durable delivery without requiring a live pane in every case.
	if _, ok := body["queue_when_offline"]; !ok {
		body["queue_when_offline"] = true
	}
	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(
		testharness.JSONRequest(t, http.MethodPost, "/v1/cron", body)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		ID             int64 `json:"id"`
		RunImmediately bool  `json:"run_immediately"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	job, err := db.GetAgentCronJob(out.ID)
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Equal(t, job.RunImmediately, out.RunImmediately, "wire and persisted setting agree")
	return job
}

func CronSpawnFixture(t *testing.T, policy string, maxLive int) (*testharness.Flow, *db.AgentCronJob) {
	t.Helper()
	f := TriggerFlow(t)
	f.HaveGroup("alpha")
	_, err := db.SetAgentGroupDefaultCwd("alpha", t.TempDir())
	require.NoError(t, err)
	_, err = db.CreateSpawnProfile(&db.SpawnProfile{Name: "scanner", Harness: "claude", Model: "sonnet"})
	require.NoError(t, err)
	job := CreateCronAsHuman(t, f, map[string]any{
		"name": "flaky-scanner", "target": "group:alpha", "interval": "8h",
		"action_kind": "spawn", "spawn_profile": "scanner",
		"spawn_instruction_template": "Check Linear for flaky-test tickets at {{fire_time}}; fix one unless a PR already exists.",
		"spawn_name_template":        "flaky-scanner-{{fire_time}}",
		"spawn_concurrency_policy":   policy, "spawn_max_live_workers": maxLive,
	})
	return f, job
}

func RunCronNow(t *testing.T, f *testharness.Flow, id int64) string {
	t.Helper()
	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, fmt.Sprintf("/v1/cron/%d/run-now", id), nil)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Status string `json:"status"`
	}
	testharness.DecodeJSON(t, rec, &out)
	return out.Status
}

// DashMessageMux sets a popup base URL — so the dashboard auth's
// Origin pin is satisfiable — and returns the dashboard mux. The
// dashTestHandler then injects the cookie + Origin every /api/*
// request needs.
func DashMessageMux(t *testing.T) http.Handler {
	t.Helper()
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	return agentd.BuildDashboardHandlerForTest()
}

// ImportResult mirrors the daemon's importResponse JSON.
type ImportResult struct {
	Group          string            `json:"group"`
	GroupID        int64             `json:"group_id"`
	TargetDir      string            `json:"target_dir"`
	AgentCount     int               `json:"agent_count"`
	MessageCount   int               `json:"message_count"`
	ConvRemaps     map[string]string `json:"conv_remaps"`
	Retitled       map[string]string `json:"retitled"`
	SkippedAliases []string          `json:"skipped_head_aliases"`
	FileWarnings   []string          `json:"file_warnings"`
}

// ImportArchive drives POST /v1/groups/import as the human peer. as may
// be empty. It returns the recorder so error-path tests can inspect the
// status; importArchiveOK is the success-asserting wrapper.
func ImportArchive(f *testharness.Flow, archive []byte, into, as string) *httptest.ResponseRecorder {
	path := "/v1/groups/import?into=" + url.QueryEscape(into)
	if as != "" {
		path += "&as=" + url.QueryEscape(as)
	}
	r := agentd.AsHumanPeer(httptest.NewRequest(http.MethodPost, path, bytes.NewReader(archive)))
	return testharness.Serve(f.Mux, r)
}

func ImportArchiveOK(t *testing.T, f *testharness.Flow, archive []byte, into, as string) ImportResult {
	t.Helper()
	rec := ImportArchive(f, archive, into, as)
	require.Equal(t, http.StatusOK, rec.Code, "import: body=%s", rec.Body.String())
	var out ImportResult
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), "decode import: %s", rec.Body.String())
	return out
}

type storedFilesAnswer struct {
	Files []struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		AgentName string `json:"agent_name"`
		MessageID int64  `json:"message_id"`
		Post      string `json:"post"`
	} `json:"files"`
	AgentsBytes int64 `json:"agents_bytes"`
	AgentsFiles int64 `json:"agents_files"`
}

func (h *ChatFlow) StoredFiles() (out storedFilesAnswer) {
	h.T.Helper()
	rec := h.Call("", http.MethodGet, "/v1/message-files", nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// LastFile is the newest message's first file, as its reader fetches it.
func (h *ChatFlow) LastFile(conv string) (stored db.AgentMessageAttachment, data []byte) {
	h.T.Helper()
	messages := InboxOf(h.T, conv)
	require.NotEmpty(h.T, messages)
	newest := messages[0]
	for _, m := range messages {
		if m.ID > newest.ID {
			newest = m
		}
	}
	files, err := db.ListAgentMessageAttachments(newest.ID)
	require.NoError(h.T, err)
	require.NotEmpty(h.T, files)
	rec := h.Call(conv, http.MethodGet, fmt.Sprintf("/v1/messages/%d/attachments/%d", newest.ID, files[0].ID), nil)
	require.Equal(h.T, http.StatusOK, rec.Code)
	return files[0], rec.Body.Bytes()
}

// DashHandlerForTest returns the cookie-authed dashboard mux with the
// popup base URL set, so checkDashboardAuth's Origin pin is satisfied.
func DashHandlerForTest(t *testing.T) http.Handler {
	t.Helper()
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	return agentd.BuildDashboardHandlerForTest()
}

// An agent gives others only what it has itself, by every way of giving it; the operator
// gives what they like, and what they approve is theirs to give.
const HandLead, HandWorker = "hand-lead-aaaa-bbbb-000000000001", "hand-work-aaaa-bbbb-000000000002"

func (h *ChatFlow) LeadHas(slugs ...string) {
	h.T.Helper()
	for _, s := range slugs {
		require.NoError(h.T, db.GrantAgentPermission(HandLead, s, "test"))
	}
}

// RichGives has the operator give the members of the group rich a permission.
func (h *ChatFlow) RichGives(slug string) *db.AgentGroup {
	h.T.Helper()
	g, err := db.GetAgentGroupByName("rich")
	require.NoError(h.T, err)
	require.NoError(h.T, db.ReplaceAgentGroupPermissionGrants(g.ID, []db.PermissionGrant{{Slug: slug}}, "test"))
	return g
}

// AskHuman is call with --ask-human.
func (h *ChatFlow) AskHuman(conv, method, path string, body any) *httptest.ResponseRecorder {
	h.T.Helper()
	req := testharness.JSONRequest(h.T, method, path, body)
	req.Header.Set("X-Tclaude-Ask-Human", "5s")
	return testharness.Serve(h.F.Mux, agentd.AsAgentPeer(req, conv))
}

func (h *ChatFlow) In(group, conv string) bool {
	h.T.Helper()
	g, err := db.GetAgentGroupByName(group)
	require.NoError(h.T, err)
	m, err := db.FindMemberInGroup(g.ID, conv)
	require.NoError(h.T, err)
	return m != nil
}

func PostPermissionScope(t *testing.T, f *testharness.Flow, verb string, body map[string]any) *HttpResult {
	t.Helper()
	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t,
		http.MethodPost, "/v1/permissions/"+verb, body)))
	return &HttpResult{Code: rec.Code, Body: rec.Body.String()}
}

// GrantScoped issues a scoped per-agent grant through the production
// permissions endpoint, as the human operator would.
func GrantScoped(t *testing.T, f *testharness.Flow, target, slug string, scope map[string]any) {
	t.Helper()
	body := map[string]any{"target": target, "slug": slug}
	if scope != nil {
		body["scope"] = scope
	}
	res := PostPermissionScope(t, f, "grant", body)
	require.Equal(t, http.StatusOK, res.Code, res.Body)
}

func ProcessAuthoringFlow(t *testing.T) (*testharness.Flow, string) {
	t.Helper()
	f := NewFlow(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(config.ConfigPath()), 0o755))
	require.NoError(t, os.WriteFile(config.ConfigPath(), []byte(`{}`), 0o644))
	root := filepath.Join(f.World.HomeDir, ".tclaude", "processes")
	t.Cleanup(processes.SetProcessStoreRootForTest(root))
	return f, root
}

func DecodeJSONInto(t *testing.T, raw []byte, v any) {
	t.Helper()
	require.NoError(t, json.Unmarshal(raw, v), "body=%s", raw)
}

// ScribeSummonResp is the decoded /v1/scribe response.
type ScribeSummonResp struct {
	Name      string `json:"name"`
	ConvID    string `json:"conv_id"`
	Reused    bool   `json:"reused"`
	FocusMode string `json:"focus_mode"`
	FocusWS   string `json:"focus_ws"`
}

// StubScribeTerminal records how many times a scribe window was opened and
// returns success (native), so summonScribe's auto-focus never touches a real
// terminal.
func StubScribeTerminal(t *testing.T) *int {
	t.Helper()
	var opens int
	t.Cleanup(agentd.SetOpenTerminalForTest(func(string) error {
		opens++
		return nil
	}))
	return &opens
}

func DecodeScribeResp(t *testing.T, rec *httptest.ResponseRecorder) ScribeSummonResp {
	t.Helper()
	var resp ScribeSummonResp
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp), "decode /v1/scribe body=%s", rec.Body.String())
	return resp
}

func SetCapacity(t *testing.T, k config.CapacityConfig) {
	t.Helper()
	_, err := config.Update(func(c *config.Config, e error) error {
		if e != nil {
			return e
		}
		c.Capacity = &k
		return nil
	})
	require.NoError(t, err)
}

func QueueOutcome(t *testing.T) *db.SpawnQueueEntry {
	t.Helper()
	all, err := db.ListSpawnQueue(true)
	require.NoError(t, err)
	require.Len(t, all, 1)
	return all[0]
}

func TriggerFlow(t *testing.T) *testharness.Flow {
	t.Helper()
	agentd.ResetTriggerCIWatchStateForTest()
	t.Cleanup(agentd.ResetTriggerCIWatchStateForTest)
	f := NewFlow(t)
	return f
}

// PostMessage POSTs /v1/messages as fromConv and returns the recorder.
func PostMessage(t *testing.T, f *testharness.Flow, fromConv string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return testharness.Serve(f.Mux, agentd.AsAgentPeer(
		testharness.JSONRequest(t, http.MethodPost, "/v1/messages", body), fromConv))
}

// SendRespView is the subset of the /v1/messages response the tests assert on.
type SendRespView struct {
	ID        int64  `json:"id"`
	Queued    bool   `json:"queued"`
	Pending   int    `json:"pending"`
	Delivered bool   `json:"delivered"`
	ViaGroup  string `json:"via_group"`
}

const (
	UrSender    = "urem-send-bbbb-cccc-000000000001"
	UrRecipient = "urem-recv-bbbb-cccc-000000000002"
	UrLabel     = "spwn-urem-r"
	UrTmux      = "tclaude-spwn-urem-r"
	UrTarget    = UrTmux + ":0.0"
)
