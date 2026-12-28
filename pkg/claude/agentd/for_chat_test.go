package agentd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
)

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
	for _, path := range daemonSourceFiles(t) {
		f := filepath.Base(path)
		if strings.HasPrefix(f, "testonly_") {
			continue
		}
		a, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		require.NoError(t, err)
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
	chat := theChat
	t.Cleanup(func() { theChat = chat })
	theChat.Groups.RequireDelete = nil
	theChat.Missing = func() []string {
		lacks := ForChat()
		lacks.Rights.Denied = nil
		return chatseam.Missing(lacks)
	}
	err := CheckFiles()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Groups.RequireDelete")
	assert.Contains(t, err.Error(), "for the chat: Rights.Denied")

	theChat.Missing = nil
	assert.ErrorContains(t, CheckFiles(), "Missing")

	missing := append(chatseam.Missing(chatseam.Chat{}), chatseam.Missing(chatseam.Agentd{})...)
	assert.Contains(t, missing, "Snapshot")
	assert.Greater(t, len(missing), 100)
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
