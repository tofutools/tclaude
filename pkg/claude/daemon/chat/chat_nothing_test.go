package chat

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// jstest/chat-tab-nothing.test.mjs reads the same cases.
func TestChatSaysNothing(t *testing.T) {
	raw, err := os.ReadFile("../../agentd/testdata/chat-nothing.json")
	require.NoError(t, err)
	var cases []struct {
		Text    string
		Names   []string
		Nothing bool
		Named   []string
	}
	require.NoError(t, json.Unmarshal(raw, &cases))
	require.NotEmpty(t, cases)
	for _, c := range cases {
		nothing, named := chatSaysNothing(c.Text, c.Names)
		assert.Equal(t, c.Nothing, nothing, "%q", c.Text)
		assert.ElementsMatch(t, c.Named, named, "%q", c.Text)
	}
}
