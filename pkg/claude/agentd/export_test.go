package agentd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestDashboardJS_ExportModalWired guards the end-to-end wiring of the per-agent
// "📋 summary…" export across the embedded dashboard source: the ⚙-menu button,
// its row-action case, the modal element + its key controls, and the boot
// binding. A drop in any one silently breaks the feature at runtime.
func TestDashboardJS_ExportModalWired(t *testing.T) {
	for _, needle := range []string{
		`act="export-summary"`,                // native ⚙-menu button
		"function MemberMenu(",                // its component owner
		"case 'export-summary'",               // row-action dispatch (row-actions.js)
		"openAgentExportDialog(agent, label)", // dispatch opens the Preact dialog
		"descriptor.kind === 'agent-export'",  // action-dialog island owner
		"openExport: state.openExport",        // plain action/state boundary
		`id="export-agent-modal"`,             // modal element (dashboard.html)
		`id="export-agent-instructions"`,      // instructions field (dashboard.html)
		"/api/export-jobs/",                   // poll/download endpoint (plain actions)
		`id="export-agent-history"`,           // history panel (dashboard.html)
		"async loadExportHistory(",            // history loader (plain actions)
		"/exports",                            // list/clear endpoint (modal-export.js)
		`data-export-act="delete"`,            // per-entry delete control (modal-export.js)
		// The working-phase step checklist (export-progress.js).
		`id="export-agent-checklist"`,     // checklist mount (dashboard.html)
		"function renderExportChecklist(", // modal checklist renderer (export-progress.js)
		"function ExportChecklist(",       // Preact checklist renderer
		// The Jobs tab's unified job table (exports + cron).
		`data-tab="jobs"`,                       // the extended Cron→Jobs nav tab (dashboard.html)
		`id="jobs-root"`,                        // Preact feature mount (dashboard.html)
		"function JobsApp(",                     // island renderer (jobs-island.js)
		"get('/api/jobs?' + jobs.params.value)", // windowed unified fetch (refresh.js)
		"function ExportStepper(",               // in-flight Preact row stepper
		"actions.downloadExport(job)",           // component-owned download action
		"dismissExport: async (job)",            // component action boundary
	} {
		if !strings.Contains(dashboardAssets, needle) {
			t.Errorf("dashboard source missing %q — export modal wiring broken", needle)
		}
	}
}

func TestSanitizeExportFilename(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"summary.md", "summary.md"},
		{"", "export.zip"},
		{"   ", "export.zip"},
		{"../../etc/passwd", "passwd"},
		{"/abs/path/report.zip", "report.zip"},
		{`..\..\win.txt`, "win.txt"},
		{".", "export.zip"},
		{"..", "export.zip"},
		{"a/b/c.md", "c.md"},
		{"with\nnewline.md", "withnewline.md"},
		{`foo".zip`, "foo.zip"}, // quote would break Content-Disposition
		{"a;b.md", "ab.md"},     // semicolon too
	}
	for _, c := range cases {
		if got := sanitizeExportFilename(c.in); got != c.want {
			t.Errorf("sanitizeExportFilename(%q) = %q, want %q", c.in, got, c.want)
		}
	}

	// Overlong names are truncated to a bounded length.
	long := make([]byte, 500)
	for i := range long {
		long[i] = 'a'
	}
	if got := sanitizeExportFilename(string(long)); len(got) > 200 {
		t.Errorf("expected truncation to <=200, got len %d", len(got))
	}
}

// ResolveCurrentSandboxChainForConvForTest exposes the chain a relaunch would
// compose, which is otherwise only visible by launching.
func ResolveCurrentSandboxChainForConvForTest(convID string) (*sandboxpolicy.Snapshot, *sandboxpolicy.Snapshot, error) {
	return resolveCurrentSandboxChainForConv(convID)
}

// AllocatePrivateOpenCodeStateForTest allocates an agent's private state, as a
// move does before it copies anything.
func AllocatePrivateOpenCodeStateForTest(agentID string) (*db.OpenCodeAgentStateAllocation, error) {
	return allocatePrivateOpenCodeState(agentID)
}

