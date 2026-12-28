package agentd

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// While a notice is being sent, whoever wants to change a message waits, and not for ever.
func TestTryLockNotices(t *testing.T) {
	setupTestDB(t)
	sending := lockNotices("conv-1")
	_, ok := tryLockNotices("conv-1", time.Millisecond)
	assert.False(t, ok)
	other, ok := tryLockNotices("conv-2", 0)
	require.True(t, ok)
	other()
	sending()
	unlock, ok := tryLockNotices("conv-1", 0)
	require.True(t, ok)
	unlock()
	assert.Empty(t, noticeLocks)
}
