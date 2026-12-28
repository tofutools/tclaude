package flowtest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processes"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/claude/process/store"
	"github.com/tofutools/tclaude/pkg/paf"
	"github.com/tofutools/tclaude/pkg/pwf"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// What the flow tests of the processes share with those of agentd.

func ShipFeatureTemplate(name string) *model.Template {
	optional := false
	return &model.Template{
		APIVersion: model.APIVersion, Kind: model.Kind, Name: name, Start: "start",
		Params: map[string]model.Param{
			"issue":  {Type: "string", Description: "The issue to ship"},
			"branch": {Type: "string", Default: "main"},
			"notes":  {Type: "string", Required: &optional},
		},
		Nodes: map[string]model.Node{
			"start":     {Type: model.NodeTypeStart, Next: model.Next{"next": "implement"}},
			"implement": {Type: model.NodeTypeTask, Performer: &model.Performer{Kind: model.PerformerAgent, Profile: "dev", Prompt: "Implement {{issue}}."}, Next: model.Next{"next": "merge"}},
			"merge":     {Type: model.NodeTypeTask, Performer: &model.Performer{Kind: model.PerformerProgram, Profile: "ci", Run: "gh", Args: []string{"pr", "merge"}}, Next: model.Next{"next": "end"}},
			"end":       {Type: model.NodeTypeEnd, Result: "success"},
		},
	}
}

const PerformerNode = "work"

type PerformerRunView struct {
	ID         string           `json:"id"`
	Status     engine.RunStatus `json:"status"`
	Action     string           `json:"action"`
	Checkpoint engine.Checkpoint
	Commands   []struct {
		CommandID string             `json:"commandId"`
		NodeID    string             `json:"nodeId"`
		Kind      engine.CommandKind `json:"kind"`
		Attempt   int                `json:"attempt"`
		State     string             `json:"state"`
		Performer *PerformerView     `json:"performer"`
	} `json:"commands"`
	Performers []PerformerView `json:"performers"`
}

type PerformerView struct {
	NodeID     string            `json:"nodeId"`
	Attempt    int               `json:"attempt"`
	State      string            `json:"state"`
	AgentID    string            `json:"agentId"`
	Name       string            `json:"name"`
	Status     string            `json:"status"`
	Resolution string            `json:"resolution"`
	WaitReason string            `json:"waitReason"`
	Outcome    string            `json:"outcome"`
	Note       string            `json:"note"`
	Outputs    map[string]string `json:"outputs"`
}

// PerformerTemplate is start → work (agent) → end.
func PerformerTemplate(id string, performer model.Performer, retry *model.RetryPolicy) *model.Template {
	return &model.Template{
		APIVersion: model.APIVersion, Kind: model.Kind, ID: id, Start: "start",
		Nodes: map[string]model.Node{
			"start":       {Type: model.NodeTypeStart, Next: model.Next{"next": PerformerNode}},
			PerformerNode: {Type: model.NodeTypeTask, Performer: &performer, Retry: retry, Next: model.Next{"next": "end"}},
			"end":         {Type: model.NodeTypeEnd, Result: "success"},
		},
	}
}

func DevPerformer() model.Performer {
	return model.Performer{Kind: model.PerformerAgent, Profile: "dev", Prompt: "Implement the feature and open a PR."}
}

// HavePerformerAgent registers one simulated agent: a titled conversation, a
// live pane in the given hook status unless "offline", and group membership
// with a role when group is set.
func HavePerformerAgent(t *testing.T, f *testharness.Flow, group, conv, name, role, status string) string {
	t.Helper()
	f.HaveConvWithTitle(conv, name)
	if status != "offline" {
		f.HaveAliveSession(conv, "spwn-"+name, "tmux-"+name, f.TestCwd(name))
		SetConvStatus(t, conv, status)
	}
	if group != "" {
		f.HaveMemberWithRole(group, conv, role)
	} else {
		f.HaveEnrolledAgent(conv)
	}
	agentID, err := db.AgentIDForConv(conv)
	require.NoError(t, err)
	require.NotEmpty(t, agentID)
	return agentID
}

