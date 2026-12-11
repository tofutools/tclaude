package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// An inline message is typed into the recipient's pane. When the harness
// swallows it, it never reaches the transcript. These flows pin how delivery
// notices that through the transcript the daemon follows, types the message
// again at most twice, and otherwise leaves it unread instead of letting a
// later message sweep it processed.

type landingFlow struct {
	f          *testharness.Flow
	clock      *agentd.NudgeLandingClock
	sender     string
	recipient  string
	label      string
	tmux       string
	cwd        string
	transcript string
}

func newLandingFlow(t *testing.T, prefix string, recipientHarness string) *landingFlow {
	t.Helper()
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	lf := &landingFlow{
		f:         newFlow(t),
		clock:     agentd.UseManualNudgeLandingClockForTest(t),
		sender:    prefix + "-send-bbbb-cccc-000000000001",
		recipient: prefix + "-recv-bbbb-cccc-000000000002",
		label:     "spwn-" + prefix + "-r",
		tmux:      "tclaude-" + prefix + "-r",
	}
	f := lf.f
	f.HaveGroup("team")
	f.HaveConvWithTitle(lf.sender, "stewie")
	f.HaveMember("team", lf.sender)
	lf.cwd = f.TestCwd("work-" + prefix)
	f.HaveAliveSession(lf.recipient, lf.label, lf.tmux, lf.cwd)
	lf.transcript = filepath.Join(testutil.CanonicalTempDir(t), lf.recipient+".jsonl")
	require.NoError(t, os.WriteFile(lf.transcript, []byte(`{"type":"user","message":{"role":"user","content":"hello"}}`+"\n"), 0o600))
	require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{
		ConvID:      lf.recipient,
		CustomTitle: "lead",
		FullPath:    lf.transcript,
		IndexedAt:   time.Now(),
	}))
	f.HaveMember("team", lf.recipient)
	// The recipient's turn is over: the state a lost message was seen in.
	row, err := db.FindSessionByConvID(lf.recipient)
	require.NoError(t, err)
	row.Status = session.StatusIdle
	if recipientHarness != "" {
		row.Harness = recipientHarness
	}
	require.NoError(t, db.SaveSession(row))
	return lf
}

func (lf *landingFlow) send(t *testing.T, body string) int64 {
	t.Helper()
	rec := postMessage(t, lf.f, lf.sender, map[string]any{"to": lf.recipient, "body": body})
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	id := decodeSend(t, rec).ID
	agentd.WaitForBackgroundForTest()
	lf.f.AssertSentContains(lf.tmux+":0.0", marker(id), 10*time.Second)
	return id
}

func marker(id int64) string { return fmt.Sprintf("[system: new agent message #%d", id) }

// typed counts how many times message id was typed into the recipient pane.
func (lf *landingFlow) typed(id int64) int {
	n := 0
	for _, sk := range lf.f.World.Tmux.Sent() {
		if strings.Contains(sk.Text, marker(id)+";") || strings.Contains(sk.Text, marker(id)+" ") {
			n++
		}
	}
	return n
}

// lands appends message id to the transcript the way Claude Code records a
// submitted prompt, wrapped in surrounding text as a harness may do.
func (lf *landingFlow) lands(t *testing.T, id int64) {
	t.Helper()
	line, err := json.Marshal(map[string]any{
		"type":    "user",
		"message": map[string]any{"role": "user", "content": "queued:\n" + marker(id) + "; delivery: inline] body"},
	})
	require.NoError(t, err)
	fh, err := os.OpenFile(lf.transcript, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = fh.Write(append(line, '\n'))
	require.NoError(t, err)
	require.NoError(t, fh.Close())
}

func (lf *landingFlow) message(t *testing.T, id int64) *db.AgentMessage {
	t.Helper()
	m, err := db.GetAgentMessage(id)
	require.NoError(t, err)
	return m
}

func TestMailLanding_SwallowedThenRecoveredOnFirstRetry(t *testing.T) {
	lf := newLandingFlow(t, "mld1", "")
	id := lf.send(t, "first")

	m := lf.message(t, id)
	assert.False(t, m.DeliveredAt.IsZero(), "typed")
	assert.True(t, m.ReadAt.IsZero(), "not read until it shows up in the transcript")

	lf.clock.Advance(10 * time.Second)
	assert.Equal(t, 2, lf.typed(id), "not in the transcript after 10s: typed again")

	lf.lands(t, id)
	lf.clock.Advance(10 * time.Second)
	assert.Equal(t, 2, lf.typed(id), "arrived on the retry: no third typing")
	assert.False(t, lf.message(t, id).ReadAt.IsZero(), "read once it is in the transcript")
	assert.Zero(t, lf.clock.Pending(), "the watch is over")
}

func TestMailLanding_SwallowedEveryTimeStopsAfterTwoRetriesUnread(t *testing.T) {
	lf := newLandingFlow(t, "mld2", "")
	id := lf.send(t, "lost")

	for i := 0; i < 5; i++ {
		lf.clock.Advance(10 * time.Second)
	}
	assert.Equal(t, 3, lf.typed(id), "the first typing plus exactly two retries")
	assert.Zero(t, lf.clock.Pending(), "no further checks: never a loop")
	m := lf.message(t, id)
	assert.True(t, m.ReadAt.IsZero(), "left unread for the inbox")
	assert.True(t, m.ProcessedAt.IsZero())

	// A later message arrives and its turn runs to the end. Neither its
	// start nor its Stop may sweep the lost message processed.
	next := lf.send(t, "next")
	lf.lands(t, next)
	apply := func(in session.HookCallbackInput) {
		t.Helper()
		require.NoError(t, session.ApplyHook(in, lf.label), "ApplyHook(%s)", in.HookEventName)
	}
	apply(session.HookCallbackInput{HookEventName: "UserPromptSubmit", ConvID: lf.recipient, Cwd: lf.cwd,
		Prompt: marker(next) + "; delivery: inline] next"})
	apply(session.HookCallbackInput{HookEventName: "Stop", ConvID: lf.recipient, Cwd: lf.cwd})
	assert.False(t, lf.message(t, next).ProcessedAt.IsZero(), "the message that ran is processed")
	m = lf.message(t, id)
	assert.True(t, m.ProcessedAt.IsZero(), "the lost message is not swept processed")
	assert.True(t, m.ReadAt.IsZero(), "and stays unread")
}

func TestMailLanding_SlowTranscriptIsNotRetried(t *testing.T) {
	lf := newLandingFlow(t, "mld3", "")
	id := lf.send(t, "slow")

	lf.clock.Advance(9 * time.Second)
	lf.lands(t, id)
	lf.clock.Advance(1 * time.Second)
	assert.Equal(t, 1, lf.typed(id), "it showed up at 9s: no retry")
	assert.False(t, lf.message(t, id).ReadAt.IsZero())
	assert.Zero(t, lf.clock.Pending())
}

func TestMailLanding_HarnessWithoutFollowedTranscriptUnchanged(t *testing.T) {
	lf := newLandingFlow(t, "mld4", harness.GeminiName)
	id := lf.send(t, "gemini")

	assert.False(t, lf.message(t, id).ReadAt.IsZero(), "read on typing, as before")
	assert.Zero(t, lf.clock.Pending(), "no landing check")
	lf.clock.Advance(30 * time.Second)
	assert.Equal(t, 1, lf.typed(id))
}
