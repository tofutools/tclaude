package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Scenario: one message alone comes at once and whole. Three that come within the gap
// are one summary, after it: each is a line, delivered, and not read.
func TestNoticeGap_OneAloneThenASummary(t *testing.T) {
	g := newGapFlow(t)
	first := g.Send("first")
	got := g.Notices()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "text of first")
	assert.False(t, g.Message(first).ReadAt.IsZero())
	g.Took(first)

	ids := []int64{g.Send("two"), g.Send("three"), g.Send("four")}
	require.Len(t, g.Notices(), 1, "within the gap nothing comes")
	for _, id := range ids {
		assert.True(t, g.Message(id).DeliveredAt.IsZero())
	}
	g.Pass(5 * time.Second)
	got = g.Notices()
	require.Len(t, got, 2)
	summary := got[1]
	t.Logf("a summary as the agent sees it:\n%s", summary)
	assert.Contains(t, summary, fmt.Sprintf("[system: 3 messages wait for you (#%d to #%d), oldest first", ids[0], ids[2]))
	last := -1
	for i, id := range ids {
		line := strings.Index(summary, fmt.Sprintf("\n  #%d  ", id))
		assert.Greater(t, line, last, "oldest first")
		last = line
		assert.Contains(t, summary, fmt.Sprintf("in team: \"%s\"  → tclaude agent inbox read %d", []string{"two", "three", "four"}[i], id))
		assert.False(t, g.Message(id).DeliveredAt.IsZero())
		assert.True(t, g.Message(id).ReadAt.IsZero(), "listed is not read")
	}
	assert.NotContains(t, summary, "text of")

	g.Took(ids[2])
	g.Pass(time.Minute)
	assert.Len(t, g.Notices(), 2, "each came once")
}

// Scenario: the agent works and has not taken the last notice. What comes waits, except
// the operator's own message; a harness that marks what it takes gets up to ten
// minutes.
func TestNoticeGap_WaitsUntilTheLastWasTaken(t *testing.T) {
	g := newGapFlow(t)
	g.Took(g.Send("first")) // it marks
	g.Pass(5 * time.Second)
	second := g.Send("second")
	require.Len(t, g.Notices(), 2)
	g.Send("third")
	g.Pass(5 * time.Minute)
	require.Len(t, g.Notices(), 2, "the second is not taken yet")

	operator := g.SendAsOperator("stop")
	got := g.Notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], fmt.Sprintf("#%d from the human operator", operator))
	g.Send("fourth")
	g.Pass(time.Minute)
	require.Len(t, g.Notices(), 3)

	g.Took(second)
	g.Pass(5 * time.Second)
	require.Len(t, g.Notices(), 3, "an older number is not the last one")
	g.Took(operator)
	g.Pass(5 * time.Second)
	got = g.Notices()
	require.Len(t, got, 4)
	assert.Contains(t, got[3], "[system: 2 messages wait for you")

	// The mark never comes.
	g.Send("fifth")
	g.Pass(9 * time.Minute)
	require.Len(t, g.Notices(), 4)
	g.Pass(2 * time.Minute)
	assert.Len(t, g.Notices(), 5)
}

// Scenario: a harness that never says that it took one waits a minute at most, and not
// at all when the agent is idle.
func TestNoticeGap_HarnessWithoutTheMark(t *testing.T) {
	g := newGapFlow(t)
	g.Send("first")
	g.Send("second")
	g.Pass(50 * time.Second)
	require.Len(t, g.Notices(), 1)
	g.Pass(15 * time.Second)
	require.Len(t, g.Notices(), 2)

	g.Send("third")
	g.Pass(10 * time.Second)
	require.Len(t, g.Notices(), 2)
	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.Pass(5 * time.Second)
	assert.Len(t, g.Notices(), 3)
}

// Scenario: an agent has two queues, one of its own and one of its conversation. Mail
// in both at the same moment is one notice, and the other one waits.
func TestNoticeGap_TwoQueuesShareIt(t *testing.T) {
	g := newGapFlow(t)
	_, err := db.InsertAgentMessage(&db.AgentMessage{ToConv: urRecipient, Subject: "of the agent", Body: "a"})
	require.NoError(t, err)
	_, err = db.InsertAgentMessage(&db.AgentMessage{ToConv: urRecipient, Subject: "of the conversation", Body: "b", PinGen: true})
	require.NoError(t, err)
	agentd.EnqueueDeliveryForTest(urRecipient)
	agentd.WaitForBackgroundForTest()
	require.Len(t, g.Notices(), 1)
	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.Pass(5 * time.Second)
	got := g.Notices()
	require.Len(t, got, 2)
	both := got[0] + got[1]
	assert.Equal(t, 1, strings.Count(both, "of the agent"))
	assert.Equal(t, 1, strings.Count(both, "of the conversation"))
}