// StartPerformerRun stores the template, binds the run's scope, and creates
// the run as the human. Dispatch happens as part of creation.
func StartPerformerRun(t *testing.T, f *testharness.Flow, root, runID string, tmpl *model.Template,
	scope processes.ProcessRunScopeForTest) PerformerRunView {
	t.Helper()
	PutProcessRuntimeTemplate(t, root, tmpl)
	t.Cleanup(processes.SetProcessRunScopeForTest(runID, scope))
	created := ProcessRuntimeRequest(t, f, http.MethodPost, "/v1/process/runs", map[string]any{
		"id": runID, "templateId": tmpl.ID, "authorizeProgramProfiles": []string{},
	})
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	processes.WaitForProcessDispatchForTest()
	return ShowPerformerRun(t, f, runID)
}

func ShowPerformerRun(t *testing.T, f *testharness.Flow, runID string) PerformerRunView {
	t.Helper()
	processes.WaitForProcessDispatchForTest()
	return PeekPerformerRun(t, f, runID)
}

// PeekPerformerRun reads the run view without waiting for background passes,
// for a test that holds a run's live owner on purpose.
func PeekPerformerRun(t *testing.T, f *testharness.Flow, runID string) PerformerRunView {
	t.Helper()
	rec := ProcessRuntimeRequest(t, f, http.MethodGet, "/v1/process/runs/"+runID, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var view PerformerRunView
	testharness.DecodeJSON(t, rec, &view)
	return view
}

func ReportAs(t *testing.T, f *testharness.Flow, conv string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	rec := AgentReq(t, f, conv, http.MethodPost, "/v1/process/report", body)
	processes.WaitForProcessDispatchForTest()
	return rec
}

func ProcessInbox(t *testing.T, conv string) []*db.AgentMessage {
	t.Helper()
	rows, err := db.ListAgentMessagesForConv(conv, 100)
	require.NoError(t, err)
	var out []*db.AgentMessage
	for _, row := range rows {
		if strings.HasPrefix(row.Subject, "[process]") {
			out = append(out, row)
		}
	}
	slices.SortFunc(out, func(a, b *db.AgentMessage) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

type PerformerEvent struct {
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
	Actor   string          `json:"actor"`
}

const PwfChildSource = "apiVersion: tclaude.dev/v1alpha1\nkind: ProcessTemplate\nid: pwf-review\nname: Review\nstart: s\n" +
	"params:\n  target:\n    type: string\n" +
	"nodes:\n  s:\n    type: start\n    next:\n      pass: review\n" +
	"  review:\n    type: task\n    performer:\n      kind: agent\n      profile: reviewer\n      prompt: Review it\n    next:\n      pass: done\n" +
	"  done:\n    type: end\n"

func PwfFile(t *testing.T, keys ...paf.SigningKey) []byte {
	t.Helper()
	_, ref, err := pwf.ParseTemplate([]byte(PwfChildSource))
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, pwf.Write(&buf, pwf.Bundle{Root: ref, Templates: []pwf.Template{{Head: true, Source: []byte(PwfChildSource)}}},
		pwf.WriteOptions{Keys: keys}))
	return buf.Bytes()
}

type ProcessRunScopeWire struct {
	Kind    string `json:"kind"`
	GroupID int64  `json:"groupId"`
	Group   string `json:"group"`
	AgentID string `json:"agentId"`
	Owner   string `json:"owner"`
	State   string `json:"state"`
}

type ProcessScopedRunView struct {
	ID     string              `json:"id"`
	Action string              `json:"action"`
	Scope  ProcessRunScopeWire `json:"scope"`
}

// ProcessHumanGateTemplate parks on a human decision at once and runs no
// program, so starting it needs no program authorization at all.
func ProcessHumanGateTemplate(id string) *model.Template {
	return &model.Template{
		APIVersion: model.APIVersion, Kind: model.Kind, ID: id, Start: "start",
		Nodes: map[string]model.Node{
			"start": {Type: model.NodeTypeStart, Next: model.Next{"next": "choose"}},
			"choose": {
				Type:        model.NodeTypeDecision,
				Description: "Approve the release, or reject it.",
				Performer:   &model.Performer{Kind: model.PerformerHuman, Ask: "Ship it?"},
				Next:        model.Next{"approve": "end", "reject": "end"},
			},
			"end": {Type: model.NodeTypeEnd, Result: "success"},
		},
	}
}

func ScopedRunFlow(t *testing.T) *testharness.Flow {
	t.Helper()
	f, root := ProcessRuntimeFlow(t)
	PutProcessRuntimeTemplate(t, root, ProcessHumanGateTemplate("gate"))
	PutProcessRuntimeTemplate(t, root, ProcessRuntimeTemplate("prog", 1))
	return f
}

func AgentIDOf(t *testing.T, conv string) string {
	t.Helper()
	id, err := db.AgentIDForConv(conv)
	require.NoError(t, err)
	require.NotEmpty(t, id, "conv %s has no agent identity", conv)
	return id
}

func ProcessRuntimeFlow(t *testing.T) (*testharness.Flow, string) {
	t.Helper()
	f := NewFlow(t)
	root := filepath.Join(f.World.HomeDir, ".tclaude", "process-runtime-authoring")
	t.Cleanup(processes.SetProcessStoreRootForTest(root))
	t.Cleanup(processes.ResetProcessRunRuntimeForTest())
	return f, root
}

func ProcessRuntimeTemplate(id string, tasks int) *model.Template {
	nodes := map[string]model.Node{
		"start": {Type: model.NodeTypeStart, Next: model.Next{"next": "task-01"}},
		"end":   {Type: model.NodeTypeEnd, Result: "success"},
	}
	for i := 1; i <= tasks; i++ {
		id := fmt.Sprintf("task-%02d", i)
		next := "end"
		if i < tasks {
			next = fmt.Sprintf("task-%02d", i+1)
		}
		nodes[id] = model.Node{
			Type: model.NodeTypeTask, Next: model.Next{"next": next},
			Performer: &model.Performer{Kind: model.PerformerProgram, Profile: "safe", Run: "true"},
		}
	}
	return &model.Template{APIVersion: model.APIVersion, Kind: model.Kind, ID: id, Start: "start", Nodes: nodes}
}

func PutProcessRuntimeTemplate(t *testing.T, root string, tmpl *model.Template) store.TemplateRecord {
	t.Helper()
	fs, err := store.NewFS(root)
	require.NoError(t, err)
	record, err := fs.PutTemplate(t.Context(), tmpl)
	require.NoError(t, err)
	return record
}

func ProcessRuntimeRequest(t *testing.T, f *testharness.Flow, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, method, path, body)))
}

