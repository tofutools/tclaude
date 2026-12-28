package agentd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// The chat's own files. They are going to be a package of their own.
var chatFile = regexp.MustCompile(`^(chat|chat_\w+|dashboard_chat_\w+|spawn_chat\w*|peer_human_chat\w*)\.go$`)

// Both sides use these: short names for what lies below them, and helpers for tests.
var neitherSide = regexp.MustCompile(`^(core_names|chatseam_names|testonly_\w+)\.go$`)

func parsedSources(t *testing.T) map[string]*ast.File {
	t.Helper()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	out := map[string]*ast.File{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || neitherSide.MatchString(f) {
			continue
		}
		out[f], err = parser.ParseFile(token.NewFileSet(), f, nil, 0) // with what each file can't resolve by itself
		require.NoError(t, err)
	}
	return out
}

// The chat and the rest of agentd know each other by the two lists of chatseam only, need and theChat.
func TestForChat_NothingPassesTheLists(t *testing.T) {
	files := parsedSources(t)
	of := map[string]string{} // the names of the package, by the file that has them
	for f, a := range files {
		for name := range a.Scope.Objects {
			of[name] = f
		}
	}
	chats := 0
	for f, a := range files {
		if chatFile.MatchString(f) {
			chats++
		}
		for _, id := range a.Unresolved {
			from, known := of[id.Name]
			if !known || chatFile.MatchString(f) == chatFile.MatchString(from) || f == "for_chat.go" && id.Name == "need" {
				continue
			}
			if chatFile.MatchString(f) {
				t.Errorf("%s uses %s of agentd (%s). The chat has from agentd what is in chatseam.Agentd, as need.…: add it there and in ForChat", f, id.Name, from)
			} else {
				t.Errorf("%s uses %s of the chat (%s). agentd has from the chat what is in chatseam.Chat, as theChat.…: add it there and in ChatForAgentd", f, id.Name, from)
			}
		}
	}
	require.Greater(t, chats, 40, "the chat's files are found by their names")
}

// These make a request in somebody's name, StartAs with the operator's authority for the operator.
// They are for asking what somebody may do. A new place that uses one is a decision: look that the
// request goes to no route's handler, and that AskAs is not meant where StartAs stands, or the other
// way around.
func TestForChat_RequestsInSomebodysName(t *testing.T) {
	want := map[string]int{
		"AskAs chat_absent.go": 1, "AskAs chat_admins.go": 3, "AskAs chat_first_members.go": 1, "AskAs chat_mentions.go": 3,
		"AskAs chat_read.go": 1, "AskAs chat_thread_tasks.go": 1,
		"StartAs spawn_chat.go": 2, "StartAs spawn_chat_places.go": 1,
		"httpRequestAsAgent for_chat.go": 1, "httpRequestAsAgent for_chat_peer.go": 1,
		"httpRequestAsAgent federation_teleport.go": 1, "httpRequestAsAgent federation_teleport_backup.go": 1,
		"chatStartRequest for_chat.go": 1, "chatStartRequest federation_spawn_chat.go": 1,
	}
	got := map[string]int{}
	for f, a := range parsedSources(t) {
		ast.Inspect(a, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if n.Sel.Name == "AskAs" || n.Sel.Name == "StartAs" {
					got[n.Sel.Name+" "+f]++
				}
			case *ast.Ident:
				if n.Name == "httpRequestAsAgent" || n.Name == "chatStartRequest" {
					got[n.Name+" "+f]++
				}
			}
			return true
		})
	}
	// Where the two are declared.
	got["httpRequestAsAgent federation_teleport.go"]--
	got["chatStartRequest for_chat_peer.go"]--
	maps.DeleteFunc(got, func(_ string, n int) bool { return n == 0 })
	assert.Equal(t, want, got)
}

// An entry that nobody handed in is named, and serve doesn't start.
func TestForChat_WhatIsMissingIsNamed(t *testing.T) {
	require.NoError(t, checkChat(), "a test program hands both lists in")
	chat, agentd := theChat, need
	t.Cleanup(func() { theChat, need = chat, agentd })
	theChat.Groups.RequireDelete = nil
	need.Rights.Denied = nil
	err := CheckFiles()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Groups.RequireDelete")
	assert.Contains(t, err.Error(), "for the chat: Rights.Denied")

	theChat, need = chatseam.Chat{}, chatseam.Agentd{}
	missing := append(chatseam.Missing(theChat), chatseam.Missing(need)...)
	assert.Contains(t, missing, "Snapshot")
	assert.Greater(t, len(missing), 100)
}

// Undecided is no yes, at either place that sees what the grants say rather than asks for a right.
func TestForChat_UndecidedIsNoYes(t *testing.T) {
	setupTestDB(t)
	inner := need
	t.Cleanup(func() { need = inner })
	var is core.PermResolution
	need.Rights.Verdict = func(*http.Request, string, string) core.PermResolution { return is }
	need.Rights.Unscoped = need.Rights.Verdict

	_, err := db.CreateAgentGroup("others", "")
	require.NoError(t, err)
	c := &db.ChatChannel{ID: "ch_x"}
	for _, conv := range []string{"conv-a", "conv-b"} {
		_, _, err = db.EnsureAgentForConv(conv, "test")
		require.NoError(t, err)
	}
	by, err := agentHereByConv("conv-a")
	require.NoError(t, err)
	require.True(t, by.Agent())
	for _, one := range []struct {
		is  core.PermResolution
		yes bool
	}{{permAllow, true}, {core.PermUndecided, false}, {core.PermDeny, false}} {
		is = one.is
		groups, err := chatListedGroups(need.Who.AskAs("conv-a"), by)
		require.NoError(t, err)
		assert.Equal(t, one.yes, len(groups) > 0, "groups to look in, with %v", is)
		may, err := chatMayAsk(by.ID, "conv-b", false, c)
		require.NoError(t, err)
		assert.Equal(t, one.yes, may, "asking somebody in, with %v", is)
	}
}

// Nothing is a plain nil. A nil pointer of the chat's own type in an interface is not nil: agentd
// would take it for a thread, or a notice, and use it. assert.Nil sees no difference, == does.
func TestForChat_NothingIsNil(t *testing.T) {
	setupTestDB(t)
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	req := &spawnRequest{requestedTask: "a task"}
	require.Nil(t, req.resolveChatStart(httptest.NewRecorder(), r))
	assert.True(t, req.chat == nil, "a spawn without a thread")
	assert.True(t, spawnChatView(req.chat) == nil)

	m := &db.AgentMessage{ID: 1}
	wake, err := theChat.Notices.Of(m)
	require.NoError(t, err)
	assert.True(t, wake == nil, "a message that is no notice")
	assert.True(t, theChat.Notices.OfThere(m) == nil)
	assert.True(t, theChat.Notices.FillThere(m, nil) == nil)
	assert.True(t, theChat.Snapshot(&config.Config{}) == nil, "the chat is off")
}
