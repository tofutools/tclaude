package agentd

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseBrokerPaneList(t *testing.T) {
	out := "spwn-a|%1|75501|0|gen-a\n" +
		"spwn-dead|%2|100|1|gen-dead\n" +
		"multi|%3|200|0|gen-m\n" +
		"multi|%4|201|0|gen-m\n" +
		"garbage\n" +
		"|%5|1|0|x\n"
	table := parseBrokerPaneList(out)
	require.Len(t, table, 3)
	assert.Equal(t, brokerPaneEntry{paneID: "%1", panePID: 75501, generation: "gen-a", panes: 1}, table["spwn-a"])
	assert.True(t, table["spwn-dead"].dead)
	assert.Equal(t, 2, table["multi"].panes, "a second pane for the same session is counted, not overwritten")
	assert.Equal(t, 200, table["multi"].panePID)
}

func feedBrokerPaneCache(t *testing.T, table map[string]brokerPaneEntry) *atomic.Int32 {
	t.Helper()
	prev := brokerPaneListFn
	t.Cleanup(func() { brokerPaneListFn = prev; resetBrokerPaneCache() })
	resetBrokerPaneCache()
	var reads atomic.Int32
	brokerPaneListFn = func() (map[string]brokerPaneEntry, error) {
		reads.Add(1)
		return table, nil
	}
	return &reads
}

// Only a pane the proof could trust as-is is served from the cache; every
// other state is a miss so the live probe decides. This is what keeps a
// stale table safe: it can only ever confirm facts fixed for a pane's
// lifetime, never overrule a live answer about a pane in flux.
func TestCachedBrokerPane_HitAndMissConditions(t *testing.T) {
	feedBrokerPaneCache(t, map[string]brokerPaneEntry{
		"live":    {paneID: "%1", panePID: 7104, generation: "gen", panes: 1},
		"dead":    {paneID: "%2", panePID: 7105, generation: "gen", panes: 1, dead: true},
		"multi":   {paneID: "%3", panePID: 7106, generation: "gen", panes: 2},
		"nopid":   {paneID: "%4", panePID: 0, generation: "gen", panes: 1},
		"badpane": {paneID: "x", panePID: 7107, generation: "gen", panes: 1},
	})

	pane, ok := cachedBrokerPane("live", "gen")
	require.True(t, ok)
	assert.Equal(t, lifecyclePaneProbe{state: paneProbeLive, paneID: "%1", panePID: 7104, generation: "gen"}, pane)

	for _, tc := range []struct{ session, gen, why string }{
		{"live", "other-gen", "generation mismatch: the pane was relaunched, probe it"},
		{"live", "", "no expected generation: nothing to match against"},
		{"absent", "gen", "unknown session: spawned inside the TTL, probe it"},
		{"dead", "gen", "a dead pane is never confirmed from cache"},
		{"multi", "gen", "several panes are ambiguous; the probe targets the active one"},
		{"nopid", "gen", "no usable pid"},
		{"badpane", "gen", "malformed pane id"},
		{"", "gen", "empty session"},
	} {
		_, ok := cachedBrokerPane(tc.session, tc.gen)
		assert.False(t, ok, tc.why)
	}
}

// brokerPaneFacts is the seam the proof calls: cache first, probe on miss,
// and it says which answered.
func TestBrokerPaneFacts_CacheFirstProbeOnMiss(t *testing.T) {
	feedBrokerPaneCache(t, map[string]brokerPaneEntry{
		"cached": {paneID: "%1", panePID: 7104, generation: "gen", panes: 1},
	})
	prevProbe := brokerLivePaneProbe
	t.Cleanup(func() { brokerLivePaneProbe = prevProbe })
	probed := 0
	brokerLivePaneProbe = func(tmux string) (lifecyclePaneProbe, error) {
		probed++
		if tmux == "fresh" {
			return lifecyclePaneProbe{state: paneProbeLive, paneID: "%9", panePID: 9000, generation: "gen"}, nil
		}
		return lifecyclePaneProbe{state: paneProbeUnknown}, errors.New("no such session")
	}

	pane, source, err := brokerPaneFacts("cached", "gen")
	require.NoError(t, err)
	assert.Equal(t, "cache", source)
	assert.Equal(t, 7104, pane.panePID)
	assert.Zero(t, probed, "a cache hit costs no tmux round trip")

	pane, source, err = brokerPaneFacts("fresh", "gen")
	require.NoError(t, err)
	assert.Equal(t, "probe", source)
	assert.Equal(t, 9000, pane.panePID)
	assert.Equal(t, 1, probed)

	_, source, err = brokerPaneFacts("cached", "relaunched-gen")
	assert.Error(t, err, "a generation the cache does not confirm falls through to the probe, which decides")
	assert.Equal(t, "probe", source)
}

