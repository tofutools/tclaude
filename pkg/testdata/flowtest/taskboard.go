package flowtest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processes"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/federation/stream"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// What the flow tests of the task board share with those of agentd.

// AuditRowByVerb returns the newest audit row with the given verb, or
// fails the test if none exists.
func AuditRowByVerb(t *testing.T, verb string) db.AuditLogEntry {
	t.Helper()
	rows, err := db.ListAuditLog(db.AuditLogFilter{Verb: verb})
	require.NoError(t, err)
	require.NotEmpty(t, rows, "expected an audit row with verb %q", verb)
	return rows[0]
}

func AuditRows(t *testing.T, verb string) []db.AuditLogEntry {
	t.Helper()
	rows, err := db.ListAuditLog(db.AuditLogFilter{Verb: verb})
	require.NoError(t, err)
	return rows
}

// RequireOneAuditRow is the only row of verb, with the given status.
func RequireOneAuditRow(t *testing.T, verb string, status int) db.AuditLogEntry {
	t.Helper()
	rows := AuditRows(t, verb)
	require.Len(t, rows, 1, "rows with verb %q", verb)
	assert.Equal(t, status, rows[0].Status, verb)
	return rows[0]
}

// AwbRecorder captures every HTTP request the daemon builds and replays a
// scripted response. Capturing the fully-assembled URL is the point: it is what
// lets a test assert that a workspace filter really was written, and that a
// caller's string reached a query value rather than a path segment.
type AwbRecorder struct {
	mu       sync.Mutex
	Calls    []agentd.AWBProxyRequest
	Response func(req agentd.AWBProxyRequest) (int, string)
	Err      error
}

func (r *AwbRecorder) Do(
	_ context.Context, req agentd.AWBProxyRequest,
) (int, []byte, http.Header, error) {
	r.mu.Lock()
	r.Calls = append(r.Calls, req)
	respond := r.Response
	stubErr := r.Err
	r.mu.Unlock()

	if stubErr != nil {
		return 0, nil, nil, stubErr
	}
	if respond == nil {
		return http.StatusOK, []byte(`{}`), nil, nil
	}
	status, body := respond(req)
	return status, []byte(body), nil, nil
}

func (r *AwbRecorder) Snapshot() []agentd.AWBProxyRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]agentd.AWBProxyRequest(nil), r.Calls...)
}

func (r *AwbRecorder) SawAnyCall() bool { return len(r.Snapshot()) > 0 }

func (r *AwbRecorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Calls = nil
}

// Only returns the single call the recorder saw.
func (r *AwbRecorder) Only(t *testing.T) agentd.AWBProxyRequest {
	t.Helper()
	calls := r.Snapshot()
	require.Len(t, calls, 1, "expected exactly one AWB call")
	return calls[0]
}

// Last returns the final call, for the verbs that read before they write.
func (r *AwbRecorder) Last(t *testing.T) agentd.AWBProxyRequest {
	t.Helper()
	calls := r.Snapshot()
	require.NotEmpty(t, calls, "expected at least one AWB call")
	return calls[len(calls)-1]
}

// Wire-shape mirror of agentd's /api/audit response — the Audit tab
// renders straight from these fields.
type AuditResp struct {
	Entries         []AuditEntryResp `json:"entries"`
	Page            int              `json:"page"`
	PageSize        int              `json:"page_size"`
	Total           int              `json:"total"`
	TotalUnfiltered int              `json:"total_unfiltered"`
	Sort            string           `json:"sort"`
	Dir             string           `json:"dir"`
	RetentionDays   int              `json:"retention_days"`
	PruningOn       bool             `json:"pruning_on"`
	HasMore         bool             `json:"has_more"`
	CursorPaging    bool             `json:"cursor_paging"`
}

type AuditEntryResp struct {
	ID          int64  `json:"id"`
	At          string `json:"at"`
	ActorKind   string `json:"actor_kind"`
	ActorAgent  string `json:"actor_agent"`
	ActorLabel  string `json:"actor_label"`
	Verb        string `json:"verb"`
	TargetAgent string `json:"target_agent"`
	TargetLabel string `json:"target_label"`
	GroupName   string `json:"group_name"`
	Detail      string `json:"detail"`
	Spawn       *struct {
		Input    map[string]any `json:"input"`
		Resolved map[string]any `json:"resolved"`
		Response map[string]any `json:"response"`
	} `json:"spawn"`
	Status          int    `json:"status"`
	Source          string `json:"source"`
	EventID         string `json:"event_id"`
	RelatedEventID  string `json:"related_event_id"`
	SessionID       string `json:"session_id"`
	Observer        string `json:"observer"`
	CauseKind       string `json:"cause_kind"`
	ObservedProcess string `json:"observed_process"`
	LaunchPhase     string `json:"launch_phase"`
	ExitCode        *int   `json:"exit_code"`
	Signal          string `json:"signal"`
	LifecycleAction string `json:"lifecycle_action"`
}

