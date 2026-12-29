package db

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A file of the version before is opened as any installation's is: its posts stay and answer nothing
// in particular, and new ones can.
func TestMigrateV409toV410_ChatReplyTo(t *testing.T) {
	d := fixtureDBAt(t, 409)
	mustExec(t, d, `INSERT INTO agent_groups(id, name, created_at) VALUES (7, 'crew', 1)`)
	mustExec(t, d, `INSERT INTO chat_channels(id, kind, group_id, name, created_at, last_seq, version) VALUES ('ch_0000000000aa', 'topic', 7, 'plans', 1, 2, 2)`)
	mustExec(t, d, `INSERT INTO chat_posts(id, channel_id, seq, root_id, author, body, version, created_at)
		VALUES ('po_0000000000aa', 'ch_0000000000aa', 1, NULL, 'operator', 'the plan', 1, 1), ('po_0000000000ab', 'ch_0000000000aa', 2, 'po_0000000000aa', 'operator', 'go', 2, 2)`)
	var seq int
	var file string
	require.NoError(t, d.QueryRow(`SELECT seq, file FROM pragma_database_list WHERE name = 'main'`).Scan(&seq, &file))
	require.NoError(t, d.Close())
	setupTestDB(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(DBPath()), 0o700))
	copyFixture(t, file, DBPath())
	_, err := Open()
	require.NoError(t, err)

	old, err := GetChatPost("po_0000000000ab")
	require.NoError(t, err)
	assert.Equal(t, "go", old.Body)
	assert.Empty(t, old.InReplyTo)
	p, _, err := AddChatPost(NewChatPost{ChannelID: old.ChannelID, ReplyTo: old.RootID, InReplyTo: old.ID, Author: ChatOperator, Body: "done"})
	require.NoError(t, err)
	assert.Equal(t, old.ID, p.InReplyTo)
}
