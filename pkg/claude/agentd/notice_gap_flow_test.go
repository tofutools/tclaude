package agentd_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/testharness"
)

// gapFlow is a sender and a working recipient, with a clock that the test moves.
type gapFlow struct {
	*testharness.Flow
	t     *testing.T
	mu    sync.Mutex
	now   time.Time
	later []gapTimer
}

type gapTimer struct {
	at  time.Time
	run func()
}

func newGapFlow(t *testing.T) *gapFlow {
	t.Helper()
	g := &gapFlow{Flow: newFlow(t), t: t}
	g.HaveGroup("team")
	g.HaveConvWithTitle(urSender, "po-coordinator")
	g.HaveMember("team", urSender)
	g.HaveMember("team", urRecipient)
	g.HaveAliveSession(urRecipient, urLabel, urTmux, g.TestCwd("work"))
	g.SetSessionStatus(urRecipient, session.StatusWorking)
	g.now = time.Now() // after the session was started
	t.Cleanup(agentd.SetNoticeGapForTest(3 * time.Second))
	t.Cleanup(agentd.SetNoticeClockForTest(func() time.Time {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.now
	}, func(d time.Duration, f func()) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.later = append(g.later, gapTimer{g.now.Add(d), f})
	}))
	t.Cleanup(agentd.WaitForBackgroundForTest)
	return g
}

// pass moves the clock second by second, and runs what is due.
func (g *gapFlow) pass(d time.Duration) {
	g.t.Helper()
	for ; d > 0; d -= time.Second {
		g.mu.Lock()
		g.now = g.now.Add(time.Second)
		var due []func()
		var rest []gapTimer
		for _, x := range g.later {
			if x.at.After(g.now) {
				rest = append(rest, x)
			} else {
				due = append(due, x.run)
			}
		}
		g.later = rest
		g.mu.Unlock()
		for _, run := range due {
			run()
		}
		agentd.WaitForBackgroundForTest()
	}
}

func (g *gapFlow) timers() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.later)
}

func (g *gapFlow) send(text string) int64 {
	g.t.Helper()
	rec := postMessage(g.t, g.Flow, urSender, map[string]any{"to": urRecipient, "subject": text, "body": "text of " + text})
	require.Equal(g.t, http.StatusOK, rec.Code, rec.Body.String())
	var out sendRespView
	require.NoError(g.t, json.Unmarshal(rec.Body.Bytes(), &out))
	agentd.WaitForBackgroundForTest()
	return out.ID
}

func (g *gapFlow) sendAsOperator(text string) int64 {
	g.t.Helper()
	id, err := db.InsertAgentMessage(&db.AgentMessage{ToConv: urRecipient, Subject: text, Body: "text of " + text, OperatorAuthored: true})
	require.NoError(g.t, err)
	agentd.EnqueueDeliveryForTest(urRecipient)
	agentd.WaitForBackgroundForTest()
	return id
}

// notices are what the agent got, oldest first.
func (g *gapFlow) notices() []string {
	var out []string
	for _, sk := range g.World.Tmux.Sent() {
		if sk.Target == urTarget && strings.Contains(sk.Text, "[system: ") {
			out = append(out, sk.Text)
		}
	}
	return out
}

// took is the prompt hook of the harness, which gives the notice to the model.
func (g *gapFlow) took(ids ...int64) {
	g.t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	require.NoError(g.t, db.MarkAgentNoticeTaken(urRecipient, ids, g.now))
}

func (g *gapFlow) message(id int64) *db.AgentMessage {
	g.t.Helper()
	m, err := db.GetAgentMessage(id)
	require.NoError(g.t, err)
	require.NotNil(g.t, m)
	return m
}

// Scenario: one message alone comes at once and whole. Three that come within the gap
// are one summary, after it: each is a line, delivered, and not read.
func TestNoticeGap_OneAloneThenASummary(t *testing.T) {
	g := newGapFlow(t)
	first := g.send("first")
	got := g.notices()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "text of first")
	assert.False(t, g.message(first).ReadAt.IsZero())
	g.took(first)

	ids := []int64{g.send("two"), g.send("three"), g.send("four")}
	require.Len(t, g.notices(), 1, "within the gap nothing comes")
	for _, id := range ids {
		assert.True(t, g.message(id).DeliveredAt.IsZero())
	}
	g.pass(5 * time.Second)
	got = g.notices()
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
		assert.False(t, g.message(id).DeliveredAt.IsZero())
		assert.True(t, g.message(id).ReadAt.IsZero(), "listed is not read")
	}
	assert.NotContains(t, summary, "text of")

	g.took(ids[2])
	g.pass(time.Minute)
	assert.Len(t, g.notices(), 2, "each came once")
}

