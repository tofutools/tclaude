package chat_test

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
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

func shopPR(n int) string { return fmt.Sprintf("https://github.com/acme/shop/pull/%d", n) }

// forge answers for the pull requests by number, and says how often each was asked for.
func forge(t *testing.T, states map[int]string) (asked func(n int) int) {
	chat.ForgetChatPRsAskedForTest()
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
	h := flowtest.NewChatFlow(t)
	asked := forge(t, map[int]string{1: "merged", 2: "open", 3: "open", 4: "draft"})
	first := h.Say(flowtest.ChatAnn, "please move the button")
	for _, n := range []int{1, 2, 3} {
		require.Equal(t, http.StatusOK, h.LinkPR(flowtest.ChatBob, first.ID, "link_pr", shopPR(n)))
	}
	require.Equal(t, http.StatusOK, h.LinkPR(flowtest.ChatBob, first.ID, "link_pr", shopPR(2)+"/files"), "the same one again")
	task := h.BoardTask(map[string]any{"title": "Move it", "thread": first.ID,
		"add_refs": []string{shopPR(2), shopPR(4)}})

	h.OpenedPRs(flowtest.ChatAnn, first.ID)
	require.Eventually(t, func() bool {
		all := h.OpenedPRs(flowtest.ChatAnn, first.ID)
		for _, pr := range all.PRs {
			if pr.State == "" {
				return false
			}
		}
		return true
	}, 10*time.Second, 10*time.Millisecond, "the states are read when the thread is opened")
	all := h.OpenedPRs(flowtest.ChatAnn, first.ID)
	require.Equal(t, []int{1, 2, 3, 4}, all.Numbers())
	assert.Equal(t, []string{"merged", "open", "", task, task}, []string{all.PRs[0].State, all.PRs[1].State, all.PRs[0].Task, all.PRs[1].Task, all.PRs[3].Task})
	assert.Equal(t, "bob", all.PRs[1].By.Name)
	assert.Nil(t, all.PRs[3].By)
	require.NotNil(t, all.PRs[1].Checks)
	assert.Equal(t, "passing", all.PRs[1].Checks.State)
	assert.Equal(t, 1, asked(1), "a merged one is not asked for again")
	assert.Equal(t, 1, asked(2), "nor an open one so soon")

	rec := h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/history?channel=ch:alpha", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var page struct {
		Posts []struct{ State flowtest.ThreadPRsSeen }
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	assert.Equal(t, []int{2, 3, 4}, page.Posts[0].State.Numbers())
	assert.Equal(t, 1, page.Posts[0].State.More)

	// The page asks for those of the threads in view, all of them.
	other := h.Say(flowtest.ChatAnn, "something else")
	rec = h.Call("", http.MethodGet, "/v1/chat/threads?prs="+first.ID+","+other.ID, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var now struct {
		Threads map[string][]flowtest.ThreadPRSeen
		Asked   bool
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &now))
	assert.Len(t, now.Threads, 1)
	assert.Equal(t, []int{1, 2, 3, 4}, flowtest.ThreadPRsSeen{PRs: now.Threads[first.ID]}.Numbers())
	assert.False(t, now.Asked, "all is known")
	require.Equal(t, http.StatusOK, h.LinkPR(flowtest.ChatBob, other.ID, "link_pr", shopPR(2)))
	agentd.HoldPresentedPRForTest(t, shopPR(2))
	require.NoError(t, json.Unmarshal(h.Call("", http.MethodGet, "/v1/chat/threads?prs="+other.ID, nil).Body.Bytes(), &now))
	assert.True(t, now.Asked, "somebody else's question is under way")
	assert.Equal(t, http.StatusForbidden, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/threads?prs="+first.ID, nil).Code)

	assert.Equal(t, http.StatusBadRequest, h.LinkPR(flowtest.ChatBob, first.ID, "unlink_pr", shopPR(4)), "it goes with the task")
	assert.Equal(t, http.StatusNotFound, h.LinkPR(flowtest.ChatBob, first.ID, "unlink_pr", shopPR(9)))
	assert.Equal(t, http.StatusOK, h.LinkPR(flowtest.ChatAnn, first.ID, "unlink_pr", shopPR(3)))
	out, errs, rc := h.Cli(flowtest.ChatBob, "thread", first.ID)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "Pull requests:\n  #1  merged  bob  "+shopPR(1)+"\n  #2  open  build passes (1 of 1)")
	assert.NotContains(t, out, "#3")
	out, errs, rc = h.Cli(flowtest.ChatBob, "pr", "add", first.ID, shopPR(3))
	require.Zero(t, rc, errs)
	assert.Contains(t, out, shopPR(3))
}

// Scenario: the title of a pull request is read with the operator's login, so only they see it.
// A task that somebody may not read brings them no pull request either.
func TestChatThreadPRs_WhoSeesWhat(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	first := h.Say(flowtest.ChatAnn, "a plan")
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/threads",
		map[string]any{"thread": first.ID, "link_pr": shopPR(1), "pr_summary": "my own words"}).Code)
	agentd.SavePresentedPRTitleForTest(shopPR(1), "the secret title")
	h.BoardTask(map[string]any{"title": "Move it", "thread": first.ID, "add_refs": []string{shopPR(2)}})

	assert.Equal(t, "the secret title", h.OpenedPRs("", first.ID).PRs[0].Title)
	seen := h.OpenedPRs(flowtest.ChatBob, first.ID)
	assert.Equal(t, []string{"", "my own words"}, []string{seen.PRs[0].Title, seen.PRs[0].Summary})

	assert.NotEqual(t, http.StatusOK, h.LinkPR(flowtest.ChatEve, first.ID, "link_pr", shopPR(3)), "she can't post there")
	h.LinkGroups("beta", "alpha", db.LinkModeMembersToMembers)
	assert.Equal(t, []int{1}, h.OpenedPRs(flowtest.ChatEve, first.ID).Numbers(), "without the task's")
	assert.Equal(t, http.StatusBadRequest, h.LinkPR(flowtest.ChatAnn, first.ID, "link_pr", "javascript:alert(1)"))
}