// Scenario: the daemon stops while messages wait. The next one sends them, and keeps
// to the gap that was running.
func TestNoticeGap_RestartKeepsWhatWaits(t *testing.T) {
	g := newGapFlow(t)
	stop := func() {
		g.Mu.Lock()
		g.Later = nil // the timers are gone with the daemon
		g.Mu.Unlock()
	}
	first := g.Send("first")
	g.Send("second")
	g.Send("third")
	require.Len(t, g.Notices(), 1)
	g.Took(first)
	stop()
	agentd.ForgetDeliveryStateForTest()
	agentd.RunReaperTickForTest(time.Now())
	agentd.WaitForBackgroundForTest()
	require.Len(t, g.Notices(), 1, "the gap was stored")
	g.Pass(5 * time.Second)
	got := g.Notices()
	require.Len(t, got, 2)
	assert.Contains(t, got[1], "[system: 2 messages wait for you")
}

// Scenario: the operator writes within the gap after a notice that is not taken. It
// waits for the gap only.
func TestNoticeGap_OperatorWaitsForTheGapOnly(t *testing.T) {
	g := newGapFlow(t)
	g.Took(g.Send("first"))
	g.Pass(5 * time.Second)
	g.Send("second")
	g.Send("third")
	g.SendAsOperator("stop")
	require.Len(t, g.Notices(), 2)
	g.Pass(7 * time.Second)
	got := g.Notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "text of stop")
}

// Scenario: the agent goes offline while messages wait for the gap. They came while it
// was online, so they come when it is back.
func TestNoticeGap_OfflineWhileItWaits(t *testing.T) {
	g := newGapFlow(t)
	g.Send("first")
	second := g.Send("second")
	g.SetSessionStatus(urRecipient, session.StatusAwaitingPermission)
	ids := []int64{second, g.Send("third")}
	g.MarkOffline(urTmux)
	g.Pass(2 * time.Minute)
	require.Len(t, g.Notices(), 1)
	for _, id := range ids {
		assert.True(t, g.Message(id).NudgeDiscardedAt.IsZero())
	}
	g.HaveAliveSession(urRecipient, urLabel, urTmux, g.TestCwd("work"))
	agentd.ForgetDeliveryStateForTest()
	agentd.RunReaperTickForTest(time.Now())
	agentd.WaitForBackgroundForTest()
	got := g.Notices()
	require.Len(t, got, 2)
	assert.Contains(t, got[1], "[system: 2 messages wait for you")
}

// Scenario: a message is read while it waits. The others are not held up.
func TestNoticeGap_ReadWhileItWaits(t *testing.T) {
	g := newGapFlow(t)
	g.Send("first")
	second := g.Send("second")
	g.Send("third")
	g.Send("fourth")
	require.NoError(t, db.MarkAgentMessageRead(second))
	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.Pass(5 * time.Second)
	got := g.Notices()
	require.Len(t, got, 2)
	assert.Contains(t, got[1], "[system: 2 messages wait for you")
	assert.NotContains(t, got[1], `"second"`)
}

// Scenario: what waited for an agent that was offline is one summary when it is back.
func TestNoticeGap_OfflineAgentComesBack(t *testing.T) {
	g := newGapFlow(t)
	g.MarkOffline(urTmux)
	for i := range 13 {
		_, err := db.InsertAgentMessage(&db.AgentMessage{FromConv: urSender, ToConv: urRecipient, Subject: fmt.Sprintf("job %d", i), Body: "x"})
		require.NoError(t, err)
	}
	agentd.EnqueueDeliveryForTest(urRecipient)
	agentd.WaitForBackgroundForTest()
	require.Empty(t, g.Notices())
	assert.Zero(t, g.Timers(), "nothing looks after an agent that is offline")

	g.HaveAliveSession(urRecipient, urLabel, urTmux, g.TestCwd("work"))
	agentd.EnqueueDeliveryForTest(urRecipient)
	agentd.WaitForBackgroundForTest()
	got := g.Notices()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "[system: 13 messages wait for you")
	assert.Contains(t, got[0], `"job 9"`)
	assert.NotContains(t, got[0], `"job 10"`)
	assert.Contains(t, got[0], "\n  … and 3 more, the newest ")
	g.Pass(2 * time.Minute)
	assert.Len(t, g.Notices(), 1)
}