func FetchAudit(t *testing.T, mux http.Handler, query string) AuditResp {
	t.Helper()
	rec := testharness.Serve(mux, testharness.JSONRequest(t, http.MethodGet, "/api/audit"+query, nil))
	require.Equal(t, http.StatusOK, rec.Code, "/api/audit body=%s", rec.Body.String())
	var out AuditResp
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), "decode audit")
	return out
}

func DrawingBoardDashReq(t *testing.T, method, path string, body any) *http.Request {
	t.Helper()
	r := testharness.JSONRequest(t, method, path, body)
	r.Header.Set("Origin", "http://127.0.0.1:0")
	return r
}

func Rect(id string, version, nonce int64, x float64) map[string]any {
	return map[string]any{"id": id, "type": "rectangle", "x": x, "y": 0, "width": 10, "height": 10,
		"version": version, "versionNonce": nonce, "junk": "dropped",
		"customData": map[string]any{"author": "spoofed"}}
}

func AcceptOutboundPeerView(t *testing.T, p *FedPeer, after int) *stream.Conn {
	t.Helper()
	var env *proto.Envelope
	FedEventually(t, "peer view open", func() bool {
		es := p.Envelopes(proto.KindPeerViewOpen)
		if len(es) <= after {
			return false
		}
		env = es[after]
		return true
	})
	var payload proto.PeerViewOpenPayload
	require.NoError(t, env.DecodePayload(&payload))
	kp, err := stream.NewKeyPair()
	require.NoError(t, err)
	answer := p.Envelope(proto.KindPeerViewAnswer, proto.Endpoint{}, proto.PeerViewAnswerPayload{Stream: payload.Stream, OK: true, Key: kp.Pub, AgentPrincipal: payload.Agent != nil})
	answer.InReplyTo = "wrong-request"
	p.Send(answer)
	answer.InReplyTo = env.ID
	p.Send(answer)
	return FedPeerStream(t, p, payload.Stream, kp, payload.Key, false)
}

// GroupCloneRequest issues POST /v1/groups/{src}/clone as the human
// peer. body may be nil (default name) or carry {"new_name": ...} /
// {"no_copy_conv": true}. Tests run with no_copy_conv: true to skip
// the convops.CopyConversationToPath path the simulator doesn't
// model — same convention clone_flow_test.go uses for CloneFresh.
func GroupCloneRequest(t *testing.T, f *testharness.Flow, src string, body map[string]any) *CloneGroupResp {
	t.Helper()
	if body == nil {
		body = map[string]any{}
	}
	body["no_copy_conv"] = true
	r := agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodPost,
		"/v1/groups/"+src+"/clone", body))
	rec := testharness.Serve(f.Mux, r)
	require.Equal(t, http.StatusOK, rec.Code,
		"clone group %q: body=%s", src, rec.Body.String())
	var out CloneGroupResp
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), "decode body=%s", rec.Body.String())
	return &out
}

type CloneGroupResp struct {
	Group        string `json:"group"`
	SrcGroup     string `json:"src_group"`
	OwnersCopied int    `json:"owners_copied"`
	Members      []struct {
		SrcConv string `json:"src_conv"`
		NewConv string `json:"new_conv,omitempty"`
		Title   string `json:"title,omitempty"`
		Label   string `json:"label,omitempty"`
		Error   string `json:"error,omitempty"`
	} `json:"members"`
}

// LinearRecorder captures every GraphQL request the daemon builds and replays
// a scripted response. Capturing the document AND the variables separately is
// the point: it is what lets a test assert that a caller's string landed in
// `variables` and never in the document.
type LinearRecorder struct {
	mu       sync.Mutex
	Calls    []LinearCall
	Response func(call LinearCall) (int, string)
	Err      error
}

type LinearCall struct {
	Key       string
	Query     string
	Variables map[string]any
}

