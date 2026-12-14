package session

import (
	"sync"
	"time"
)

// procTableMaxAge is how long one host-wide process-table snapshot serves
// every agent's background-work reconcile. It matches the reconcile's own
// per-session throttle (agentd's bgShellReconcileMinInterval), so with any
// number of agents the host pays at most about one table read per second,
// and a shell that has exited reads as running for at most this long.
const procTableMaxAge = time.Second

// hostProcTable is the process-wide shared snapshot behind
// DescendantCommandLinesSince.
var hostProcTable = newSharedProcTable(readProcTable, time.Now, procTableMaxAge)

// sharedProcTable hands one process-table snapshot to every caller inside a
// short window, and coalesces concurrent callers onto a single read in
// flight (singleflight style), so N agents reconciling at once cost one
// read, not N.
//
// A snapshot is stamped with the moment its read STARTED, which is the
// conservative bound on what it can contain: a process forked after that
// moment may be missing from it. A caller is given a snapshot only when
// that stamp is at or after its notBefore and the snapshot is younger than
// maxAge; a read already in flight serves it on the same terms. Otherwise
// it starts a fresh read.
//
// A failed read is handed to the callers that waited on it but never
// cached: "cannot read the table" must stay distinct from "nothing is
// running", and the next caller retries rather than inheriting a
// non-answer.
type sharedProcTable struct {
	read   func() (procTable, bool)
	now    func() time.Time
	maxAge time.Duration

	mu       sync.Mutex
	table    procTable
	takenAt  time.Time
	have     bool
	inflight *procTableRead
	// joined counts callers that waited on another caller's read. Tests
	// poll it to know every caller has joined before the read completes.
	joined int
}

// procTableRead is one read in flight; done closes when its result is set.
type procTableRead struct {
	startedAt time.Time
	done      chan struct{}
	table     procTable
	ok        bool
}

func newSharedProcTable(read func() (procTable, bool), now func() time.Time, maxAge time.Duration) *sharedProcTable {
	return &sharedProcTable{read: read, now: now, maxAge: maxAge}
}

// get returns a snapshot whose read started at or after notBefore, reading
// the table only when neither the cached snapshot nor the read in flight
// qualifies.
func (s *sharedProcTable) get(notBefore time.Time) (procTable, bool) {
	s.mu.Lock()
	now := s.now()
	if s.have && !s.takenAt.Before(notBefore) && now.Sub(s.takenAt) < s.maxAge {
		table := s.table
		s.mu.Unlock()
		return table, true
	}
	if call := s.inflight; call != nil && !call.startedAt.Before(notBefore) {
		s.joined++
		s.mu.Unlock()
		<-call.done
		return call.table, call.ok
	}
	call := &procTableRead{startedAt: now, done: make(chan struct{})}
	s.inflight = call
	s.mu.Unlock()

	// Waiters are released however the read ends: a read that panics
	// reports ok=false to them rather than leaving them, and every later
	// caller that would join it, blocked forever.
	defer s.finish(call)
	call.table, call.ok = s.read()
	return call.table, call.ok
}

// finish publishes call's result: caches it when it succeeded and is the
// newest read, clears it as the read in flight, and releases its waiters.
func (s *sharedProcTable) finish(call *procTableRead) {
	s.mu.Lock()
	// Several reads can be in flight when callers needed newer ones; keep
	// whichever started last.
	if call.ok && (!s.have || call.startedAt.After(s.takenAt)) {
		s.table, s.takenAt, s.have = call.table, call.startedAt, true
	}
	if s.inflight == call {
		s.inflight = nil
	}
	s.mu.Unlock()
	close(call.done)
}