// Scenario: the setting 0 sends each message at once, as before.
func TestNoticeGap_SwitchedOff(t *testing.T) {
	g := newGapFlow(t)
	t.Cleanup(agentd.SetNoticeGapForTest(0))
	for _, text := range []string{"one", "two", "three"} {
		g.Send(text)
	}
	got := g.Notices()
	require.Len(t, got, 3)
	for i, text := range []string{"one", "two", "three"} {
		assert.Contains(t, got[i], "text of "+text)
	}
}

// Scenario: startup context after a compaction goes at once and with its own text, and
// a notice does not come within the gap after it.
func TestNoticeGap_StartupContextGoesAtOnce(t *testing.T) {
	g := newGapFlow(t)
	g.Send("first")
	_, err := db.InsertAgentMessage(&db.AgentMessage{ToConv: urRecipient, Subject: db.ReinjectedAfterCompactSubject, Body: "who you are"})
	require.NoError(t, err)
	g.Send("clone handoff") // only its name is one
	got := g.Notices()
	require.Len(t, got, 2)
	assert.Contains(t, got[1], "who you are")
	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.Pass(5 * time.Second)
	got = g.Notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "text of clone handoff")
}

// Scenario: a handoff that the agent has not taken yet holds back the rest, too.
func TestNoticeGap_WaitsForAHandoffToBeTaken(t *testing.T) {
	g := newGapFlow(t)
	g.Took(g.Send("first"))
	g.Pass(5 * time.Second)
	id, err := db.InsertAgentMessage(&db.AgentMessage{ToConv: urRecipient, Subject: db.ReincarnationHandoffSubject, Body: "go on with this"})
	require.NoError(t, err)
	agentd.EnqueueDeliveryForTest(urRecipient)
	agentd.WaitForBackgroundForTest()
	g.Send("second")
	g.Pass(5 * time.Minute)
	require.Len(t, g.Notices(), 2)
	g.Took(id)
	g.Pass(5 * time.Second)
	assert.Len(t, g.Notices(), 3)
}

// Scenario: a summary says how many the agent was told of before and has not read.
func TestNoticeGap_SummaryCountsOlderUnread(t *testing.T) {
	g := newGapFlow(t)
	g.Took(g.Send("first"))
	g.Send("second")
	g.Send("third")
	g.Pass(5 * time.Second)
	g.Send("fourth")
	g.Send("fifth")
	g.Pass(2 * time.Minute)
	got := g.Notices()
	require.Len(t, got, 2, "the harness has marked before: the summary is not taken yet")
	assert.NotContains(t, got[1], "older unread")
	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.Pass(5 * time.Second)
	got = g.Notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "oldest first, and 2 older unread; ")
}

// Scenario: a standing order waits for an agent at rest, before newer mail.
func TestNoticeGap_StandingOrderGoesByAge(t *testing.T) {
	g := newGapFlow(t)
	g.Took(g.Send("first"))
	_, err := db.InsertAgentMessage(&db.AgentMessage{ToConv: urRecipient, Subject: "[standing-order:1] tests", Body: "run the tests"})
	require.NoError(t, err)
	g.Send("second")
	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.Pass(5 * time.Second)
	got := g.Notices()
	require.Len(t, got, 2)
	assert.Contains(t, got[1], "run the tests")
	g.Pass(5 * time.Second)
	got = g.Notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "text of second")
}