// The one tmux call the cache costs must not scale with the agent count:
// concurrent requests inside the TTL share ONE list-panes, and a failed
// read is a miss for that caller without poisoning the table.
func TestCachedBrokerPanes_SingleFlightAndFailureIsAMiss(t *testing.T) {
	prev := brokerPaneListFn
	t.Cleanup(func() { brokerPaneListFn = prev; resetBrokerPaneCache() })
	resetBrokerPaneCache()

	var reads atomic.Int32
	release := make(chan struct{})
	brokerPaneListFn = func() (map[string]brokerPaneEntry, error) {
		reads.Add(1)
		<-release
		return map[string]brokerPaneEntry{"s": {paneID: "%1", panePID: 5, generation: "g", panes: 1}}, nil
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok := cachedBrokerPane("s", "g")
			assert.True(t, ok)
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	assert.EqualValues(t, 1, reads.Load(), "twenty concurrent proofs share one list-panes")
	_, ok := cachedBrokerPane("s", "g")
	assert.True(t, ok)
	assert.EqualValues(t, 1, reads.Load(), "inside the TTL nothing is re-read")

	// Expire and make the read fail: the caller is still served the briefly
	// stale table, but the failed refresh drops it, so a tmux server that
	// went away is never answered from its last table.
	brokerPaneCache.mu.Lock()
	brokerPaneCache.taken = time.Now().Add(-brokerPaneCacheTTL)
	brokerPaneCache.mu.Unlock()
	brokerPaneListFn = func() (map[string]brokerPaneEntry, error) { return nil, errors.New("tmux wedged") }
	_, ok = cachedBrokerPane("s", "g")
	assert.True(t, ok, "a briefly stale table is still served")
	waitBackground()
	_, ok = cachedBrokerPane("s", "g")
	assert.False(t, ok, "after a failed refresh the table is gone, so the probe decides")
}

// A table older than brokerPaneCacheMaxStale is never served: a pane pid in
// it may since have been reused. The request misses (the live probe decides)
// and a refresh starts.
func TestCachedBrokerPanes_TooOldATableIsAMiss(t *testing.T) {
	reads := feedBrokerPaneCache(t, map[string]brokerPaneEntry{"s": {paneID: "%1", panePID: 5, generation: "g", panes: 1}})
	_, ok := cachedBrokerPane("s", "g")
	require.True(t, ok)
	brokerPaneCache.mu.Lock()
	brokerPaneCache.taken = time.Now().Add(-brokerPaneCacheMaxStale)
	brokerPaneCache.mu.Unlock()
	_, ok = cachedBrokerPane("s", "g")
	assert.False(t, ok, "a table past the staleness bound is not served")
	waitBackground()
	assert.EqualValues(t, 2, reads.Load(), "the miss started a refresh")
	_, ok = cachedBrokerPane("s", "g")
	assert.True(t, ok, "the refreshed table is served again")
}

// Once a table exists a proof never waits on tmux: an expired table is
// served at once while ONE background list-panes replaces it, however many
// proofs arrive meanwhile.
func TestCachedBrokerPanes_ExpiredTableIsServedWhileOneRefreshRuns(t *testing.T) {
	prev := brokerPaneListFn
	t.Cleanup(func() { brokerPaneListFn = prev; resetBrokerPaneCache() })
	resetBrokerPaneCache()
	brokerPaneListFn = func() (map[string]brokerPaneEntry, error) {
		return map[string]brokerPaneEntry{"s": {paneID: "%1", panePID: 5, generation: "old", panes: 1}}, nil
	}
	_, ok := cachedBrokerPane("s", "old")
	require.True(t, ok, "cold start loads inline")

	var reads atomic.Int32
	release := make(chan struct{})
	brokerPaneListFn = func() (map[string]brokerPaneEntry, error) {
		reads.Add(1)
		<-release // a wedged tmux server
		return map[string]brokerPaneEntry{"s": {paneID: "%1", panePID: 5, generation: "new", panes: 1}}, nil
	}
	brokerPaneCache.mu.Lock()
	brokerPaneCache.taken = time.Now().Add(-brokerPaneCacheTTL)
	brokerPaneCache.mu.Unlock()

	served := make(chan bool, 20)
	for range 20 {
		go func() { _, ok := cachedBrokerPane("s", "old"); served <- ok }()
	}
	for range 20 {
		select {
		case ok := <-served:
			assert.True(t, ok, "the stale table answers")
		case <-time.After(5 * time.Second):
			t.Fatal("a proof waited on the refresh")
		}
	}
	close(release)
	waitBackground()
	assert.EqualValues(t, 1, reads.Load(), "twenty proofs on an expired table start one refresh")
	_, ok = cachedBrokerPane("s", "new")
	assert.True(t, ok, "the refreshed table is served afterwards")
}

// swapStartIdentityForTest makes pid's start identity read as whatever ids
// holds for it (an error when absent).
func swapStartIdentityForTest(t *testing.T, ids map[int]string) {
	t.Helper()
	prev := brokerProcessStartIdentity
	t.Cleanup(func() { brokerProcessStartIdentity = prev })
	brokerProcessStartIdentity = func(pid int) (string, time.Time, error) {
		if id, ok := ids[pid]; ok {
			return id, time.Time{}, nil
		}
		return "", time.Time{}, errors.New("no such process")
	}
}

// A cached pane is served only while the process at its pid is the one the
// table recorded. A pane that died and whose pid another process took is a
// miss inside the TTL, so the stale table can never prove a caller under the
// new process; the live probe decides.
func TestCachedBrokerPane_ReusedPanePidIsAMiss(t *testing.T) {
	ids := map[int]string{5: "boot-1"}
	swapStartIdentityForTest(t, ids)
	feedBrokerPaneCache(t, map[string]brokerPaneEntry{"s": {paneID: "%1", panePID: 5, generation: "g", panes: 1}})
	_, ok := cachedBrokerPane("s", "g")
	require.True(t, ok, "the recorded pane process is still there")

	ids[5] = "boot-2" // the pane died and another process got pid 5
	_, ok = cachedBrokerPane("s", "g")
	assert.False(t, ok, "a reused pane pid is not proof")

	delete(ids, 5) // and gone altogether
	_, ok = cachedBrokerPane("s", "g")
	assert.False(t, ok, "a pane pid with no process is not proof")
}

// A pane whose start identity could not be read when the table was taken
// is never served from it.
func TestCachedBrokerPane_UnreadableStartIdentityIsAMiss(t *testing.T) {
	swapStartIdentityForTest(t, map[int]string{})
	feedBrokerPaneCache(t, map[string]brokerPaneEntry{"s": {paneID: "%1", panePID: 5, generation: "g", panes: 1}})
	_, ok := cachedBrokerPane("s", "g")
	assert.False(t, ok)
}

// A pid reused after tmux listed it but before the refresh read its start
// identity would pin the new process's identity to the old pane's facts.
// Such a process started after the listing, so it is stamped unknown and the
// pane misses until the next refresh.
func TestCachedBrokerPane_PidReusedDuringTheListingIsAMiss(t *testing.T) {
	prev := brokerProcessStartIdentity
	t.Cleanup(func() { brokerProcessStartIdentity = prev })
	brokerProcessStartIdentity = func(int) (string, time.Time, error) {
		return "reused", time.Now(), nil // started just now: after the listing
	}
	feedBrokerPaneCache(t, map[string]brokerPaneEntry{"s": {paneID: "%1", panePID: 5, generation: "g", panes: 1}})
	_, ok := cachedBrokerPane("s", "g")
	assert.False(t, ok, "a process younger than the listing is not proof")

	brokerProcessStartIdentity = func(int) (string, time.Time, error) {
		return "old", time.Now().Add(-time.Hour), nil
	}
	resetBrokerPaneCache()
	_, ok = cachedBrokerPane("s", "g")
	assert.True(t, ok, "a process that held the pid through the listing is")
}
