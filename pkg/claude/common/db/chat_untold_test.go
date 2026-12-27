package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// That nobody will answer is said of that question alone, and not of an older one that is open again.
func TestChatUntold_OfOneQuestionAlone(t *testing.T) {
	setupTestDB(t)
	_, open := chatGroup(t, "alpha")
	id, err := proto.NewIdentity()
	require.NoError(t, err)
	there := ChatElsewhere{Machine: id.ID(), Agent: "agt_ann"}.String()
	root := post(t, open.ID, "", "agt_carl", "shall we?")
	ask := func(who string) *ChatPost {
		p, _, err := AddChatPost(NewChatPost{ChannelID: open.ID, ReplyTo: root.ID, Author: "agt_carl", Body: "when?", WaitsFor: who})
		require.NoError(t, err)
		return p
	}
	state := func() ChatThread {
		threads, err := ChatThreadsOf([]*ChatPost{root})
		require.NoError(t, err)
		return threads[root.ID]
	}
	here := ask("agt_dave")
	_, err = EndChatQuestion(here.ID, "agt_carl", "", true)
	require.NoError(t, err)
	asked := ask(there)
	changed, err := SetChatUntold(ChatAskedThere{Thread: root.ID, Channel: open.ID, Question: asked.ID, Participant: there}, ChatUntoldRefused)
	require.NoError(t, err)
	require.True(t, changed)
	assert.Equal(t, ChatUntoldRefused, state().Untold)
	_, err = EndChatQuestion(asked.ID, "agt_carl", "", true)
	require.NoError(t, err)
	_, err = EndChatQuestion(here.ID, "agt_carl", "", false)
	require.NoError(t, err)
	assert.Equal(t, "agt_dave", state().WaitsFor)
	assert.Empty(t, state().Untold)
}
