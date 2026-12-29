package chat_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

type chatBackRow struct {
	ID        int64
	Thread    string
	Group     string
	Machine   string
	Channel   string
	New       *int
	Questions int
}

type chatWaitingLater struct {
	Waiting, Confirm []struct {
		Thread     string
		MutedUntil string `json:"muted_until"`
	}
	Back     []chatBackRow
	BackMore int   `json:"back_more"`
	BackLast int64 `json:"back_last"`
}

func waitingLater(h *flowtest.ChatFlow) (out chatWaitingLater) {
	h.T.Helper()
	flowtest.DecodeJSONInto(h.T, h.Call("", http.MethodGet, "/v1/chat/waiting", nil).Body.Bytes(), &out)
	return out
}

func sees(h *flowtest.ChatFlow, body map[string]any) int {
	h.T.Helper()
	return h.Call("", http.MethodPost, "/v1/chat/mutes/seen", body).Code
}

// Scenario: the operator mutes one thread until later and one for good. The first is out of the
// lists and counts nowhere, the second stays, and both numbers are said.
func TestChatMuteLater_HidesAndForGoodStays(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	later := h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "which?", "ask": "operator"})
	good := h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "and this?", "ask": "operator"})
	require.Equal(t, 2, h.Marks().Waiting)
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": later.ID, "for": "3h"}))
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": good.ID}))
	assert.Equal(t, []int{1, 1}, []int{h.Marks().Waiting, h.Marks().ForYou})

	list := func(query string) (threads []string, muted map[string]int, mutes int) {
		t.Helper()
		var out struct {
			Threads []struct {
				Thread string
				Mute   *flowtest.ChatMuteRow
			}
			Muted map[string]int
		}
		flowtest.DecodeJSONInto(t, h.Call("", http.MethodGet, "/v1/chat/threads?state=open"+query, nil).Body.Bytes(), &out)
		for _, one := range out.Threads {
			threads = append(threads, one.Thread)
			if one.Mute != nil {
				mutes++
			}
		}
		return threads, out.Muted, mutes
	}
	both := map[string]int{"until": 1, "for_good": 1}
	threads, muted, _ := list("")
	assert.Equal(t, []string{good.ID}, threads)
	assert.Equal(t, both, muted)
	threads, muted, mutes := list("&muted_until=1")
	assert.ElementsMatch(t, []string{good.ID, later.ID}, threads)
	assert.Equal(t, both, muted)
	assert.Equal(t, 2, mutes)
	threads, muted, _ = list("&muted_for_good=0")
	assert.Empty(t, threads)
	assert.Equal(t, both, muted)
	assert.NotContains(t, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/threads?state=open", nil).Body.String(), `mute`, "an agent hears nothing of it")
	assert.Contains(t, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/threads?state=open", nil).Body.String(), later.ID)

	var page struct{ Posts []struct{ ID string } }
	flowtest.DecodeJSONInto(t, h.Call("", http.MethodGet, "/v1/chat/history?channel="+main+"&not_muted_until=1", nil).Body.Bytes(), &page)
	require.Len(t, page.Posts, 1)
	assert.Equal(t, good.ID, page.Posts[0].ID)
	assert.Equal(t, http.StatusBadRequest, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/history?channel="+main+"&not_muted_until=1", nil).Code)

	untils := map[string]bool{}
	for _, one := range waitingLater(h).Waiting {
		untils[one.Thread] = one.MutedUntil != ""
	}
	assert.Equal(t, map[string]bool{later.ID: true, good.ID: false}, untils)

	say := func(args ...string) string {
		t.Helper()
		out, errs, rc := h.Cli("", args...)
		require.Zero(t, rc, errs)
		return out
	}
	assert.NotContains(t, say("threads"), later.ID)
	assert.Contains(t, say("threads"), "Muted until later, not listed: 1.")
	assert.Contains(t, say("threads", "--muted"), ", muted until 20")
	assert.Contains(t, say("threads", "--not-muted"), "Muted for good, not listed: 1")
	assert.NotContains(t, say("waiting"), later.ID)
	assert.Contains(t, say("waiting"), "1 in threads muted until later, the next until 20")
	assert.Contains(t, say("waiting", "--muted"), later.ID)
}

// Scenario: a thread's own mute decides, before that of its channel.
func TestChatMuteLater_TheThreadsOwnMuteDecides(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	one := h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "which?", "ask": "operator"})
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": main, "for": "3h"}))
	assert.Zero(t, h.Marks().ForYou, "the channel, until later")
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": one.ID}))
	assert.Equal(t, 1, h.Marks().ForYou, "the thread for good")
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": main}))
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": one.ID, "for": "3h"}))
	assert.Zero(t, h.Marks().ForYou, "the thread until later, the channel for good")
	assert.NotEmpty(t, waitingLater(h).Waiting[0].MutedUntil)
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"group": "alpha", "for": "3h"}))
	h.Unmute("thread", one.ID)
	assert.Equal(t, 1, h.Marks().ForYou, "the channel for good, the group until later")
	h.Unmute("channel", main)
	assert.Zero(t, h.Marks().ForYou)
}

