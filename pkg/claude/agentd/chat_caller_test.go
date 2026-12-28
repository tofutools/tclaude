package agentd

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func daemonSources(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	out := map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || strings.HasPrefix(f, "testonly_") {
			continue
		}
		raw, err := os.ReadFile(f)
		require.NoError(t, err)
		out[f] = string(raw)
	}
	require.Contains(t, out, "chat_caller.go")
	return out
}

// Whose a request is gets decided in chat_caller.go. Whoever fills in a caller elsewhere can
// leave out what kind it is, or say the wrong one.
func TestChatCaller_IsMadeInOnePlace(t *testing.T) {
	literal := regexp.MustCompile(`chatCaller\{[^}]`)
	for f, src := range daemonSources(t) {
		if f != "chat_caller.go" {
			assert.Empty(t, literal.FindAllString(src, -1), "%s makes a chatCaller: use theOperator, agentHere, agentHereByConv, agentHereByID or chatCallerOf", f)
		}
	}
}

// A route of the chat outside chatRoutes has to be decided on by hand: TestChatCaller_EveryRoute
// does not go through it.
func TestChatCaller_NoRouteBesides(t *testing.T) {
	decided := map[string]string{
		"/api/chat/live":         "the dashboard's, through chatRoute",
		"/v1/groups/{name}/chat": "counts only, for whoever may delete the group's chat",
		// Of the dashboard alone, which has its own login.
		"/api/chat/skill":                       "installs the skill for the operator's agents",
		"/api/chat-posts/{post}/file-links/{n}": "a link to a file, by the rules for files",
		"/v1/federation/peers/human-chat":       "the operator's switch for a machine, through requireHuman",
	}
	route := regexp.MustCompile(`Handle(?:Func)?\("(?:[A-Z]+ )?(/(?:v1|api)/[^"]*\bchat\b[^"]*)"`)
	for f, src := range daemonSources(t) {
		for _, m := range route.FindAllStringSubmatch(src, -1) {
			assert.Contains(t, decided, m[1], "%s registers a chat route: put it in chatRoutes, or decide here who may use it", f)
		}
	}
}

// Nobody is the zero value, and a missing part of an agent makes nobody, never the operator.
func TestChatCaller_TheAbsenceOfAnAgentIsNotTheOperator(t *testing.T) {
	for name, c := range map[string]chatCaller{
		"zero": {}, "no conversation": agentHere("", "agt_a"), "no id": agentHere("conv", ""), "neither": agentHere("", ""),
	} {
		assert.False(t, c.operator(), name)
		assert.False(t, c.agent(), name)
		assert.False(t, c.here(), name)
	}
	assert.True(t, theOperator().operator())
	assert.False(t, theOperator().agent())
	assert.True(t, agentHere("conv", "agt_a").agent())
	assert.False(t, agentHere("conv", "agt_a").operator())

	for _, participant := range []string{"", db.ChatOperator, "peer:machine", "peer:machine/agent:agt_a"} {
		c, err := agentHereByID(participant)
		require.NoError(t, err)
		assert.Equal(t, chatNobody, c.kind, participant)
	}
}
