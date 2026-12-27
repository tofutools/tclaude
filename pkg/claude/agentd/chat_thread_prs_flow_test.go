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
)

type threadPRSeen struct {
	URL, Title, Summary, State, Task string
	Number                           int
	Checks                           *struct{ State string }
	By                               *struct{ Name string }
}

type threadPRsSeen struct {
	PRs  []threadPRSeen `json:"prs"`
	More int            `json:"prs_more"`
}

func (s threadPRsSeen) numbers() []int {
	out := []int{}
	for _, pr := range s.PRs {
		out = append(out, pr.Number)
	}
	return out
}

func shopPR(n int) string { return fmt.Sprintf("https://github.com/acme/shop/pull/%d", n) }

// opened are the pull requests of the thread as conv sees them when it opens it.
func (h *chatFlow) openedPRs(conv, thread string) threadPRsSeen {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, "/v1/chat/threads?post="+thread, nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ First struct{ State threadPRsSeen } }
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.First.State
}

func (h *chatFlow) linkPR(conv, thread, field, url string) int {
	return h.call(conv, http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": thread, field: url}).Code
}

// forge answers for the pull requests by number, and says how often each was asked for.
func forge(t *testing.T, states map[int]string) (asked func(n int) int) {
	agentd.ForgetChatPRsAskedForTest()
	calls := make(chan int, 1000)
	counts := map[int]int{}
	t.Cleanup(agentd.SetPresentedPRInfoWithChecksResolverForTest(func(url string) (int, string, string, string, bool) {
		var n int
		_, _ = fmt.Sscanf(url[strings.LastIndex(url, "/")+1:], "%d", &n)
		calls <- n
		return n, url, states[n], `[{"__typename":"CheckRun","name":"build","status":"COMPLETED","conclusion":"SUCCESS"}]`, states[n] != ""
	}))
	return func(n int) int {
		for {
			select {
			case one := <-calls:
				counts[one]++
			default:
				return counts[n]
			}
		}
	}
}

// Scenario: pull requests are put on a thread, by hand and by a task. All in it see how they
// stand; a list of posts says three, those still open first. One that is merged stays, and is not
// asked for again.
func TestChatThreadPRs_OnAThread(t *testing.T) {
	h := newChatFlow(t)
	asked := forge(t, map[int]string{1: "merged", 2: "open", 3: "open", 4: "draft"})
	first := h.say(chatAnn, "please move the button")
	for _, n := range []int{1, 2, 3} {
		require.Equal(t, http.StatusOK, h.linkPR(chatBob, first.ID, "link_pr", shopPR(n)))
	}
	require.Equal(t, http.StatusOK, h.linkPR(chatBob, first.ID, "link_pr", shopPR(2)+"/files"), "the same one again")
	task := h.boardTask(map[string]any{"title": "Move it", "thread": first.ID,
		"add_refs": []string{shopPR(2), shopPR(4)}})

	h.openedPRs(chatAnn, first.ID)
	require.Eventually(t, func() bool {
		all := h.openedPRs(chatAnn, first.ID)
		for _, pr := range all.PRs {
			if pr.State == "" {
				return false
			}
		}
		return true
	}, 10*time.Second, 10*time.Millisecond, "the states are read when the thread is opened")
	all := h.openedPRs(chatAnn, first.ID)
	require.Equal(t, []int{1, 2, 3, 4}, all.numbers())
	assert.Equal(t, []string{"merged", "open", "", task, task}, []string{all.PRs[0].State, all.PRs[1].State, all.PRs[0].Task, all.PRs[1].Task, all.PRs[3].Task})
	assert.Equal(t, "bob", all.PRs[1].By.Name)
	assert.Nil(t, all.PRs[3].By)
	require.NotNil(t, all.PRs[1].Checks)
	assert.Equal(t, "passing", all.PRs[1].Checks.State)
	assert.Equal(t, 1, asked(1), "a merged one is not asked for again")
	assert.Equal(t, 1, asked(2), "nor an open one so soon")

	rec := h.call(chatAnn, http.MethodGet, "/v1/chat/history?channel=ch:alpha", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var page struct {
		Posts []struct{ State threadPRsSeen }
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	assert.Equal(t, []int{2, 3, 4}, page.Posts[0].State.numbers())
	assert.Equal(t, 1, page.Posts[0].State.More)

	// The page asks for those of the threads in view, all of them.
	other := h.say(chatAnn, "something else")
	rec = h.call("", http.MethodGet, "/v1/chat/threads?prs="+first.ID+","+other.ID, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var now struct {
		Threads map[string][]threadPRSeen
		Asked   bool
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &now))
	assert.Len(t, now.Threads, 1)
	assert.Equal(t, []int{1, 2, 3, 4}, threadPRsSeen{PRs: now.Threads[first.ID]}.numbers())
	assert.False(t, now.Asked, "all is known")
	require.Equal(t, http.StatusOK, h.linkPR(chatBob, other.ID, "link_pr", shopPR(2)))
	agentd.HoldPresentedPRForTest(t, shopPR(2))
	require.NoError(t, json.Unmarshal(h.call("", http.MethodGet, "/v1/chat/threads?prs="+other.ID, nil).Body.Bytes(), &now))
	assert.True(t, now.Asked, "somebody else's question is under way")
	assert.Equal(t, http.StatusForbidden, h.call(chatAnn, http.MethodGet, "/v1/chat/threads?prs="+first.ID, nil).Code)

	assert.Equal(t, http.StatusBadRequest, h.linkPR(chatBob, first.ID, "unlink_pr", shopPR(4)), "it goes with the task")
	assert.Equal(t, http.StatusNotFound, h.linkPR(chatBob, first.ID, "unlink_pr", shopPR(9)))
	assert.Equal(t, http.StatusOK, h.linkPR(chatAnn, first.ID, "unlink_pr", shopPR(3)))
	out, errs, rc := h.cli(chatBob, "thread", first.ID)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Pull requests:\n  #1  merged  bob  "+shopPR(1)+"\n  #2  open  build passes (1 of 1)")
	assert.NotContains(t, out, "#3")
	out, errs, rc = h.cli(chatBob, "pr", "add", first.ID, shopPR(3))
	require.Zero(t, rc, errs)
	assert.Contains(t, out, shopPR(3))
}

// Scenario: the title of a pull request is read with the operator's login, so only they see it.
// A task that somebody may not read brings them no pull request either.
func TestChatThreadPRs_WhoSeesWhat(t *testing.T) {
	h := newChatFlow(t)
	first := h.say(chatAnn, "a plan")
	require.Equal(t, http.StatusOK, h.call(chatAnn, http.MethodPatch, "/v1/chat/threads",
		map[string]any{"thread": first.ID, "link_pr": shopPR(1), "pr_summary": "my own words"}).Code)
	agentd.SavePresentedPRTitleForTest(shopPR(1), "the secret title")
	h.boardTask(map[string]any{"title": "Move it", "thread": first.ID, "add_refs": []string{shopPR(2)}})

	assert.Equal(t, "the secret title", h.openedPRs("", first.ID).PRs[0].Title)
	seen := h.openedPRs(chatBob, first.ID)
	assert.Equal(t, []string{"", "my own words"}, []string{seen.PRs[0].Title, seen.PRs[0].Summary})

	assert.NotEqual(t, http.StatusOK, h.linkPR(chatEve, first.ID, "link_pr", shopPR(3)), "she can't post there")
	h.linkGroups("beta", "alpha", db.LinkModeMembersToMembers)
	assert.Equal(t, []int{1}, h.openedPRs(chatEve, first.ID).numbers(), "without the task's")
	assert.Equal(t, http.StatusBadRequest, h.linkPR(chatAnn, first.ID, "link_pr", "javascript:alert(1)"))
}

// Scenario: present-pr with a thread needs one right for the row and one for the thread. What one
// of them refuses, the other still does, and the answer says so.
func TestPresentPR_WithAThread(t *testing.T) {
	h := newChatFlow(t)
	first := h.say(chatAnn, "please move the button")
	out, errs, rc := h.cli(chatBob, "present-pr", shopPR(1), "--thread", first.ID)
	assert.NotZero(t, rc, "without self.pr")
	assert.Contains(t, errs, agentd.PermSelfPR)
	assert.Contains(t, out, "It is on the thread "+first.ID+" all the same")
	assert.Equal(t, []int{1}, h.openedPRs(chatBob, first.ID).numbers())

	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermSelfPR, db.PermEffectGrant, "test"))
	out, errs, rc = h.cli(chatBob, "present-pr", shopPR(2), "--thread", first.ID)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "It is on the thread "+first.ID+".")
	assert.Equal(t, []int{1, 2}, h.openedPRs(chatBob, first.ID).numbers())

	require.NoError(t, db.SetAgentPermissionOverride(chatEve, agentd.PermSelfPR, db.PermEffectGrant, "test"))
	_, errs, rc = h.cli(chatEve, "present-pr", shopPR(3), "--thread", first.ID)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "It is presented, but not on the thread:")
	row, err := db.GetAgentPR(h.agentID(chatEve), shopPR(3))
	require.NoError(t, err)
	assert.NotZero(t, row.ID)
	assert.Equal(t, []int{1, 2}, h.openedPRs(chatBob, first.ID).numbers())
}

