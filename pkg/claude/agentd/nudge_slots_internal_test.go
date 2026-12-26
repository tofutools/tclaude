package agentd

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// One post that wakes many agents reads the database for a few of them at a time, and
// reaches all.
func TestNudges_AFewAtATime(t *testing.T) {
	var running, most, done atomic.Int32
	full, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	old := drainNudge
	t.Cleanup(func() { drainNudge = old })
	drainNudge = func(nudgeTarget) {
		n := running.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		if int(n) == cap(nudgeSlots) {
			once.Do(func() { close(full) })
		}
		<-release
		running.Add(-1)
		done.Add(1)
	}
	for i := range 40 {
		enqueueAgentNudge(fmt.Sprintf("agt_slots_%d", i))
	}
	select {
	case <-full:
	case <-time.After(10 * time.Second):
		t.Error("the slots were never all in use")
	}
	close(release)
	WaitForBackgroundForTest()
	assert.EqualValues(t, 40, done.Load())
	assert.LessOrEqual(t, int(most.Load()), cap(nudgeSlots))
}