// Scenario: the agent works and has not taken the last notice. What comes waits, except
// the operator's own message; a harness that marks what it takes gets up to ten
// minutes.
func TestNoticeGap_WaitsUntilTheLastWasTaken(t *testing.T) {
	g := newGapFlow(t)
	g.took(g.send("first")) // it marks
	g.pass(5 * time.Second)
	second := g.send("second")
	require.Len(t, g.notices(), 2)
	g.send("third")
	g.pass(5 * time.Minute)
	require.Len(t, g.notices(), 2, "the second is not taken yet")

	operator := g.sendAsOperator("stop")
	got := g.notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], fmt.Sprintf("#%d from the human operator", operator))
	g.send("fourth")
	g.pass(time.Minute)
	require.Len(t, g.notices(), 3)

	g.took(second)
	g.pass(5 * time.Second)
	require.Len(t, g.notices(), 3, "an older number is not the last one")
	g.took(operator)
	g.pass(5 * time.Second)
	got = g.notices()
	require.Len(t, got, 4)
	assert.Contains(t, got[3], "[system: 2 messages wait for you")

	// The mark never comes.
	g.send("fifth")
	g.pass(9 * time.Minute)
	require.Len(t, g.notices(), 4)
	g.pass(2 * time.Minute)
	assert.Len(t, g.notices(), 5)
}

// Scenario: a harness that never says that it took one waits a minute at most, and not
// at all when the agent is idle.
func TestNoticeGap_HarnessWithoutTheMark(t *testing.T) {
	g := newGapFlow(t)
	g.send("first")
	g.send("second")
	g.pass(50 * time.Second)
	require.Len(t, g.notices(), 1)
	g.pass(15 * time.Second)
	require.Len(t, g.notices(), 2)

	g.send("third")
	g.pass(10 * time.Second)
	require.Len(t, g.notices(), 2)
	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.pass(5 * time.Second)
	assert.Len(t, g.notices(), 3)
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
	require.Len(t, g.notices(), 1)
	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.pass(5 * time.Second)
	got := g.notices()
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
		g.mu.Lock()
		g.later = nil // the timers are gone with the daemon
		g.mu.Unlock()
	}
	first := g.send("first")
	g.send("second")
	g.send("third")
	require.Len(t, g.notices(), 1)
	g.took(first)
	stop()
	agentd.ForgetDeliveryStateForTest()
	agentd.RunReaperTickForTest(time.Now())
	agentd.WaitForBackgroundForTest()
	require.Len(t, g.notices(), 1, "the gap was stored")
	g.pass(5 * time.Second)
	got := g.notices()
	require.Len(t, got, 2)
	assert.Contains(t, got[1], "[system: 2 messages wait for you")
}

// Scenario: the operator writes within the gap after a notice that is not taken. It
// waits for the gap only.
func TestNoticeGap_OperatorWaitsForTheGapOnly(t *testing.T) {
	g := newGapFlow(t)
	g.took(g.send("first"))
	g.pass(5 * time.Second)
	g.send("second")
	g.send("third")
	g.sendAsOperator("stop")
	require.Len(t, g.notices(), 2)
	g.pass(7 * time.Second)
	got := g.notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "text of stop")
}

// Scenario: the agent goes offline while messages wait for the gap. They came while it
// was online, so they come when it is back.
func TestNoticeGap_OfflineWhileItWaits(t *testing.T) {
	g := newGapFlow(t)
	g.send("first")
	second := g.send("second")
	g.SetSessionStatus(urRecipient, session.StatusAwaitingPermission)
	ids := []int64{second, g.send("third")}
	g.MarkOffline(urTmux)
	g.pass(2 * time.Minute)
	require.Len(t, g.notices(), 1)
	for _, id := range ids {
		assert.True(t, g.message(id).NudgeDiscardedAt.IsZero())
	}
	g.HaveAliveSession(urRecipient, urLabel, urTmux, g.TestCwd("work"))
	agentd.ForgetDeliveryStateForTest()
	agentd.RunReaperTickForTest(time.Now())
	agentd.WaitForBackgroundForTest()
	got := g.notices()
	require.Len(t, got, 2)
	assert.Contains(t, got[1], "[system: 2 messages wait for you")
}