// Scenario: each reminder is one line in the answer to a command that the agent ran anyway, and
// says nothing where it does not fit.
func TestChatThreadPRs_Reminders(t *testing.T) {
	h := newChatFlow(t)
	require.NoError(t, db.SetAgentPermissionOverride(chatBob, agentd.PermSelfPR, db.PermEffectGrant, "test"))
	forge(t, map[int]string{1: "merged"})
	run := func(args ...string) string {
		t.Helper()
		out, errs, rc := h.cli(chatBob, args...)
		require.Zero(t, rc, errs)
		return out
	}
	assert.NotContains(t, run("present-pr", shopPR(7)), "You wrote in", "in no thread at all")

	assert.Contains(t, run("post", "ch:alpha", "I move the button"), "PR for this? tclaude agent present-pr <url> --thread po_")
	assert.NotContains(t, run("post", "dm:ann", "just us"), "PR for this?")
	first := h.say(chatAnn, "and the menu")
	assert.NotContains(t, run("post", "ch:alpha", "--thread", first.ID, "on it"), "PR for this?")

	h.boardTask(map[string]any{"title": "The menu", "thread": h.say(chatAnn, "another").ID, "add_refs": []string{shopPR(5)}})
	assert.NotContains(t, run("present-pr", shopPR(5)), "You wrote in", "it is on a thread by the task")
	assert.Contains(t, run("present-pr", shopPR(1)), "You wrote in the thread "+first.ID+" (“and the menu”) lately. If it belongs there: tclaude agent present-pr "+shopPR(1)+" --thread "+first.ID)
	assert.Empty(t, h.openedPRs(chatBob, first.ID).PRs, "a reminder links nothing")
	assert.Contains(t, run("done", first.ID, "--propose", "it is there"), "Your pull request "+shopPR(1)+" is on no thread.")
	require.Equal(t, http.StatusOK, h.linkPR(chatBob, first.ID, "link_pr", shopPR(1)))
	assert.NotContains(t, run("present-pr", shopPR(1)), "You wrote in", "it is on one")

	h.openedPRs(chatBob, first.ID)
	require.Eventually(t, func() bool { return h.openedPRs(chatBob, first.ID).PRs[0].State == "merged" }, 10*time.Second, 10*time.Millisecond)
	assert.NotContains(t, run("status"), "merged or closed", "it is proposed as done")
	h.change(chatAnn, first.ID, map[string]any{"done": false})
	assert.Contains(t, run("status"), "All pull requests of the thread "+first.ID+" (“and the menu”) are merged or closed. Is it done? tclaude agent chat done "+first.ID+" --propose")
	require.Equal(t, http.StatusOK, h.linkPR(chatBob, first.ID, "link_pr", shopPR(8)))
	assert.NotContains(t, run("status"), "merged or closed", "one is still open")

	// Eve has the channel by a link alone, and could not link it.
	require.NoError(t, db.SetAgentPermissionOverride(chatEve, agentd.PermSelfPR, db.PermEffectGrant, "test"))
	h.linkGroups("beta", "alpha", db.LinkModeMembersToMembers)
	h.send(chatEve, map[string]any{"thread": first.ID, "body": "I looked at it"})
	out, errs, rc := h.cli(chatEve, "present-pr", shopPR(9))
	require.Zero(t, rc, errs)
	assert.NotContains(t, out, "You wrote in")
}
