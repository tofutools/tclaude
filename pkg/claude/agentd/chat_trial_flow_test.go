package agentd_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// serveSocketAs serves the daemon to conv on a real socket, by which the CLI
// downloads files.
func (h *chatFileFlow) serveSocketAs(conv string) {
	h.t.Helper()
	// Not under t.TempDir(): a socket's path must be short.
	dir, err := os.MkdirTemp("/tmp", "tclaude-chat-")
	require.NoError(h.t, err)
	h.t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", path)
	require.NoError(h.t, err)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.f.Mux.ServeHTTP(w, agentd.AsAgentPeer(r, conv))
	}))
	_ = server.Listener.Close()
	server.Listener = listener
	server.Start()
	h.t.Cleanup(server.Close)
	h.t.Setenv(agentipc.SocketEnv, path)
}

// Scenario: the operator's first day with the chat, by the commands that the
// agents' skill teaches. ann asks the operator, who answers in the thread; they
// write to each other directly, ann posts a file, the daemon restarts in
// between, and bob, who was offline, finds what he missed and saves the file.
func TestChatTrial_TheWholeByTheSkillsCommands(t *testing.T) {
	h := newChatFileFlow(t)
	h.f.HaveAliveSession(chatAnn, "spwn-ann", "tmux-ann", h.f.TestCwd("ann"))
	run := func(who string, args ...string) string {
		t.Helper()
		out, errs, rc := h.cli(who, args...)
		t.Logf("%q %q\n%s%s", who, args, out, errs)
		require.Zero(t, rc, "%q: %s", args, errs)
		return out
	}
	id := regexp.MustCompile(`po_[0-9a-f]+`)

	assert.Contains(t, run(chatAnn, "channels"), "ch:alpha/main")
	run(chatAnn, "message", "ch:alpha/main", "The new header is up.")
	question := id.FindString(run(chatAnn, "message", "ch:alpha/main", "Blue or green?", "--ask", "operator"))
	require.NotEmpty(t, question)
	assert.Contains(t, run("", "waiting", "--on", "me"), question)

	restart := func() {
		db.ResetForTest()
		h.f.Mux = agentd.BuildHandlerForTest()
	}
	restart()
	assert.Contains(t, run("", "waiting", "--on", "me"), question, "still asked after a restart")
	assert.Equal(t, 1, h.marks().Groups["alpha"].Named)
	run("", "message", "ch:alpha/main", "--thread", question, "Green.")
	assert.NotContains(t, run("", "waiting", "--on", "me"), question)
	assert.Contains(t, run(chatAnn, "thread", question), "Green.")
	run(chatAnn, "done", question)

	run(chatAnn, "message", "dm:operator", "Which one first?")
	run("", "message", "dm:ann", "The header.")
	assert.Contains(t, run(chatAnn, "history", "dm:operator"), "The header.")

	shot := filepath.Join(t.TempDir(), "shot.png")
	require.NoError(t, os.WriteFile(shot, []byte("\x89PNG\r\n\x1a\npicture"), 0o600))
	post := id.FindString(run(chatAnn, "message", "ch:alpha/main", "The new tab", "--attach", shot))
	restart()
	h.serveSocketAs(chatBob)
	saved := filepath.Join(t.TempDir(), "saved")
	run(chatBob, "files", post, "--dir", saved)
	got, err := os.ReadFile(filepath.Join(saved, "shot.png"))
	require.NoError(t, err)
	assert.Contains(t, string(got), "picture")

	run(chatAnn, "channels", "create", "plans", "--private")
	run(chatAnn, "channels", "invite", "ch:plans", "bob")
	asked := id.FindString(run(chatAnn, "message", "ch:plans", "Can you take the import?", "--ask", "bob"))

	// bob is back.
	assert.Contains(t, run(chatBob, "waiting", "--on", "me"), asked)
	assert.Contains(t, run(chatBob, "history", "ch:alpha/main"), "The new tab")
	run(chatBob, "message", "ch:plans", "--thread", asked, "Yes, today.")
	assert.NotContains(t, run(chatBob, "waiting", "--on", "me"), asked)
	assert.Contains(t, run("", "history", "ch:alpha/plans"), "import", "the operator reads private channels too")
	_, _, rc := h.cli(chatEve, "history", "ch:alpha/plans")
	assert.NotZero(t, rc, "nobody else does")

	for _, c := range h.window("group=alpha").Channels {
		c["all"] = true
		h.read(c)
	}
	assert.NotContains(t, h.marks().Groups, "alpha")
}
