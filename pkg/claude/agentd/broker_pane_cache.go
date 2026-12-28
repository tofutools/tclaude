package agentd

import (
	"strconv"
	"strings"
	"sync"
	"time"
)

// --- shared pane-facts cache for the brokered proof ---
//
// proveTclaudeLayerCaller needs three facts about the claimed session's
// pane: its pid, whether it is dead, and the launch generation tclaude
// stamped on it at spawn. It used to fetch them with one `tmux
// display-message` per brokered request — a round trip to the single-
// threaded tmux server for every statusline render and every hook event,
// for facts that change only at spawn. With ten or twenty agents that was
// a steady stream of tmux calls competing with the panes' own output.
//
// One `tmux list-panes -a` returns the same facts for every pane at once.
// This cache runs it at most once per brokerPaneCacheTTL, single-flight, so
// the cost is flat in the agent count, and the proof reads its facts from
// the cached table. A cache MISS — the session is absent, has more than one
// pane, reads dead, or carries a different generation — falls back to the
// direct probe, so a session spawned or relaunched inside the TTL is still
// proved against live tmux.
//
// Why a briefly stale table is safe here (see brokerPaneCacheMaxStale for
// the bound): pane pid and generation are fixed for a
// pane's lifetime. A stale "live" for a pane that just died cannot pass the
// proof, because a dead pane shell's children are reparented and the pane
// pid is then not an ancestor of the caller. A stale "absent" or "dead" for
// a live pane is exactly the fallback case.

// brokerPaneListFormat is the list-panes format the cache reads. Change it
// together with the simulator's model of it in pkg/testdata/testharness.
const brokerPaneListFormat = "#{session_name}|#{pane_id}|#{pane_pid}|#{pane_dead}|#{@tclaude_exit_generation}"

// brokerPaneCacheTTL bounds how stale the shared table may be. Within it a
// long-lived pane's facts do not change; a new pane misses and is probed.
const brokerPaneCacheTTL = 2 * time.Second

// brokerPaneEntry is one session's pane as list-panes reported it.
type brokerPaneEntry struct {
	paneID     string
	panePID    int
	dead       bool
	generation string
	// panes counts the panes list-panes reported for the session. The
	// direct probe targets the active pane of the current window; a
	// session with several panes is ambiguous here and is probed instead.
	panes int
	// startID is the pane process's start identity when the table was
	// read (brokerProcessStartIdentity). A cached entry is served only while
	// the live process at panePID still has it, so a pane that died and
	// whose pid was reused by another process is a miss, however briefly
	// the table is stale. startIDUnknown when it could not be read.
	startID string
}

// startIDUnknown marks a start identity that could not be read; it matches
// no live process, so the entry is never served.
const startIDUnknown = "?"

// brokerProcessStartIdentity reads a process's start identity and when it
// started, without a subprocess (/proc/<pid>/stat on Linux, sysctl on
// macOS): the same pid with a different identity is a different process.
// Indirected for tests, whose process trees are synthetic.
var brokerProcessStartIdentity = readBrokerProcessStart

// brokerListStartMargin absorbs clock granularity and small clock steps when
// stampStartID compares a process's start with the time a table was listed.
const brokerListStartMargin = time.Second

// stampStartID returns the start identity of pid for a table listed at
// listedAt. A process that started at or after the listing (less a margin)
// may have taken the pid after tmux or ps reported its predecessor, so its
// identity would be pinned to the predecessor's facts: such a pid is stamped
// unknown and misses until the next refresh. A process that started before
// the listing held the pid throughout it, so the listed line was its own.
func stampStartID(pid int, listedAt time.Time) string {
	id, started, err := brokerProcessStartIdentity(pid)
	if err != nil || id == "" || !started.Before(listedAt.Add(-brokerListStartMargin)) {
		return startIDUnknown
	}
	return id
}

// sameProcessStarted reports whether pid is still the process whose start
// identity was recorded as startID. An entry recorded without one (only
// tests build such tables) is taken as-is.
func sameProcessStarted(pid int, startID string) bool {
	if startID == "" {
		return true
	}
	live, _, err := brokerProcessStartIdentity(pid)
	return err == nil && live != "" && live == startID
}

// brokerPaneListFn is the whole-table read behind the cache, indirected so
// tests can turn the cache off (TestMain does, so the existing proofs keep
// exercising the direct probe) or feed it a fixed table.
var brokerPaneListFn = listBrokerPanes

var brokerPaneCache struct {
	mu      sync.Mutex
	table   map[string]brokerPaneEntry
	taken   time.Time
	loading bool
	done    chan struct{}
}

