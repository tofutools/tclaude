package agentwire

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The dashboard's page tests go through the same cases (jstest/chat-spoiler.test.mjs).
func TestChatWithoutSpoilers(t *testing.T) {
	raw, err := os.ReadFile("testdata/chat_spoilers.json")
	require.NoError(t, err)
	var cases []struct{ Text, Short string }
	require.NoError(t, json.Unmarshal(raw, &cases))
	require.NotEmpty(t, cases)
	for _, c := range cases {
		assert.Equal(t, c.Short, ChatWithoutSpoilers(c.Text), "%q", c.Text)
	}
}