func ProcessRESTTemplate(id, description string, x float64) *model.Template {
	return &model.Template{
		APIVersion:  model.APIVersion,
		Kind:        model.Kind,
		ID:          id,
		Name:        "Process " + id,
		Description: description,
		Doc:         "Template documentation",
		Start:       "begin",
		Nodes: map[string]model.Node{
			"begin": {
				Type: model.NodeTypeStart, Name: "Begin", Description: "Start here", Doc: "Start documentation",
				Next: model.Next{"pass": "done"},
			},
			"done": {Type: model.NodeTypeEnd, Name: "Done", Description: "Finished", Doc: "End documentation", Result: "success"},
		},
		Layout: &model.Layout{Nodes: map[string]model.LayoutNode{
			"begin": {X: x, Y: 30}, "done": {X: x + 200, Y: 30},
		}},
	}
}

func ProcessTemplateRequest(t *testing.T, f *testharness.Flow, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	req := testharness.JSONRequest(t, method, path, body)
	return testharness.Serve(f.Mux, agentd.AsHumanPeer(req))
}

// AgentReq issues an HTTP request against the daemon mux as an identified agent
// caller bound to convID. Permission gates resolve against that conv's grants,
// so an ungranted conv is refused fail-closed while a granted one passes —
// exactly the boundary a scribe agent hits.
func AgentReq(t *testing.T, f *testharness.Flow, convID, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	r := agentd.AsAgentPeer(testharness.JSONRequest(t, method, path, body), convID)
	return testharness.Serve(f.Mux, r)
}