// Scenario: several mutes end while the daemon was off. The operator gets one push and one message
// for all of them, also for the one in which nothing came.
func TestChatMuteLater_ComesBackWithOneMessage(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	p := flowtest.NewPushFixtureOn(t, h.F)
	p.Svc.Subscribe(t, p.Dashboard, "phone")
	asks, quiet, done, off := h.Say(flowtest.ChatAnn, "a plan"), h.Say(flowtest.ChatAnn, "another"), h.Say(flowtest.ChatAnn, "a third"), h.Say(flowtest.ChatAnn, "a fourth")
	p.Advance(2 * time.Minute)
	agentd.DrainPushForTest()
	p.Svc.Pushes() // of the plans
	for _, one := range []string{asks.ID, quiet.ID, done.ID, off.ID} {
		require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": one, "for": "3h"}))
		require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": one, "for": "4h"}), "again")
	}
	h.Send(flowtest.ChatAnn, map[string]any{"thread": asks.ID, "body": "more"})
	h.Send(flowtest.ChatAnn, map[string]any{"thread": asks.ID, "body": "which?", "ask": "operator"})
	h.Send("", map[string]any{"thread": done.ID, "body": "enough", "done": true})
	h.Unmute("thread", off.ID)
	assert.Empty(t, waitingLater(h).Back)

	p.Advance(2 * time.Minute)
	agentd.DrainPushForTest()
	require.Empty(t, p.Svc.Pushes())
	p.Advance(5 * time.Hour)
	agentd.DrainPushForTest()
	agentd.DrainPushForTest()
	pushes := p.Svc.Pushes()
	require.Len(t, pushes, 1)
	assert.Contains(t, fmt.Sprintf("%+v", pushes[0]), "2 threads that you muted are back")
	assert.Contains(t, fmt.Sprintf("%+v", pushes[0]), "/chat/waiting")
	got := waitingLater(h)
	require.Len(t, got.Back, 2, "not the one that is done, nor the one that was unmuted by hand")
	rows := map[string][2]int{}
	for _, one := range got.Back {
		require.NotNil(t, one.New)
		rows[one.Thread] = [2]int{*one.New, one.Questions}
	}
	assert.Equal(t, map[string][2]int{asks.ID: {2, 1}, quiet.ID: {0, 0}}, rows)
	assert.Equal(t, 2, h.Marks().ForYou, "the question, and the message")
	out, _, _ := h.Cli("", "waiting")
	assert.Contains(t, out, "nothing new")

	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": quiet.ID, "for": "1h"}), "again")
	assert.Len(t, waitingLater(h).Back, 1)
	assert.Equal(t, http.StatusBadRequest, sees(h, map[string]any{}))
	assert.Equal(t, http.StatusForbidden, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/mutes/seen", map[string]any{"up_to": got.BackLast}).Code)
	p.Advance(2 * time.Hour)
	agentd.DrainPushForTest()
	require.Equal(t, http.StatusOK, sees(h, map[string]any{"up_to": got.BackLast}))
	left := waitingLater(h).Back
	require.Len(t, left, 1, "what came back after the page was read stays")
	assert.Equal(t, quiet.ID, left[0].Thread)
	require.Equal(t, http.StatusOK, sees(h, map[string]any{"id": left[0].ID}))
	assert.Empty(t, waitingLater(h).Back)
	assert.Equal(t, 1, h.Marks().ForYou)
}

// Scenario: on Monday at 08:00 twelve come back at once, a group and a channel among them.
func TestChatMuteLater_ShowsAFewOfMany(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"group": "beta", "for": "1h"}))
	h.MustPost(flowtest.ChatEve, "ch:beta/main", "hello")
	require.NoError(t, db.EndChatMutes(time.Now().Add(2*time.Hour)))
	got := waitingLater(h).Back
	require.Len(t, got, 1)
	assert.Equal(t, []any{"beta", 1}, []any{got[0].Group, *got[0].New})
	for i := range 11 {
		require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": h.Say(flowtest.ChatAnn, fmt.Sprint("plan ", i)).ID, "for": "1h"}))
	}
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": main, "for": "1h"}))
	require.NoError(t, db.EndChatMutes(time.Now().Add(2*time.Hour)))
	all := waitingLater(h)
	assert.Equal(t, []int{8, 5}, []int{len(all.Back), all.BackMore})
	require.Equal(t, http.StatusOK, sees(h, map[string]any{"up_to": all.BackLast}))
	assert.Empty(t, waitingLater(h).Back, "those that were not shown go with it")
}