func (r *LinearRecorder) Do(_ context.Context, key string, req any) (int, []byte, error) {
	// req is agentd.linearRequest, unexported — round-trip it through JSON,
	// which is also exactly what the real transport does with it.
	raw, err := json.Marshal(req)
	if err != nil {
		return 0, nil, err
	}
	var decoded struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return 0, nil, err
	}
	call := LinearCall{Key: key, Query: decoded.Query, Variables: decoded.Variables}

	r.mu.Lock()
	r.Calls = append(r.Calls, call)
	respond := r.Response
	stubErr := r.Err
	r.mu.Unlock()

	if stubErr != nil {
		return 0, nil, stubErr
	}
	if respond == nil {
		return http.StatusOK, []byte(`{"data":{}}`), nil
	}
	status, body := respond(call)
	return status, []byte(body), nil
}

func (r *LinearRecorder) Snapshot() []LinearCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]LinearCall(nil), r.Calls...)
}

func (r *LinearRecorder) Count() int { return len(r.Snapshot()) }

func (r *LinearRecorder) SawAnyCall() bool { return r.Count() > 0 }

// Only returns the single call the recorder saw.
func (r *LinearRecorder) Only(t *testing.T) LinearCall {
	t.Helper()
	calls := r.Snapshot()
	require.Len(t, calls, 1, "expected exactly one Linear call")
	return calls[0]
}

// IssueJSON builds a scripted `issue` response for a given identifier/team.
// It carries an `id` because the real linearQueryIssue selects one — the write
// verbs mutate by that UUID rather than by the identifier.
func IssueJSON(identifier, teamKey string) string {
	return `{"data":{"issue":{"id":"` + IssueUUIDFor(identifier) + `","identifier":"` + identifier +
		`","title":"A thing","url":"https://linear.app/acme/issue/` + identifier +
		`","team":{"key":"` + teamKey + `","name":"Team"}}}}`
}

// IssueUUIDFor is a stable fake UUID per identifier, so a test can assert that
// the mutation carried the UUID and not the identifier.
func IssueUUIDFor(identifier string) string {
	return "uuid-of-" + strings.ToLower(identifier)
}

// Revoke takes a grant back.
func (h *PeerProcessHarness) Revoke(t *testing.T, slug, scope string) {
	t.Helper()
	rec := FedHuman(t, h.F, http.MethodDelete, "/v1/federation/grants", map[string]any{"peer": "bob", "slug": slug, "scope": scope})
	require.Equal(t, 200, rec.Code, rec.Body.String())
}

// ImportAs stages archive as an upload from the peer and finishes it on path.
func (h *PeerProcessHarness) ImportAs(t *testing.T, archive []byte, path string) (int, string) {
	t.Helper()
	code, body := h.Call("POST", "/api/peer-uploads", nil)
	require.Equal(t, 200, code, body)
	var opened struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &opened))
	view := agentd.PeerViewHandler(h.Peer.Id.ID())
	for offset := 0; offset < len(archive); offset += 512 << 10 {
		chunk := archive[offset:min(offset+512<<10, len(archive))]
		req := httptest.NewRequest(http.MethodPost, "/api/peer-uploads/chunk?id="+opened.ID+"&offset="+strconv.Itoa(offset), bytes.NewReader(chunk))
		rec := testharness.Serve(view, req)
		require.Equal(t, 200, rec.Code, rec.Body.String())
	}
	return h.FinishUpload(t, opened.ID, path, "")
}

// PeerProcessHarness is a federation harness whose node has a process
// template store with a human-gate template ("gate") and a program one
// ("prog"), a group "crew" with a member and a three-phase process.
type PeerProcessHarness struct {
	*FedHarness
	Group  *db.AgentGroup
	Member string // agent ID of crew's member
	Call   func(method, path string, body any) (int, string)
}

func NewPeerProcessHarness(t *testing.T) *PeerProcessHarness {
	t.Helper()
	fh := NewFedHarness(t)
	root := filepath.Join(fh.F.World.HomeDir, ".tclaude", "process-runtime-authoring")
	t.Cleanup(processes.SetProcessStoreRootForTest(root))
	t.Cleanup(processes.ResetProcessRunRuntimeForTest())
	PutProcessRuntimeTemplate(t, root, ProcessHumanGateTemplate("gate"))
	PutProcessRuntimeTemplate(t, root, ProcessRuntimeTemplate("prog", 1))
	g := fh.F.HaveGroup("crew")
	HavePerformerAgent(t, fh.F, "crew", "proc-crew-member", "worker", "dev", "idle")
	require.NoError(t, db.InitGroupProcess(g.ID, []db.ProcessPhase{
		{Name: "design", Roles: []string{"architect"}},
		{Name: "build", Roles: []string{"dev"}},
		{Name: "review", Roles: []string{"reviewer"}},
	}, "human"))
	h := agentd.PeerViewHandler(fh.Peer.Id.ID())
	return &PeerProcessHarness{
		FedHarness: fh, Group: g, Member: AgentIDOf(t, "proc-crew-member"),
		Call: func(method, path string, body any) (int, string) {
			t.Helper()
			rec := testharness.Serve(h, testharness.JSONRequest(t, method, path, body))
			return rec.Code, rec.Body.String()
		},
	}
}