// Scenario: present-pr with a thread needs one right for the row and one for the thread. What one
// of them refuses, the other still does, and the answer says so.
func TestPresentPR_WithAThread(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	first := h.Say(flowtest.ChatAnn, "please move the button")
	out, errs, rc := h.Cli(flowtest.ChatBob, "present-pr", shopPR(1), "--thread", first.ID)
	assert.NotZero(t, rc, "without self.pr")
	assert.Contains(t, errs, agentd.PermSelfPR)
	assert.Contains(t, out, "It is on the thread "+first.ID+" all the same")
	assert.Equal(t, []int{1}, h.OpenedPRs(flowtest.ChatBob, first.ID).Numbers())

	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermSelfPR, db.PermEffectGrant, "test"))
	out, errs, rc = h.Cli(flowtest.ChatBob, "present-pr", shopPR(2), "--thread", first.ID)
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "It is on the thread "+first.ID+".")
	assert.Equal(t, []int{1, 2}, h.OpenedPRs(flowtest.ChatBob, first.ID).Numbers())

	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatEve, agentd.PermSelfPR, db.PermEffectGrant, "test"))
	_, errs, rc = h.Cli(flowtest.ChatEve, "present-pr", shopPR(3), "--thread", first.ID)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "It is presented, but not on the thread:")
	row, err := db.GetAgentPR(h.AgentID(flowtest.ChatEve), shopPR(3))
	require.NoError(t, err)
	assert.NotZero(t, row.ID)
	assert.Equal(t, []int{1, 2}, h.OpenedPRs(flowtest.ChatBob, first.ID).Numbers())
}

// Scenario: each reminder is one line in the answer to a command that the agent ran anyway, and
// says nothing where it does not fit.
func TestChatThreadPRs_Reminders(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermSelfPR, db.PermEffectGrant, "test"))
	forge(t, map[int]string{1: "merged"})
	run := func(args ...string) string {
		t.Helper()
		out, errs, rc := h.Cli(flowtest.ChatBob, args...)
		require.Zero(t, rc, errs)
		return out
	}
	assert.NotContains(t, run("present-pr", shopPR(7)), "You wrote in", "in no thread at all")

	assert.Contains(t, run("post", "ch:alpha", "I move the button"), "PR for this? tclaude agent present-pr <url> --thread po_")
	assert.NotContains(t, run("post", "dm:ann", "just us"), "PR for this?")
	first := h.Say(flowtest.ChatAnn, "and the menu")
	assert.NotContains(t, run("post", "ch:alpha", "--thread", first.ID, "--force", "on it"), "PR for this?")

	h.BoardTask(map[string]any{"title": "The menu", "thread": h.Say(flowtest.ChatAnn, "another").ID, "add_refs": []string{shopPR(5)}})
	assert.NotContains(t, run("present-pr", shopPR(5)), "You wrote in", "it is on a thread by the task")
	assert.Contains(t, run("present-pr", shopPR(1)), "You wrote in the thread "+first.ID+" (“and the menu”) lately. If it belongs there: tclaude agent present-pr "+shopPR(1)+" --thread "+first.ID)
	assert.Empty(t, h.OpenedPRs(flowtest.ChatBob, first.ID).PRs, "a reminder links nothing")
	assert.Contains(t, run("done", first.ID, "--propose", "it is there"), "Your pull request "+shopPR(1)+" is on no thread.")
	require.Equal(t, http.StatusOK, h.LinkPR(flowtest.ChatBob, first.ID, "link_pr", shopPR(1)))
	assert.NotContains(t, run("present-pr", shopPR(1)), "You wrote in", "it is on one")

	h.OpenedPRs(flowtest.ChatBob, first.ID)
	require.Eventually(t, func() bool { return h.OpenedPRs(flowtest.ChatBob, first.ID).PRs[0].State == "merged" }, 10*time.Second, 10*time.Millisecond)
	assert.NotContains(t, run("status"), "merged or closed", "it is proposed as done")
	h.Change(flowtest.ChatAnn, first.ID, map[string]any{"done": false})
	assert.Contains(t, run("status"), "All pull requests of the thread "+first.ID+" (“and the menu”) are merged or closed. Is it done? tclaude agent chat done "+first.ID+" --propose")
	require.Equal(t, http.StatusOK, h.LinkPR(flowtest.ChatBob, first.ID, "link_pr", shopPR(8)))
	assert.NotContains(t, run("status"), "merged or closed", "one is still open")

	// Eve has the channel by a link alone, and could not link it.
	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatEve, agentd.PermSelfPR, db.PermEffectGrant, "test"))
	h.LinkGroups("beta", "alpha", db.LinkModeMembersToMembers)
	h.Send(flowtest.ChatEve, map[string]any{"thread": first.ID, "body": "I looked at it"})
	out, errs, rc := h.Cli(flowtest.ChatEve, "present-pr", shopPR(9))
	require.Zero(t, rc, errs)
	assert.NotContains(t, out, "You wrote in")
}