// AsAcceptedMove marks r as the import of a teleport or move offer the receiver
// accepted.
func AsAcceptedMove(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), acceptedMoveContextKey{}, true))
}

// OfferKeepsItsPostureForTest exposes offerKeepsItsPosture.
func OfferKeepsItsPostureForTest(o *db.FederationBundleOffer, groupID int64) bool {
	return offerKeepsItsPosture(o, groupID)
}

// ClaimPrivateOpenCodeStateForTest exposes claimPrivateOpenCodeState.
var ClaimPrivateOpenCodeStateForTest = claimPrivateOpenCodeState

// MarkDeferredSpawnRunningForTest stands in for a deferred launch in progress.
func MarkDeferredSpawnRunningForTest(label string) func() {
	deferredSpawnsRunning.Store(label, struct{}{})
	return func() { deferredSpawnsRunning.Delete(label) }
}

// ServePeerMailboxForTest serves a mailbox read as a peer gets it.
func ServePeerMailboxForTest(r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	servePeerMailbox(rec, r, nil, peerViewRule{})
	return rec
}

// RelaunchOverridesNoteForTest is the resume echo of an agent's overridden
// relaunch rows ("" when it follows the global table throughout).
func RelaunchOverridesNoteForTest(convID string) string { return relaunchOverridesNote(convID) }

// AddPendingApprovalForTest registers a pending ask-human request as a gate
// site would, and returns a function that reports the decision it received
// ("" while none) and removes it.
func AddPendingApprovalForTest(id, perm, agentID, convID, scopeJSON string) func() string {
	req := &approvalRequest{id: id, perm: perm, agentID: agentID, convID: convID, scopeJSON: scopeJSON,
		createdAt: time.Now(), timeout: time.Minute, decision: make(chan approvalOutcome, 1), extend: make(chan time.Duration, 1)}
	approvals.mu.Lock()
	approvals.pending[id] = req
	approvals.mu.Unlock()
	return func() string {
		approvals.mu.Lock()
		delete(approvals.pending, id)
		approvals.mu.Unlock()
		select {
		case o := <-req.decision:
			if o == outcomeApprove {
				return "approve"
			}
			return "deny"
		default:
			return ""
		}
	}
}

// RaiseApprovalForTest raises an agent's ask-human request as a gate site
// does and waits on it in the background, as the gate site's request does;
// the channel gets whether it was approved.
func RaiseApprovalForTest(id, perm, agentID, convID, title, targetGroup string, timeout time.Duration) <-chan bool {
	req := &approvalRequest{id: id, perm: perm, agentID: agentID, convID: convID, convTitle: title, targetGroup: targetGroup,
		method: http.MethodPost, path: "/v1/test", createdAt: time.Now(), timeout: timeout,
		decision: make(chan approvalOutcome, 1), extend: make(chan time.Duration, 1)}
	done := make(chan bool, 1)
	go func() { done <- realRequestHumanApproval(req, "") }()
	return done
}

// SweepMirroredApprovalsForTest runs the daemon start's sweep of the board
// questions of the last run's ask-human requests.
var SweepMirroredApprovalsForTest = sweepMirroredApprovals

// RedactMirroredForTest redacts a decoded taskboard response as a linked
// node with restricted trust gets it.
var RedactMirroredForTest = redactMirrored

// MiniEditCaseTemplateForTest parses one case of the inline mini editor's
// fixture (jstest/process-mini-edit-cases.json) as the dashboard's save does,
// so a flow test runs exactly the template the editor builds.
func MiniEditCaseTemplateForTest(key string) (*model.Template, error) {
	return editCaseTemplate("jstest/process-mini-edit-cases.json", key)
}

// ReferenceRecipeTemplateForTest is one of the operator's reference
// processes as the inline editor builds it (jstest/process-reference-recipes.json):
// "simple" or "advanced", validated as the editor saves it.
func ReferenceRecipeTemplateForTest(key string) (*model.Template, error) {
	return editCaseTemplate("jstest/process-reference-recipes.json", key)
}