func (h *PeerProcessHarness) Grant(t *testing.T, slug, scope string) {
	t.Helper()
	body := map[string]any{"peer": "bob", "slug": slug}
	if scope != "" {
		body["scope"] = scope
	}
	rec := FedHuman(t, h.F, http.MethodPost, "/v1/federation/grants", body)
	require.Equal(t, 200, rec.Code, rec.Body.String())
}

func (h *PeerProcessHarness) TrustUnrestricted(t *testing.T) {
	t.Helper()
	peer, err := db.GetFederationPeer(h.Peer.Id.ID())
	require.NoError(t, err)
	peer.TrustLevel = db.FederationTrustUnrestricted
	require.NoError(t, db.TrustFederationPeer(*peer))
}

// PeerFromGroupFixture gives crew an owner scope, makes its member an owner
// and grants the member a slug no other part of the fixture names. It also
// has an owner that is not a member, which the snapshot adds as an agent.
func PeerFromGroupFixture(t *testing.T) *PeerProcessHarness {
	t.Helper()
	h := NewPeerProcessHarness(t)
	_, err := db.SetAgentGroupOwnerScopes("crew", `{"groups.members.spawn":{"spawn_profile":["narrow-profile"]}}`)
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(h.Group.ID, "proc-crew-member", "human"))
	require.NoError(t, db.GrantAgentPermission("proc-crew-member", agentd.PermGroupsMembersStop, "human"))
	// A member with grants and nothing else its profile would record.
	h.F.HaveConvWithTitle("crew-quiet", "quiet")
	h.F.HaveMemberWithRole("crew", "crew-quiet", "quiet")
	require.NoError(t, db.GrantAgentPermission("crew-quiet", agentd.PermGroupsMembersStop, "human"))
	h.F.HaveConvWithTitle("crew-outside-owner", "outside-owner")
	require.NoError(t, db.AddAgentGroupOwner(h.Group.ID, "crew-outside-owner", "human"))
	h.Grant(t, agentd.PermGroupsRosterRead, "group=crew")
	h.Grant(t, agentd.PermTemplatesManage, "")
	return h
}

// GrantLaunch lets the peer save what the member launches with (its role and
// approval), so a save reaches the checks pinned here.
func GrantLaunch(t *testing.T, h *PeerProcessHarness) {
	t.Helper()
	h.Grant(t, agentd.PermGroupsMembersSpawn, "")
	h.Grant(t, agentd.PermGroupsMembersSpawnAll, "")
}

func FromGroup(h *PeerProcessHarness, name string, preview bool) (int, string) {
	return h.Call("POST", "/api/templates/from-group", map[string]any{"group": "crew", "template_name": name, "preview": preview})
}

// Stage stages a download on this node as the peer and answers the staging
// job's own reply.
func (h *PeerProcessHarness) Stage(t *testing.T, path string) (int, string) {
	t.Helper()
	return h.AwaitJob(t, "POST", "/api/peer-downloads", map[string]any{"path": path})
}

// FinishUpload finishes a staged upload on path and answers the route's own
// reply.
func (h *PeerProcessHarness) FinishUpload(t *testing.T, id, path, contentType string) (int, string) {
	t.Helper()
	return h.AwaitJob(t, "POST", "/api/peer-uploads/finish", map[string]any{"id": id, "path": path, "content_type": contentType})
}

