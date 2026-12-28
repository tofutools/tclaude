package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// tcl-mzx9jm: archived operator mail is kept, since genuine archives carry it. But an agent
// takes the operator's word as authoritative, and the operator of a file is not the one here.
// So it lands from "operator (imported)", whoever imports.

// operatorMailSquad seeds squad with one agent and two messages to it, from the operator and
// from tclaude, and returns the archive.
func operatorMailSquad(t *testing.T, h *peerProcessHarness) []byte {
	t.Helper()
	squad := h.F.HaveGroup("squad")
	conv := uuid.NewString()
	havePerformerAgent(t, h.F, "squad", conv, "sq-dev", "dev", "offline")
	_, err := db.InsertAgentMessage(&db.AgentMessage{GroupID: squad.ID, FromConv: "", ToConv: conv, Subject: "from-operator", Body: "ship it", OperatorAuthored: true})
	require.NoError(t, err)
	_, err = db.InsertAgentMessage(&db.AgentMessage{GroupID: squad.ID, ToConv: conv, Subject: db.StartupContextSubject, Body: "you are in squad"})
	require.NoError(t, err)
	return exportSquad(t, h)
}

// landedFrom is the sender of the imported group's "from-operator" message.
func landedFrom(t *testing.T, group string) (fromConv, fromAgent string) {
	t.Helper()
	found := 0
	for _, m := range getMailbox(t, dashHandlerForTest(t), "all") {
		if m.Subject == "from-operator" && m.Group == group {
			found++
			fromConv, fromAgent = m.FromConv, m.FromAgent
		}
	}
	require.Equal(t, 1, found, "the operator's message landed in %s", group)
	return fromConv, fromAgent
}

func TestPeerGroupImportNamesTheFilesOperator(t *testing.T) {
	h := newPeerProcessHarness(t)
	archive := operatorMailSquad(t, h)
	for _, slug := range []string{agentd.PermGroupsImport, agentd.PermNodeGroupsCreate, agentd.PermGroupsMembersSpawn, agentd.PermGroupsMembersSpawnCwd} {
		h.grant(t, slug, "")
	}
	inspectCode, inspect := h.importAs(t, archive, "/api/groups/import/inspect?"+url.Values{"into": {t.TempDir()}, "as": {"squad2"}}.Encode())
	require.Equal(t, 200, inspectCode, inspect)
	var preview struct {
		FileWarnings []string `json:"file_warnings"`
	}
	require.NoError(t, json.Unmarshal([]byte(inspect), &preview))
	assert.Contains(t, strings.Join(preview.FileWarnings, "\n"), "1 archived message from the operator of the file", "the preview says the operator's mail lands from another sender: %s", inspect)

	code, body := h.importAs(t, archive, "/api/groups/import?"+url.Values{"into": {t.TempDir()}, "as": {"squad2"}}.Encode())
	require.Equal(t, 200, code, body)
	from, agentID := landedFrom(t, "squad2")
	assert.Equal(t, db.ChatImportedOperator, from)
	assert.Empty(t, agentID, "it is no agent")
	assert.True(t, strings.Contains(body, "1 archived message") && strings.Contains(body, "operator"), "the reply lists it: %s", body)
	assert.NotContains(t, body, "ship it", "no message text in the warning")
}

// importedMail is a message as an agent's inbox gives it.
type importedMail struct {
	From      string `json:"from"`
	FromTitle string `json:"from_title"`
	Replyable bool   `json:"replyable"`
	ReplyTo   string `json:"reply_to"`
}