func editCaseTemplate(path, key string) (*model.Template, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var fixture struct {
		Cases map[string]*processTemplateEditView `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		return nil, err
	}
	view := fixture.Cases[key]
	if view == nil {
		return nil, fmt.Errorf("no mini edit case %q", key)
	}
	view.Template.ID = key
	parsed, err := parseProcessEditView(view)
	if err != nil {
		return nil, err
	}
	if parsed.Diagnostics.HasErrors() {
		return nil, fmt.Errorf("case %q: %v", key, parsed.Diagnostics)
	}
	return parsed.Template, nil
}

// FanOutWithContent runs the group fan-out with a per-recipient content func
// and returns each recipient's message id, keyed by conv (0 when its row was
// not queued), plus each recipient's error text.
func FanOutWithContent(g *db.AgentGroup, fromConv string, content func(string) (string, string, error)) (map[string]int64, map[string]string, error) {
	recipients, _, err := fanOutToGroupFiltered(g, fromConv, content, "", nil, nil, false, false, 0)
	ids := map[string]int64{}
	errs := map[string]string{}
	for _, r := range recipients {
		ids[r.ConvID] = r.MessageID
		if r.Error != "" {
			errs[r.ConvID] = r.Error
		}
	}
	return ids, errs, err
}

// WheelDrawAPIJSON is a draw as the wheel API serves it.
func WheelDrawAPIJSON(d db.WheelDraw) ([]byte, error) { return json.Marshal(wheelDrawToJSON(d)) }

// ApprovalTitleForTest is what an access request calls the agent that asks.
func ApprovalTitleForTest(conv, title string) string {
	return newAgentApprovalRequest(httptest.NewRequest(http.MethodPost, "/v1/x", nil), "x", conv, title, 0).convTitle
}

// MachineLinksNoticeForTest is the text about the links with all machines, as if
// that nobody was told of yet.
func MachineLinksNoticeForTest() (subject, body string, err error) {
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		return "", "", err
	}
	for i := range links {
		links[i].ChannelsTold = false
	}
	subject, body, _, err = machineLinksNotice(links)
	return subject, body, err
}

// LinkCarriesForTest is what a link carries as the operator is told, and beside it whether it
// really lets mail and chat through: into the group here, or, for one that leads away, out of it
// for the operator.
func LinkCarriesForTest(t *testing.T, l *db.FederationGroupLink) (toldMail, toldChannels bool, why string, mail, channels bool) {
	t.Helper()
	fail := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	told, err := linkCarries(l)
	fail(err)
	if l.Direction == "in" {
		mail, channels, err = linkIntoGroupLetsThrough(l)
		fail(err)
	} else {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		peer, err := db.GetFederationPeer(l.Peer)
		fail(err)
		mail = peer != nil && groupLinkSenderAllowed(r, "", *l)
		out, err := chatLinkToMachine(r, "", PermChatRead, l.Peer, l.RemoteGroupID)
		fail(err)
		channels = out != nil
	}
	return told.Messages, told.Channels, told.Why, mail, channels
}

func linkIntoGroupLetsThrough(l *db.FederationGroupLink) (mail, channels bool, err error) {
	target, err := db.FederationGroupIdentity(l.LocalGroupID)
	if err != nil {
		return false, false, err
	}
	mail = inboundGroupLink(l.Peer, &proto.GroupLinkMailAuthority{ProposalID: l.ProposalID, ItemID: l.ItemID, SourceGroupID: l.RemoteGroupID, GroupID: target}) != nil
	if !chatMachinesOn() {
		return mail, false, nil
	}
	open, err := chatLinkIntoGroup(db.ChatElsewhere{Machine: l.Peer}, l.LocalGroupID)
	return mail, open != nil, err
}

// FedPeerAllowsForTest: the peer may use slug on the group here.
func FedPeerAllowsForTest(peer string, group int64, slug string) bool {
	return fedPeerAllows(peer, group, slug)
}
