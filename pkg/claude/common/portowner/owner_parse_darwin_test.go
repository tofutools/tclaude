package portowner

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOwnerDescendsFrom(t *testing.T) {
	// 50 is the root, 60 its child, 90 a stranger. 70 and 91 are gone from ps.
	parents := map[int]int{50: 10, 60: 50, 90: 10, 10: 1}
	owners := parseListenerPIDs("p50\nR10\nf7\np70\nR60\nf7\np91\nR90\nf7\np60\nf7\n")
	assert.Equal(t, map[int]int{50: 10, 70: 60, 91: 90, 60: 0}, owners)
	for pid, want := range map[int]bool{50: true, 70: true, 60: true, 91: false} {
		assert.Equal(t, want, ownerDescendsFrom(pid, owners[pid], 50, parents), "pid %d", pid)
	}
	assert.False(t, ownerDescendsFrom(92, 1, 50, parents), "an orphan is nobody's")
}
