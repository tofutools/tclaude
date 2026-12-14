package session

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeClock is an injected clock the tests move by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func tableOf(n int) procTable {
	return procTable{parent: map[int]int{n: 1}, cmdline: func(int) string { return "" }}
}

// TestSharedProcTable_OneReadPerWindow: any number of sessions reconciling
// inside one window cost one table read; a snapshot older than the window,
// or older than a caller's notBefore, is replaced.
func TestSharedProcTable_OneReadPerWindow(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000, 0)}
	var reads atomic.Int32
	s := newSharedProcTable(func() (procTable, bool) { return tableOf(int(reads.Add(1))), true }, clock.now, time.Second)

	launched := clock.now().Add(-time.Minute)
	for i := 0; i < 50; i++ {
		_, ok := s.get(launched)
		require.True(t, ok)
		clock.add(10 * time.Millisecond)
	}
	assert.Equal(t, int32(1), reads.Load(), "50 sessions inside one second share one read")

	// A shell launched after the snapshot's read started: the snapshot may
	// not hold it, so it must not be judged from it.
	table, _ := s.get(clock.now())
	assert.Equal(t, int32(2), reads.Load())
	assert.Contains(t, table.parent, 2)

	clock.add(time.Second)
	s.get(launched)
	assert.Equal(t, int32(3), reads.Load(), "a snapshot a window old is read again")
}

// TestSharedProcTable_FailureIsNotCached: a failed read reports ok=false
// to its caller and the next caller reads again.
func TestSharedProcTable_FailureIsNotCached(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000, 0)}
	var reads atomic.Int32
	s := newSharedProcTable(func() (procTable, bool) {
		if reads.Add(1) == 1 {
			return procTable{}, false
		}
		return tableOf(7), true
	}, clock.now, time.Second)

	_, ok := s.get(time.Time{})
	assert.False(t, ok, "cannot read is not nothing running")
	table, ok := s.get(time.Time{})
	assert.True(t, ok)
	assert.Contains(t, table.parent, 7)
	assert.Equal(t, int32(2), reads.Load())
}

// TestSharedProcTable_ConcurrentCallersCoalesce: callers arriving while a
// read is in flight wait for it instead of forking their own.
func TestSharedProcTable_ConcurrentCallersCoalesce(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000, 0)}
	release := make(chan struct{})
	var reads atomic.Int32
	s := newSharedProcTable(func() (procTable, bool) {
		reads.Add(1)
		<-release
		return tableOf(9), true
	}, clock.now, time.Second)

	const callers = 20
	var wg sync.WaitGroup
	results := make(chan bool, callers)
	start := func() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			table, ok := s.get(time.Unix(999, 0))
			results <- ok && table.parent[9] == 1
		}()
	}
	start()
	require.Eventually(t, func() bool { return reads.Load() == 1 }, 5*time.Second, time.Millisecond)
	for i := 1; i < callers; i++ {
		start()
	}
	require.Eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.joined == callers-1
	}, 5*time.Second, time.Millisecond, "every later caller joins the read in flight")
	close(release)
	wg.Wait()
	close(results)
	for ok := range results {
		assert.True(t, ok)
	}
	assert.Equal(t, int32(1), reads.Load())
}

// TestSharedProcTable_InflightTooOldStartsAnother: a caller whose shell was
// launched after the in-flight read started does not join it.
func TestSharedProcTable_InflightTooOldStartsAnother(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000, 0)}
	release := make(chan struct{})
	var reads atomic.Int32
	s := newSharedProcTable(func() (procTable, bool) {
		if reads.Add(1) == 1 {
			<-release
		}
		return tableOf(int(reads.Load())), true
	}, clock.now, time.Second)

	first := make(chan struct{})
	go func() { s.get(time.Time{}); close(first) }()
	require.Eventually(t, func() bool { return reads.Load() == 1 }, 5*time.Second, time.Millisecond)
	clock.add(5 * time.Millisecond)
	table, ok := s.get(clock.now()) // launched after the first read started
	require.True(t, ok)
	assert.Equal(t, int32(2), reads.Load())
	assert.Contains(t, table.parent, 2)
	close(release)
	<-first
	// The newer snapshot stays cached; the older read finishing later does
	// not replace it.
	s.get(clock.now())
	assert.Equal(t, int32(2), reads.Load())
}

// TestSharedProcTable_PanickingReadReleasesCallers: a read that panics is
// cleared as the read in flight, so the next caller reads again instead of
// waiting on it forever.
func TestSharedProcTable_PanickingReadReleasesCallers(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000, 0)}
	var reads atomic.Int32
	s := newSharedProcTable(func() (procTable, bool) {
		if reads.Add(1) == 1 {
			panic("ps went away")
		}
		return tableOf(5), true
	}, clock.now, time.Second)

	assert.Panics(t, func() { s.get(time.Time{}) })
	table, ok := s.get(time.Time{})
	assert.True(t, ok)
	assert.Contains(t, table.parent, 5)
	assert.Equal(t, int32(2), reads.Load())
}
