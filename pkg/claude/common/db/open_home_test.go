package db

import (
	"os/user"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenRefusesTheAccountsDatabase(t *testing.T) {
	account, err := user.Current()
	require.NoError(t, err)
	ResetForTest()
	t.Cleanup(ResetForTest)
	t.Setenv("HOME", account.HomeDir)
	assert.PanicsWithValue(t, "this test has the HOME of the account that runs it ("+account.HomeDir+") and would use the real ~/.tclaude there: "+
		`give it one of its own with t.Setenv("HOME", t.TempDir()), or the whole package with testhome.Run in TestMain`, func() { _, _ = Open() })
	t.Setenv("HOME", t.TempDir())
	_, err = Open()
	assert.NoError(t, err, "the refusal is not kept for the next test")
}