// Scenario: a message is read while it waits. The others are not held up.
func TestNoticeGap_ReadWhileItWaits(t *testing.T) {
	g := newGapFlow(t)
	g.send("first")
	second := g.send("second")
	g.send("third")
	g.send("fourth")
	require.NoError(t, db.MarkAgentMessageRead(second))
	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.pass(5 * time.Second)
	got := g.notices()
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
	require.Empty(t, g.notices())
	assert.Zero(t, g.timers(), "nothing looks after an agent that is offline")

	g.HaveAliveSession(urRecipient, urLabel, urTmux, g.TestCwd("work"))
	agentd.EnqueueDeliveryForTest(urRecipient)
	agentd.WaitForBackgroundForTest()
	got := g.notices()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "[system: 13 messages wait for you")
	assert.Contains(t, got[0], `"job 9"`)
	assert.NotContains(t, got[0], `"job 10"`)
	assert.Contains(t, got[0], "\n  … and 3 more, the newest ")
	g.pass(2 * time.Minute)
	assert.Len(t, g.notices(), 1)
}

// Scenario: the setting 0 sends each message at once, as before.
func TestNoticeGap_SwitchedOff(t *testing.T) {
	g := newGapFlow(t)
	t.Cleanup(agentd.SetNoticeGapForTest(0))
	for _, text := range []string{"one", "two", "three"} {
		g.send(text)
	}
	got := g.notices()
	require.Len(t, got, 3)
	for i, text := range []string{"one", "two", "three"} {
		assert.Contains(t, got[i], "text of "+text)
	}
}

// Scenario: startup context after a compaction goes at once and with its own text, and
// a notice does not come within the gap after it.
func TestNoticeGap_StartupContextGoesAtOnce(t *testing.T) {
	g := newGapFlow(t)
	g.send("first")
	_, err := db.InsertAgentMessage(&db.AgentMessage{ToConv: urRecipient, Subject: db.ReinjectedAfterCompactSubject, Body: "who you are"})
	require.NoError(t, err)
	g.send("clone handoff") // only its name is one
	got := g.notices()
	require.Len(t, got, 2)
	assert.Contains(t, got[1], "who you are")
	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.pass(5 * time.Second)
	got = g.notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "text of clone handoff")
}

// Scenario: a handoff that the agent has not taken yet holds back the rest, too.
func TestNoticeGap_WaitsForAHandoffToBeTaken(t *testing.T) {
	g := newGapFlow(t)
	g.took(g.send("first"))
	g.pass(5 * time.Second)
	id, err := db.InsertAgentMessage(&db.AgentMessage{ToConv: urRecipient, Subject: db.ReincarnationHandoffSubject, Body: "go on with this"})
	require.NoError(t, err)
	agentd.EnqueueDeliveryForTest(urRecipient)
	agentd.WaitForBackgroundForTest()
	g.send("second")
	g.pass(5 * time.Minute)
	require.Len(t, g.notices(), 2)
	g.took(id)
	g.pass(5 * time.Second)
	assert.Len(t, g.notices(), 3)
}

// Scenario: a summary says how many the agent was told of before and has not read.
func TestNoticeGap_SummaryCountsOlderUnread(t *testing.T) {
	g := newGapFlow(t)
	g.took(g.send("first"))
	g.send("second")
	g.send("third")
	g.pass(5 * time.Second)
	g.send("fourth")
	g.send("fifth")
	g.pass(2 * time.Minute)
	got := g.notices()
	require.Len(t, got, 2, "the harness has marked before: the summary is not taken yet")
	assert.NotContains(t, got[1], "older unread")
	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.pass(5 * time.Second)
	got = g.notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "oldest first, and 2 older unread; ")
}

// Scenario: a standing order waits for an agent at rest, before newer mail.
func TestNoticeGap_StandingOrderGoesByAge(t *testing.T) {
	g := newGapFlow(t)
	g.took(g.send("first"))
	_, err := db.InsertAgentMessage(&db.AgentMessage{ToConv: urRecipient, Subject: "[standing-order:1] tests", Body: "run the tests"})
	require.NoError(t, err)
	g.send("second")
	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.pass(5 * time.Second)
	got := g.notices()
	require.Len(t, got, 2)
	assert.Contains(t, got[1], "run the tests")
	g.pass(5 * time.Second)
	got = g.notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "text of second")
}