// Scenario: a channel is muted until later. The message counts what is new for the operator then:
// nothing of a private channel that they are not in, of what is done, or of what is still muted.
func TestChatMuteLater_CountsWhatIsNew(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	h.Private(flowtest.ChatAnn, "hidden")
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"group": "alpha", "for": "3h"}))
	h.MustPost(flowtest.ChatAnn, "ch:alpha/hidden", "among us")
	h.MustPost(flowtest.ChatAnn, main, "one")
	done, good, longer := h.Say(flowtest.ChatAnn, "a plan"), h.Say(flowtest.ChatAnn, "another"), h.Say(flowtest.ChatAnn, "a third")
	h.Send(flowtest.ChatAnn, map[string]any{"thread": done.ID, "body": "ready"})
	h.SetDone("", done.ID, true)
	h.Send(flowtest.ChatAnn, map[string]any{"thread": good.ID, "body": "which?", "ask": "operator"})
	h.Send(flowtest.ChatAnn, map[string]any{"thread": longer.ID, "body": "and?", "ask": "operator"})
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": good.ID}))
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": longer.ID, "for": "9h"}))
	require.NoError(t, db.EndChatMutes(time.Now().Add(4*time.Hour)))
	got := waitingLater(h).Back
	require.Len(t, got, 1)
	assert.Equal(t, []int{1, 1}, []int{*got[0].New, got[0].Questions}, "one post, and the question in the thread muted for good")
}

// Scenario: a thread is muted until later, its channel for longer. It comes back with the channel.
func TestChatMuteLater_ComesBackWithWhatHidesIt(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	one := h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "which?", "ask": "operator"})
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": one.ID, "for": "1h"}))
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": main, "for": "5h"}))
	require.NoError(t, db.EndChatMutes(time.Now().Add(2*time.Hour)))
	assert.Empty(t, waitingLater(h).Back)
	assert.NotEmpty(t, waitingLater(h).Waiting[0].MutedUntil)
	require.NoError(t, db.EndChatMutes(time.Now().Add(6*time.Hour)))
	got := waitingLater(h)
	require.Len(t, got.Back, 1)
	assert.Equal(t, []any{"", main, 1}, []any{got.Back[0].Thread, got.Back[0].Channel, got.Back[0].Questions})
	assert.Empty(t, got.Waiting[0].MutedUntil)

	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": main}))
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"thread": one.ID, "for": "1h"}))
	require.NoError(t, db.EndChatMutes(time.Now().Add(2*time.Hour)))
	got = waitingLater(h)
	require.Len(t, got.Back, 1, "in a channel muted for good it comes by itself")
	assert.Equal(t, one.ID, got.Back[0].Thread)
}