// Scenario: only a new message leads to a new notice, and a notice is no message:
// neither a summary nor a reminder is stored, listed or counted.
func TestNoticeGap_NoNoticeWithoutANewMessage(t *testing.T) {
	g := newGapFlow(t)
	g.Took(g.Send("first"))
	g.Send("two")
	g.Send("three")
	g.Send("four")
	state := func() string {
		t.Helper()
		d, err := db.Open()
		require.NoError(t, err)
		var rows, unread int
		require.NoError(t, d.QueryRow(`SELECT COUNT(*), COUNT(*) FILTER (WHERE read_at IS NULL) FROM agent_messages`).Scan(&rows, &unread))
		rec := testharness.Serve(g.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodGet, "/v1/inbox/status", nil), urRecipient))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			Waiting []struct {
				Messages []int64 `json:"messages"`
			} `json:"waiting"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return fmt.Sprintf("%d %d %v", rows, unread, out.Waiting)
	}
	before := state()
	g.Pass(5 * time.Second)
	require.Len(t, g.Notices(), 2)
	assert.Equal(t, before, state(), "after a summary")

	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.Pass(10 * time.Minute)
	require.Len(t, g.Notices(), 2, "nothing new, so nothing is said")
	assert.Zero(t, g.Timers())

	g.Mu.Lock()
	now := g.Now
	g.Mu.Unlock()
	agentd.RunUnreadReminderTickForTest(now.Add(time.Minute), agentd.NewUnreadReminderStateForTest())
	got := g.Notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "[system: reminder — still unread: 3 messages wait for you")
	g.Pass(time.Minute)
	assert.Len(t, g.Notices(), 3)
	assert.Equal(t, before, state(), "after a reminder")
}

// Scenario: the operator writes several times to an agent that has not taken their first
// message. The rest is one summary when it was.
func TestNoticeGap_SeveralFromTheOperator(t *testing.T) {
	g := newGapFlow(t)
	g.Took(g.Send("first"))
	g.Pass(5 * time.Second)
	one := g.SendAsOperator("one")
	require.Len(t, g.Notices(), 2)
	g.SendAsOperator("two")
	g.Pass(5 * time.Second)
	g.SendAsOperator("three")
	g.Pass(time.Minute)
	require.Len(t, g.Notices(), 2)
	g.Took(one)
	g.Pass(5 * time.Second)
	got := g.Notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "[system: 2 messages wait for you")
	assert.Contains(t, got[2], "the operator: \"two\"")
}

// Scenario: three messages come while the agent is offline. When it is back they are one
// summary, once: a second start without new mail says nothing.
func TestNoticeGap_MailWhileOffline(t *testing.T) {
	g := newGapFlow(t)
	start := func() {
		t.Helper()
		g.HaveAliveSession(urRecipient, urLabel, urTmux, g.TestCwd("work"))
		agentd.ForgetDeliveryStateForTest()
		agentd.RunReaperTickForTest(time.Now())
		agentd.WaitForBackgroundForTest()
	}
	g.MarkOffline(urTmux)
	for _, text := range []string{"one", "two", "three"} {
		m := g.Message(g.Send(text))
		assert.True(t, m.NudgeDiscardedAt.IsZero())
		assert.True(t, m.DeliveredAt.IsZero())
		assert.Zero(t, m.NudgeAttempts, "nothing is tried")
	}
	require.Empty(t, g.Notices())
	assert.Zero(t, g.Timers())

	start()
	got := g.Notices()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "[system: 3 messages wait for you")
	g.MarkOffline(urTmux)
	start()
	g.Pass(time.Minute)
	assert.Len(t, g.Notices(), 1)
}

// Scenario: an agent starts with mail. It is told when its harness has reported for the
// first time, as what is typed before may be lost; or after 30 seconds.
func TestNoticeGap_WaitsForAHarnessThatStarts(t *testing.T) {
	for _, reports := range []bool{true, false} {
		t.Run(fmt.Sprintf("reports=%t", reports), func(t *testing.T) {
			g := newGapFlow(t)
			t.Cleanup(agentd.SetNoticeStartMaxForTest(30 * time.Second))
			g.MarkOffline(urTmux)
			g.Send("one")
			g.Send("two")
			g.HaveAliveSession(urRecipient, urLabel, urTmux, g.TestCwd("work"))
			agentd.ForgetDeliveryStateForTest()
			agentd.RunReaperTickForTest(time.Now())
			agentd.WaitForBackgroundForTest()
			g.Pass(10 * time.Second)
			require.Empty(t, g.Notices())
			if reports {
				g.Mu.Lock()
				now := g.Now
				g.Mu.Unlock()
				require.NoError(t, db.UpdateSessionLastHook(urLabel, now))
				g.Pass(5 * time.Second)
			} else {
				g.Pass(25 * time.Second)
			}
			got := g.Notices()
			require.Len(t, got, 1)
			assert.Contains(t, got[0], "[system: 2 messages wait for you")
		})
	}
}

// Scenario: messages wait for an agent that cannot run tclaude. A summary would name what it
// cannot read, so it gets one after the other, whole, and also a long one.
func TestNoticeGap_WhoCannotReadTheInboxGetsEachText(t *testing.T) {
	g := newGapFlow(t)
	sess, err := db.FindSessionByConvID(urRecipient)
	require.NoError(t, err)
	sess.HarnessBuiltinMode, sess.ApprovalPolicy = "off", "dontAsk"
	require.NoError(t, db.SaveSession(sess))
	first := g.Send("first")
	g.Took(first)
	long := strings.Repeat("a long way ", 500) + "to the end"
	two := g.Send("two")
	three, err := db.InsertAgentMessage(&db.AgentMessage{FromConv: urSender, ToConv: urRecipient, Subject: "three", Body: long})
	require.NoError(t, err)
	g.Pass(5 * time.Second)
	got := g.Notices()
	require.Len(t, got, 2)
	assert.Contains(t, got[1], "text of two")
	g.Took(two)
	g.Pass(5 * time.Second)
	got = g.Notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "to the end")
	assert.False(t, g.Message(three).ReadAt.IsZero())
	g.Took(three)
	g.Pass(time.Minute)
	assert.Len(t, g.Notices(), 3, "each came once")
}