type RecordingSpawner struct {
	inner agentd.Spawner
	mu    *sync.Mutex
	news  *[]clcommon.SpawnArgs
}

func (s RecordingSpawner) SpawnNew(a clcommon.SpawnArgs) error {
	s.mu.Lock()
	*s.news = append(*s.news, a)
	s.mu.Unlock()
	return s.inner.SpawnNew(a)
}

func (s RecordingSpawner) SpawnResume(a clcommon.SpawnArgs) error {
	s.mu.Lock()
	*s.news = append(*s.news, a)
	s.mu.Unlock()
	return s.inner.SpawnResume(a)
}

func RecordSpawns(t *testing.T) func() []clcommon.SpawnArgs {
	t.Helper()
	var mu sync.Mutex
	var news []clcommon.SpawnArgs
	orig := agentd.Spawn
	agentd.Spawn = RecordingSpawner{inner: orig, mu: &mu, news: &news}
	t.Cleanup(func() { agentd.Spawn = orig })
	return func() []clcommon.SpawnArgs {
		mu.Lock()
		defer mu.Unlock()
		return append([]clcommon.SpawnArgs(nil), news...)
	}
}

// DashReq builds a dashboard (/api) request. The dashTestHandler injects the
// session cookie; checkDashboardAuth still wants at least one of Origin/Referer
// present (any value passes while the test popupBaseURL is empty, since the
// origin pin is disabled when no loopback listener is bound).
func DashReq(t *testing.T, method, path string, body any) *http.Request {
	t.Helper()
	r := testharness.JSONRequest(t, method, path, body)
	r.Header.Set("Origin", "http://localhost")
	return r
}

// CreateProfile POSTs a spawn profile through the daemon (the human peer
// bypasses the profiles.manage gate). Returns the recorder for status/body
// assertions.
func CreateProfile(t *testing.T, f *testharness.Flow, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	r := agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/spawn-profiles", body))
	return testharness.Serve(f.Mux, r)
}

// SetConvStatus overrides a live conv's hook status on its session row.
// HaveAliveSession defaults the status to "running"; the ?status= filter
// keys on idle / working / awaiting / error, so the status-filter
// scenarios stamp the status they mean to select against.
func SetConvStatus(t *testing.T, convID, status string) {
	t.Helper()
	row, err := db.FindSessionByConvID(convID)
	require.NoError(t, err)
	require.NotNil(t, row, "no session row for %s", convID)
	row.Status = status
	require.NoError(t, db.SaveSession(row))
}

func HandOutSlugsOf(t *testing.T, conv string) []string {
	t.Helper()
	slugs, err := db.ListAgentPermissionsForConv(conv)
	require.NoError(t, err)
	return slugs
}

func ProfileReq(t *testing.T, f *testharness.Flow, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	r := agentd.AsHumanPeer(testharness.JSONRequest(t, method, path, body))
	return testharness.Serve(f.Mux, r)
}

func JsonInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// HumanReq issues an HTTP request against the daemon mux as the human
// (cookie-authed-dashboard-equivalent) and returns the recorder.
func HumanReq(t *testing.T, f *testharness.Flow, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	r := agentd.AsHumanPeer(testharness.JSONRequest(t, method, path, body))
	return testharness.Serve(f.Mux, r)
}
