package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A long list is cut at 50 and says how many are left out; --all prints it whole.
func TestChatFirst(t *testing.T) {
	long := make([]int, 60)
	for _, tc := range []struct {
		list        []int
		all         bool
		shown, more int
	}{{long, false, 50, 10}, {long, true, 60, 0}, {long[:50], false, 50, 0}, {nil, false, 0, 0}} {
		shown, more := chatFirst(tc.list, tc.all)
		assert.Len(t, shown, tc.shown)
		assert.Equal(t, tc.more, more)
	}
}
