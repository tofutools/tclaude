package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV404toV405_ChatPostWaking(t *testing.T) {
	setupTestDB(t)
	_, c := chatGroup(t, "alpha")
	d, err := Open()
	require.NoError(t, err)
	want := map[string]string{"@silent thanks": "silent", " @Only @ann go": "only", "@only.": "only", "thanks @silent": "", "@only-ann hi": "", "@silently": "", "hello": ""}
	ids := map[string]string{}
	for body := range want {
		p, _, err := AddChatPost(NewChatPost{ChannelID: c.ID, Author: ChatOperator, Body: body})
		require.NoError(t, err)
		ids[body] = p.ID
	}
	// The way back.
	_, err = d.Exec(`ALTER TABLE chat_posts DROP COLUMN waking; UPDATE schema_version SET version = 404`)
	require.NoError(t, err)
	require.NoError(t, migrateV404toV405(d))
	for body, word := range want {
		p, err := GetChatPost(ids[body])
		require.NoError(t, err)
		assert.Equal(t, word, p.Waking, body)
	}
}