// The operator here imports a group, and then a copy of the copy.
func TestGroupImport_TheFilesOperatorIsNotTheOneHereInMail(t *testing.T) {
	h := newPeerProcessHarness(t)
	t.Cleanup(agentd.SetNudgeRetryTimingForTest(0, 0))
	archive := operatorMailSquad(t, h)
	humanMail := func() int {
		t.Helper()
		all, err := db.ListHumanMessagesPage(db.HumanMessageFilter{}, 0, 100)
		require.NoError(t, err)
		return len(all)
	}
	before := humanMail()
	res := importArchiveOK(t, h.F, archive, t.TempDir(), "squad2")
	assert.Contains(t, strings.Join(res.FileWarnings, "\n"), "1 archived message from the operator of the file")
	archive = exportGroupAs(t, h.F, "squad2", "zip")
	res = importArchiveOK(t, h.F, archive, t.TempDir(), "squad3")
	require.Len(t, res.ConvRemaps, 1)
	var agentConv string
	for _, agentConv = range res.ConvRemaps {
	}

	agentd.WaitForBackgroundForTest()
	assert.Equal(t, before, humanMail(), "nothing of it is in the operator's Messages")
	for _, group := range []string{"squad2", "squad3"} {
		from, _ := landedFrom(t, group)
		assert.Equal(t, db.ChatImportedOperator, from, group)
	}
	senders := map[string]string{"from-operator": db.ChatImportedOperator, db.StartupContextSubject: db.ImportedTclaude}
	mailbox := getMailbox(t, dashHandlerForTest(t), agentConv)
	require.Len(t, mailbox, len(senders))
	numbers := map[string]int64{}
	for _, m := range mailbox {
		numbers[m.Subject] = m.ID
		assert.Equal(t, senders[m.Subject], m.FromTitle, "the dashboard: %s", m.Subject)
		assert.False(t, m.OperatorAuthored)
		assert.False(t, m.Read)
	}
	for _, box := range getMailboxes(t, dashHandlerForTest(t)) {
		assert.False(t, db.ImportedSender(box.ID), "no folder of its own: %s", box.ID)
	}
	alive, err := db.FindSessionsByConvID(agentConv)
	require.NoError(t, err)
	assert.Empty(t, alive, "unread mail starts nobody")

	call := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		return testharness.Serve(h.F.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, method, path, body), agentConv))
	}
	var list []struct {
		Subject   string `json:"subject"`
		FromShort string `json:"from_short"`
	}
	testharness.DecodeJSON(t, call(http.MethodGet, "/v1/inbox", nil), &list)
	require.Len(t, list, len(senders))
	for _, m := range list {
		assert.Equal(t, senders[m.Subject], m.FromShort, "inbox ls: %s", m.Subject)
	}
	for subject, sender := range senders {
		var m importedMail
		rec := call(http.MethodGet, fmt.Sprintf("/v1/messages/%d?keep-unread=1", numbers[subject]), nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		testharness.DecodeJSON(t, rec, &m)
		assert.Equal(t, importedMail{From: sender, FromTitle: sender}, m, "inbox read: %s", subject)
		rec = call(http.MethodPost, fmt.Sprintf("/v1/messages/%d/reply", numbers[subject]), map[string]any{"body": "done"})
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "came with an imported group")
		assert.Contains(t, rec.Body.String(), "nobody here can get an answer")
	}
	assert.Equal(t, before, humanMail(), "an answer does not go to the operator here")

	// Once somebody starts the agent, the mail that nobody had delivered is.
	h.F.HaveAliveSession(agentConv, "sq-dev", "tclaude-spwn-imported", "/tmp")
	require.Eventually(t, func() bool {
		agentd.WaitForBackgroundForTest()
		agentd.FlushUndeliveredForTest(agentConv)
		return h.F.World.Tmux.WaitForSendKeys("tclaude-spwn-imported:0.0", "from "+db.ChatImportedOperator, 200*time.Millisecond)
	}, 30*time.Second, 10*time.Millisecond, "the nudge names the sender")
}

func TestGroupImport_NoAgentIsTheFilesOperator(t *testing.T) {
	h := newPeerProcessHarness(t)
	operatorMailSquad(t, h)
	archive := rewriteZipEntry(t, exportGroupAs(t, h.F, "squad", "zip"), "manifest.json", func(raw []byte) []byte {
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		members, _ := m["members"].([]any)
		m["members"] = append(members, map[string]any{"conv_id": db.ChatImportedOperator, "role": "lead", "joined_at": "2026-01-01T00:00:00Z"})
		out, err := json.Marshal(m)
		require.NoError(t, err)
		return out
	})
	rec := importArchive(h.F, archive, t.TempDir(), "squad2")
	assert.NotEqual(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "is no conversation")
	id, err := db.AgentIDForConv(db.ChatImportedOperator)
	require.NoError(t, err)
	assert.Empty(t, id)
}
