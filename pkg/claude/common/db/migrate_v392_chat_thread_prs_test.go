package db

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A database from before can be taken there, and back by dropping what is new. Then a thread has
// each pull request once, 20 at most, and deleting nothing of them deletes the thread.
func TestMigrateV391toV392_ChatThreadPRs(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`DROP TABLE chat_thread_prs; UPDATE schema_version SET version = 391`)
	require.NoError(t, err, "and so it can be migrated away from")
	require.NoError(t, migrateV391toV392(d))

	_, main := chatGroup(t, "team")
	p := post(t, main.ID, "", "agt_ann", "a plan")
	link := func(n int, summary, by string) (bool, error) {
		url := fmt.Sprintf("https://github.com/acme/shop/pull/%d", n)
		return LinkChatThreadPR(p.ID, ChatThreadPR{Key: url, URL: url, Summary: summary, By: by})
	}
	for n := range ChatThreadPRsMax {
		changed, err := link(n+1, "", "agt_ann")
		require.NoError(t, err)
		assert.True(t, changed)
	}
	_, err = link(99, "", "agt_ann")
	assert.ErrorContains(t, err, "at most 20")
	changed, err := link(1, "", "agt_bob")
	require.NoError(t, err)
	assert.False(t, changed, "it is there")
	changed, err = link(1, "not Bob's to say", "agt_bob")
	require.NoError(t, err)
	assert.False(t, changed)
	changed, err = link(1, "the button", "agt_ann")
	require.NoError(t, err)
	assert.True(t, changed)
	prs, err := ChatThreadPRs([]string{p.ID})
	require.NoError(t, err)
	require.Len(t, prs[p.ID], ChatThreadPRsMax)
	assert.Equal(t, []string{"the button", "agt_ann"}, []string{prs[p.ID][0].Summary, prs[p.ID][0].By})
}