// AwaitJob sends a peer view job request and answers the job's own reply.
func (h *PeerProcessHarness) AwaitJob(t *testing.T, method, path string, payload any) (int, string) {
	t.Helper()
	code, body := h.Call(method, path, payload)
	if code != 202 {
		return code, body
	}
	var started struct {
		Job string `json:"peer_job"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &started))
	var state struct {
		Status string `json:"status"`
		Result *struct {
			Status int    `json:"status"`
			Body   []byte `json:"body"`
		} `json:"result"`
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		code, body = h.Call("GET", "/api/peer-view-jobs/"+started.Job, nil)
		require.Equal(t, 200, code, body)
		require.NoError(t, json.Unmarshal([]byte(body), &state))
		if state.Status == "done" {
			return state.Result.Status, string(state.Result.Body)
		}
		require.True(t, time.Now().Before(deadline), "the peer view job never finished")
		time.Sleep(20 * time.Millisecond)
	}
}

func StagedID(t *testing.T, body string) string {
	t.Helper()
	var staged struct {
		ID   string `json:"id"`
		Size int64  `json:"size"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &staged))
	require.NotEmpty(t, staged.ID, body)
	require.Positive(t, staged.Size, body)
	return staged.ID
}

// OpenAgentPeerView opens an inbound peer view whose open envelope names an
// agent principal of the test peer, and returns the answer.
func OpenAgentPeerView(t *testing.T, p *FedPeer, principal *proto.PeerViewAgent) (*stream.Conn, proto.PeerViewAnswerPayload) {
	t.Helper()
	kp, err := stream.NewKeyPair()
	require.NoError(t, err)
	sid := proto.NewEnvelopeID()
	env := p.Envelope(proto.KindPeerViewOpen, proto.Endpoint{}, proto.PeerViewOpenPayload{Stream: sid, Key: kp.Pub, Agent: principal})
	p.Send(env)
	var answer proto.PeerViewAnswerPayload
	FedEventually(t, "peer view answer", func() bool {
		for _, a := range p.Envelopes(proto.KindPeerViewAnswer) {
			if a.InReplyTo == env.ID {
				require.NoError(t, a.DecodePayload(&answer))
				return true
			}
		}
		return false
	})
	if !answer.OK {
		return nil, answer
	}
	return FedPeerStream(t, p, sid, kp, answer.Key, true), answer
}

// AgentPeerViewExchange runs one request through the real tunnel under an
// agent principal.
func AgentPeerViewExchange(t *testing.T, p *FedPeer, principal *proto.PeerViewAgent, method, uri string, body any) PeerViewWire {
	t.Helper()
	c, answer := OpenAgentPeerView(t, p, principal)
	require.True(t, answer.OK, answer.Reason)
	defer func() { _ = c.Close() }()
	var raw []byte
	if body != nil {
		raw = MustJSON(t, body)
	}
	WritePeerViewWire(t, c, PeerViewWire{Method: method, URI: uri, Header: http.Header{"Content-Type": {"application/json"}}, Body: raw})
	return ReadPeerViewWire(t, c)
}

// DrainPushes runs the push sender until n pushes arrived (the question and
// message paths queue off the request goroutine), and returns them.
func DrainPushes(t *testing.T, svc *FakePushService, n int) []FakePush {
	t.Helper()
	var got []FakePush
	require.Eventually(t, func() bool {
		agentd.WaitForBackgroundForTest()
		agentd.DrainPushForTest()
		got = append(got, svc.Pushes()...)
		return len(got) >= n
	}, 10*time.Second, 5*time.Millisecond, "want %d push(es)", n)
	return got
}

type HeldView struct {
	Held []struct {
		Peer        string `json:"peer"`
		SourceAgent string `json:"source_agent"`
		Offer       string `json:"offer"`
	} `json:"held"`
}

type TmplImportResult struct {
	Imported string   `json:"imported"`
	Updated  bool     `json:"updated"`
	Warnings []string `json:"warnings"`
}

// FullTemplateBody is a rich template covering the JOH-239 per-role
// launch fields and a JOH-336 work pattern, so a round-trip has
// something meaty to preserve.
func FullTemplateBody(name string) map[string]any {
	return map[string]any{
		"name":            name,
		"descr":           "a lead and a tester",
		"default_context": "TEAM RULES: worktrees + PRs",
		"agents": []map[string]any{
			{"name": "lead", "role": "lead", "descr": "coordinates", "is_owner": true,
				"initial_message": "Lead the team.", "permissions": []string{"groups.members.spawn"},
				"model": "opus", "effort": "high"},
			{"name": "tester", "role": "qa", "model": "haiku"},
		},
		"work_pattern": []map[string]any{
			{"send_to": "lead", "value": "Kick off: {{task}}"},
			{"send_to": "all", "value": "House rules apply."},
		},
	}
}
