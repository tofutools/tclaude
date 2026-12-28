package chat_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// Scenario: the operator's first day with the chat, by the commands that the
// agents' skill teaches. ann asks the operator, whose answer in the thread wakes her; they
// write to each other directly, ann posts a file, the daemon restarts in
// between, and bob, who was offline, finds what he missed and saves the file.
func TestChatTrial_TheWholeByTheSkillsCommands(t *testing.T) {
	h := flowtest.NewChatFileFlow(t)
	h.F.HaveAliveSession(flowtest.ChatAnn, "spwn-ann", "tmux-ann", h.F.TestCwd("ann"))
	run := func(who string, args ...string) string {
		t.Helper()
		out, errs, rc := h.Cli(who, args...)
		t.Logf("%q %q\n%s%s", who, args, out, errs)
		require.Zero(t, rc, "%q: %s", args, errs)
		return out
	}
	id := regexp.MustCompile(`po_[0-9a-f]+`)

	assert.Contains(t, run(flowtest.ChatAnn, "channels"), "ch:alpha/main")
	run(flowtest.ChatAnn, "message", "ch:alpha/main", "The new header is up.")
	question := id.FindString(run(flowtest.ChatAnn, "message", "ch:alpha/main", "Blue or green?", "--ask", "operator"))
	require.NotEmpty(t, question)
	assert.Contains(t, run("", "waiting", "--on", "me"), question)

	restart := func() {
		db.ResetForTest()
		h.F.Mux = agentd.BuildHandlerForTest()
	}
	restart()
	assert.Contains(t, run("", "waiting", "--on", "me"), question, "still asked after a restart")
	assert.Equal(t, 1, h.Marks().Groups["alpha"].Named)
	run("", "message", "ch:alpha/main", "--thread", question, "Green.")
	// The answer wakes ann, who answers by the number in the line.
	agentd.WaitForBackgroundForTest()
	h.F.AssertSentContains("tmux-ann", "thread: "+question+"; answer with: tclaude agent reply ", 2*time.Second)
	number := flowtest.InboxOf(t, flowtest.ChatAnn)[0].ID
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPost, fmt.Sprintf("/v1/messages/%d/reply", number), map[string]any{"body": "Green it is."}).Code)
	assert.Contains(t, run("", "thread", question), "Green it is.")
	assert.NotContains(t, run("", "waiting", "--on", "me"), question)
	assert.Contains(t, run(flowtest.ChatAnn, "thread", question), "Green.")
	run(flowtest.ChatAnn, "done", question)

	run(flowtest.ChatAnn, "message", "dm:operator", "Which one first?")
	run("", "message", "dm:ann", "The header.")
	assert.Contains(t, run(flowtest.ChatAnn, "history", "dm:operator"), "The header.")

	shot := filepath.Join(t.TempDir(), "shot.png")
	require.NoError(t, os.WriteFile(shot, []byte("\x89PNG\r\n\x1a\npicture"), 0o600))
	post := id.FindString(run(flowtest.ChatAnn, "message", "ch:alpha/main", "The new tab", "--attach", shot))
	restart()
	h.ServeSocketAs(flowtest.ChatBob)
	saved := filepath.Join(t.TempDir(), "saved")
	run(flowtest.ChatBob, "files", post, "--dir", saved)
	got, err := os.ReadFile(filepath.Join(saved, "shot.png"))
	require.NoError(t, err)
	assert.Contains(t, string(got), "picture")

	run(flowtest.ChatAnn, "channels", "create", "plans", "--private")
	run(flowtest.ChatAnn, "channels", "add", "ch:plans", "bob")
	told := run(flowtest.ChatAnn, "message", "ch:plans", "Can you take the import?", "--ask", "bob")
	assert.Contains(t, told, "bob is offline")
	asked := id.FindString(told)

	// bob is back, and finds it in the mail, among what waits and among what is new.
	mail := flowtest.InboxOf(t, flowtest.ChatBob)
	require.Len(t, mail, 2, "that Bob is in the channel, and the question")
	asks := slices.MaxFunc(mail, func(a, b *db.AgentMessage) int { return int(a.ID - b.ID) })
	assert.Contains(t, agentd.MessageNudgeTextForTest(asks.ID), "asks you; answer with: tclaude agent reply ")
	assert.Contains(t, run(flowtest.ChatBob, "unread"), "ch:alpha/plans")
	assert.Contains(t, run(flowtest.ChatBob, "waiting", "--on", "me"), asked)
	assert.Contains(t, run(flowtest.ChatBob, "history", "ch:alpha/main"), "The new tab")
	assert.Contains(t, run(flowtest.ChatBob, "thread", asked), "Can you take the import?")
	run(flowtest.ChatBob, "message", "ch:plans", "--thread", asked, "Yes, today.")
	assert.NotContains(t, run(flowtest.ChatBob, "waiting", "--on", "me"), asked)
	assert.Contains(t, run("", "history", "ch:alpha/plans"), "import", "the operator reads private channels too")
	_, _, rc := h.Cli(flowtest.ChatEve, "history", "ch:alpha/plans")
	assert.NotZero(t, rc, "nobody else does")

	for _, c := range h.Window("group=alpha").Channels {
		c["all"] = true
		h.Read(c)
	}
	assert.NotContains(t, h.Marks().Groups, "alpha")
}