// Scenario: only a new message leads to a new notice, and a notice is no message:
// neither a summary nor a reminder is stored, listed or counted.
func TestNoticeGap_NoNoticeWithoutANewMessage(t *testing.T) {
	g := newGapFlow(t)
	g.took(g.send("first"))
	g.send("two")
	g.send("three")
	g.send("four")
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
	g.pass(5 * time.Second)
	require.Len(t, g.notices(), 2)
	assert.Equal(t, before, state(), "after a summary")

	g.SetSessionStatus(urRecipient, session.StatusIdle)
	g.pass(10 * time.Minute)
	require.Len(t, g.notices(), 2, "nothing new, so nothing is said")
	assert.Zero(t, g.timers())

	g.mu.Lock()
	now := g.now
	g.mu.Unlock()
	agentd.RunUnreadReminderTickForTest(now.Add(time.Minute), agentd.NewUnreadReminderStateForTest())
	got := g.notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "[system: reminder — still unread: 3 messages wait for you")
	g.pass(time.Minute)
	assert.Len(t, g.notices(), 3)
	assert.Equal(t, before, state(), "after a reminder")
}

// Scenario: the operator writes several times to an agent that has not taken their first
// message. The rest is one summary when it was.
func TestNoticeGap_SeveralFromTheOperator(t *testing.T) {
	g := newGapFlow(t)
	g.took(g.send("first"))
	g.pass(5 * time.Second)
	one := g.sendAsOperator("one")
	require.Len(t, g.notices(), 2)
	g.sendAsOperator("two")
	g.pass(5 * time.Second)
	g.sendAsOperator("three")
	g.pass(time.Minute)
	require.Len(t, g.notices(), 2)
	g.took(one)
	g.pass(5 * time.Second)
	got := g.notices()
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
		m := g.message(g.send(text))
		assert.True(t, m.NudgeDiscardedAt.IsZero())
		assert.True(t, m.DeliveredAt.IsZero())
		assert.Zero(t, m.NudgeAttempts, "nothing is tried")
	}
	require.Empty(t, g.notices())
	assert.Zero(t, g.timers())

	start()
	got := g.notices()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "[system: 3 messages wait for you")
	g.MarkOffline(urTmux)
	start()
	g.pass(time.Minute)
	assert.Len(t, g.notices(), 1)
}

// Scenario: an agent starts with mail. It is told when its harness has reported for the
// first time, as what is typed before may be lost; or after 30 seconds.
func TestNoticeGap_WaitsForAHarnessThatStarts(t *testing.T) {
	for _, reports := range []bool{true, false} {
		t.Run(fmt.Sprintf("reports=%t", reports), func(t *testing.T) {
			g := newGapFlow(t)
			t.Cleanup(agentd.SetNoticeStartMaxForTest(30 * time.Second))
			g.MarkOffline(urTmux)
			g.send("one")
			g.send("two")
			g.HaveAliveSession(urRecipient, urLabel, urTmux, g.TestCwd("work"))
			agentd.ForgetDeliveryStateForTest()
			agentd.RunReaperTickForTest(time.Now())
			agentd.WaitForBackgroundForTest()
			g.pass(10 * time.Second)
			require.Empty(t, g.notices())
			if reports {
				g.mu.Lock()
				now := g.now
				g.mu.Unlock()
				require.NoError(t, db.UpdateSessionLastHook(urLabel, now))
				g.pass(5 * time.Second)
			} else {
				g.pass(25 * time.Second)
			}
			got := g.notices()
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
	first := g.send("first")
	g.took(first)
	long := strings.Repeat("a long way ", 500) + "to the end"
	two := g.send("two")
	three, err := db.InsertAgentMessage(&db.AgentMessage{FromConv: urSender, ToConv: urRecipient, Subject: "three", Body: long})
	require.NoError(t, err)
	g.pass(5 * time.Second)
	got := g.notices()
	require.Len(t, got, 2)
	assert.Contains(t, got[1], "text of two")
	g.took(two)
	g.pass(5 * time.Second)
	got = g.notices()
	require.Len(t, got, 3)
	assert.Contains(t, got[2], "to the end")
	assert.False(t, g.message(three).ReadAt.IsZero())
	g.took(three)
	g.pass(time.Minute)
	assert.Len(t, g.notices(), 3, "each came once")
}
