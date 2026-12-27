package common

import (
	"os/user"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTclaudeDirIsNeverTheAccountsInATest(t *testing.T) {
	account, err := user.Current()
	require.NoError(t, err)
	t.Setenv("HOME", account.HomeDir)
	for name, dir := range map[string]func() string{"root": TclaudeDir, "data": TclaudeDataDir, "api": TclaudeAPIDir,
		"state": func() string { return TclaudeStatePath("config.json") }} {
		assert.Panics(t, func() { dir() }, name)
	}
	own := t.TempDir()
	t.Setenv("HOME", own)
	assert.Contains(t, TclaudeDir(), own)
}
