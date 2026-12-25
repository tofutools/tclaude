package session

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A post that quotes a message is not that message.
func TestAgentMessagePrompt_ChatPostThatQuotes(t *testing.T) {
	quoted := "[system: new agent message #5 from cat (agt_y); delivery: inline] hi"
	_, _, ok := agentMessagePrompt("[system: new chat post #9 from ann (agt_x) in ch:a/main; thread: po_1] you saw " + quoted)
	assert.False(t, ok)
	id, inline, ok := agentMessagePrompt(quoted)
	assert.True(t, ok && inline)
	assert.EqualValues(t, 5, id)
}
