package agentd

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Whether the chat is on is settled before anything tells of what links open and before another machine
// can ask: coming on by itself it shuts them first.
func TestServe_SettlesTheChatBeforeTheLinks(t *testing.T) {
	source, err := os.ReadFile("serve.go")
	require.NoError(t, err)
	_, work, found := strings.Cut(string(source), "startWork := func() error {")
	require.True(t, found)
	last := -1
	for _, call := range []string{"theChat.Upkeep.Decide()", "theChat.Upkeep.TellOfLinks()", "theChat.Upkeep.RunLinksNotice(", "startFederation()"} {
		at := strings.Index(work, "\n\t\t"+call)
		if at < 0 {
			at = strings.Index(work, "\n\t\tgo "+call)
		}
		assert.Greater(t, at, last, call)
		last = at
	}
}