func listBrokerPanes() (map[string]brokerPaneEntry, error) {
	out, err := tmuxOutputWithTimeout("list-panes", "-a", "-F", brokerPaneListFormat)
	if err != nil {
		return nil, err
	}
	return parseBrokerPaneList(string(out)), nil
}

// parseBrokerPaneList parses brokerPaneListFormat lines. A session with
// several panes keeps its first pane's facts and a panes count above one,
// which cachedBrokerPane treats as a miss.
func parseBrokerPaneList(out string) map[string]brokerPaneEntry {
	table := map[string]brokerPaneEntry{}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(strings.TrimSpace(line), "|")
		if len(parts) != 5 || parts[0] == "" {
			continue
		}
		e, seen := table[parts[0]]
		if seen {
			e.panes++
			table[parts[0]] = e
			continue
		}
		pid, _ := strconv.Atoi(parts[2])
		table[parts[0]] = brokerPaneEntry{
			paneID: parts[1], panePID: pid, dead: parts[3] == "1", generation: parts[4], panes: 1,
		}
	}
	return table
}

// brokerPaneCacheMaxStale bounds how old a table may be when served while
// its refresh runs. Within it, pane facts cannot have changed in a way the
// proof would miss (a dead pane's pid is not yet anyone's ancestor). Past
// it a pid may have been reused, so the table is not served at all.
const brokerPaneCacheMaxStale = 10 * time.Second

// cachedBrokerPanes serves the shared table. A request does not wait on
// tmux once a table exists: a table older than brokerPaneCacheTTL is served
// as-is while one background refresh replaces it (stale-while-revalidate),
// up to brokerPaneCacheMaxStale; an older one is a miss (the live probe
// decides) while the refresh runs. A failed refresh drops the table, so a
// tmux server that went away is never answered from its last table. Only a
// request with no table at all (daemon start, after a failure) loads inline,
// single-flight; a failed inline read is a miss for that caller.
func cachedBrokerPanes() map[string]brokerPaneEntry {
	c := &brokerPaneCache
	for {
		c.mu.Lock()
		if c.table != nil {
			t, age := c.table, time.Since(c.taken)
			if age >= brokerPaneCacheTTL && !c.loading {
				c.loading = true
				c.done = make(chan struct{})
				goBackground(func() { refreshBrokerPanes() })
			}
			c.mu.Unlock()
			if age >= brokerPaneCacheMaxStale {
				return nil
			}
			return t
		}
		if c.loading {
			done := c.done
			c.mu.Unlock()
			<-done
			continue
		}
		c.loading = true
		c.done = make(chan struct{})
		c.mu.Unlock()
		return refreshBrokerPanes()
	}
}

// refreshBrokerPanes runs the one list-panes read the caller claimed
// (c.loading) and publishes it, or drops the table when the read failed.
func refreshBrokerPanes() map[string]brokerPaneEntry {
	c := &brokerPaneCache
	listedAt := time.Now()
	table, err := brokerPaneListFn()
	for session, e := range table {
		e.startID = stampStartID(e.panePID, listedAt)
		table[session] = e
	}
	c.mu.Lock()
	if err == nil && table != nil {
		c.table, c.taken = table, time.Now()
	} else {
		c.table = nil
	}
	c.loading = false
	close(c.done)
	c.mu.Unlock()
	if err != nil {
		return nil
	}
	return table
}

// cachedBrokerPane returns the cached facts for one session when they are
// usable for the proof: present, a single pane, alive, and carrying the
// generation the row expects. Anything else is a miss and the caller
// probes live tmux.
func cachedBrokerPane(tmuxSession, wantGeneration string) (lifecyclePaneProbe, bool) {
	if tmuxSession == "" || wantGeneration == "" {
		return lifecyclePaneProbe{}, false
	}
	e, ok := cachedBrokerPanes()[tmuxSession]
	if !ok || e.panes != 1 || e.dead || e.panePID <= 1 || e.generation != wantGeneration || !validLifecyclePaneID(e.paneID) {
		return lifecyclePaneProbe{}, false
	}
	if !sameProcessStarted(e.panePID, e.startID) {
		// The pane process is gone, and its pid may belong to another
		// process now; the live probe decides.
		return lifecyclePaneProbe{}, false
	}
	return lifecyclePaneProbe{state: paneProbeLive, paneID: e.paneID, panePID: e.panePID, generation: e.generation}, true
}

// brokerPaneFacts is what the proof calls: the cache first, the direct
// probe on a miss. source names which answered, for the slow-request log.
func brokerPaneFacts(tmuxSession, wantGeneration string) (pane lifecyclePaneProbe, source string, err error) {
	if p, ok := cachedBrokerPane(tmuxSession, wantGeneration); ok {
		return p, "cache", nil
	}
	p, err := brokerLivePaneProbe(tmuxSession)
	return p, "probe", err
}