// Scenario: a question comes a moment before the time is over. The message has it, and it makes no
// push of its own.
func TestChatMuteLater_OnePushForTheLastMoment(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	p := flowtest.NewPushFixtureOn(t, h.F)
	p.Svc.Subscribe(t, p.Dashboard, "phone")
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"group": "alpha", "for": "1h"}))
	p.Advance(time.Hour - 3*time.Second)
	h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "which?", "ask": "operator"})
	p.Advance(time.Minute)
	agentd.DrainPushForTest()
	agentd.DrainPushForTest()
	pushes := p.Svc.Pushes()
	require.Len(t, pushes, 1)
	assert.Contains(t, fmt.Sprintf("%+v", pushes[0]), "1 question to you")
	h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "and?", "ask": "operator"})
	p.Advance(2 * time.Minute)
	agentd.DrainPushForTest()
	assert.Len(t, p.Svc.Pushes(), 1)
}

// Scenario: the operator mutes a thread from the list, without having opened its channel. Its first
// post isn't new either.
func TestChatMuteLater_TheFirstPostToo(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	one := h.Say(flowtest.ChatAnn, "a plan")
	require.Equal(t, "1 0", h.Unread(main))
	for _, mute := range []map[string]any{{"thread": one.ID, "for": "1h"}, {"thread": one.ID}} {
		require.Equal(t, http.StatusOK, h.Mute(mute))
		assert.Empty(t, h.Unread(main))
	}
	h.Unmute("thread", one.ID)
	assert.Equal(t, "1 0", h.Unread(main))
}

// Scenario: questions between agents, in what is muted until later, are not the operator's.
func TestChatMuteLater_OnlyWhatTheOperatorIsAsked(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	h.Send(flowtest.ChatAnn, map[string]any{"channel": main, "body": "which?", "ask": h.AgentID(flowtest.ChatBob)})
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": main, "for": "1h"}))
	got := waitingLater(h).Waiting
	require.Len(t, got, 1)
	assert.Empty(t, got[0].MutedUntil)
}

// Scenario: an agent asks the operator in what is muted.
func TestChatMuteLater_TellsWhoAsks(t *testing.T) {
	const main = "ch:alpha/main"
	h := flowtest.NewChatFlow(t)
	ask := func() string {
		t.Helper()
		out, errs, rc := h.Cli(flowtest.ChatAnn, "message", main, "which?", "--ask", "operator")
		require.Zero(t, rc, errs)
		return out
	}
	assert.NotContains(t, ask(), "muted")
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": main}))
	assert.NotContains(t, ask(), "muted", "for good: nothing")
	require.Equal(t, http.StatusOK, h.Mute(map[string]any{"channel": main, "for": "3h"}))
	assert.Contains(t, ask(), "The operator muted this until 20")
	assert.NotContains(t, h.Call(flowtest.ChatAnn, http.MethodPost, "/v1/chat/posts", map[string]any{"channel": main, "body": "x", "key": "k9"}).Body.String(), "muted_until", "no question")
}

// Scenario: Bob's machine is muted until later, and is off when the time is over.
func TestChatMuteThereLater_ComesBackWithoutAskingIt(t *testing.T) {
	h := newChatThereFlow(t)
	h.question("po_000000000002", "blue or red?")
	require.Equal(t, proto.AckAccepted, h.tell("", "po_000000000002", "asked", false).Status)
	require.Equal(t, 1, h.counted())
	require.Equal(t, http.StatusOK, h.mutes(map[string]any{"machine": "bob", "for": "3h"}))
	assert.Zero(t, h.counted())
	list := h.waiting("").There
	require.Len(t, list, 1)
	assert.NotEmpty(t, list[0]["muted_until"])
	require.Equal(t, http.StatusOK, h.mutes(map[string]any{"thread": "po_000000000002@bob"}))
	assert.Equal(t, 1, h.counted(), "the thread's own mute decides")
	assert.True(t, h.unmutes("thread", "po_000000000002@bob"))

	require.NoError(t, db.EndChatMutes(time.Now().Add(4*time.Hour)))
	assert.Equal(t, 2, h.counted(), "the question and the message")
	var out chatWaitingLater
	rec := h.operatorAsks(http.MethodGet, "/v1/chat/waiting", nil)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out.Back, 1)
	assert.Equal(t, []any{"bob", 1}, []any{out.Back[0].Machine, out.Back[0].Questions})
	assert.Nil(t, out.Back[0].New, "that is not known here")
}
