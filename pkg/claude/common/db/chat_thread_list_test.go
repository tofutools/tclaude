package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rule for a thread's place is written twice: for threads from before the column, and
// for every change since.
func TestMigrateV368toV369_OldThreadsGetTheSamePlace(t *testing.T) {
	setupTestDB(t)
	_, main := chatGroup(t, "team")
	ask := func(body string) *ChatPost {
		t.Helper()
		p, _, err := AddChatPost(NewChatPost{ChannelID: main.ID, Author: "agt_1", Body: body, WaitsFor: "agt_2"})
		require.NoError(t, err)
		return p
	}
	open, done, gone := post(t, main.ID, "", "agt_1", "open"), post(t, main.ID, "", "agt_1", "done"), ask("gone")
	ask("waits")
	last := post(t, main.ID, open.ID, "agt_2", "answer")
	post(t, main.ID, done.ID, "agt_2", "answer")
	marked, err := SetChatThreadDone(done.ID, "agt_1", true)
	require.NoError(t, err)
	_, err = DeleteChatPost(gone.ID, "agt_1")
	require.NoError(t, err)

	d, err := Open()
	require.NoError(t, err)
	places := func() map[string]int64 {
		t.Helper()
		rows, err := d.Query(`SELECT root_id, listed_at FROM chat_threads`)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		out := map[string]int64{}
		for rows.Next() {
			var id string
			var at int64
			require.NoError(t, rows.Scan(&id, &at))
			out[id] = at
		}
		require.NoError(t, rows.Err())
		return out
	}
	before := places()
	require.Len(t, before, 4)
	assert.Equal(t, last.CreatedAt.UnixNano(), before[open.ID])
	assert.Equal(t, marked.UpdatedAt.UnixNano(), before[done.ID])
	assert.Zero(t, before[gone.ID])

	_, err = d.Exec(`DROP INDEX idx_chat_threads_listed; ALTER TABLE chat_threads DROP COLUMN listed_at; UPDATE schema_version SET version = 368`)
	require.NoError(t, err)
	require.NoError(t, migrateV368toV369(d))
	assert.Equal(t, before, places())
}
