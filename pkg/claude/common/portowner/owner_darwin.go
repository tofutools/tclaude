//go:build darwin

package portowner

import (
	"os/exec"
	"strconv"
	"strings"
)

// ProcessOwnsLoopbackPort fails closed unless lsof proves that the launched
// process, or a descendant wrapper of it, owns the listener.
//
// macOS has no /proc, so this asks lsof which pids hold a LISTENing socket on
// 127.0.0.1:port and then walks each answer UP the parent chain looking for
// rootPID. That is the reverse of the Linux walk and it is the right direction
// here: `ps` gives a child-to-parent map cheaply, while enumerating descendants
// would mean inverting it first.
func ProcessOwnsLoopbackPort(rootPID, port int) bool {
	if rootPID <= 1 || port <= 0 || port > 65535 {
		return false
	}
	owners, ok := loopbackListenerPIDs(port)
	if !ok {
		return false
	}
	if _, found := owners[rootPID]; found {
		return true
	}
	parents, ok := processParents()
	if !ok {
		return false
	}
	for owner, parent := range owners {
		if ownerDescendsFrom(owner, parent, rootPID, parents) {
			return true
		}
	}
	return false
}

// ProcessOwnsAllLoopbackListeners is the strict form: every pid lsof reports
// listening on 127.0.0.1:port must be rootPID or a descendant of it.
func ProcessOwnsAllLoopbackListeners(rootPID, port int) bool {
	if rootPID <= 1 || port <= 0 || port > 65535 {
		return false
	}
	owners, ok := loopbackListenerPIDs(port)
	if !ok || len(owners) == 0 {
		return false
	}
	parents, ok := processParents()
	if !ok {
		return false
	}
	for owner, parent := range owners {
		if !ownerDescendsFrom(owner, parent, rootPID, parents) {
			return false
		}
	}
	return true
}

// loopbackListenerPIDs asks lsof for the pids listening on 127.0.0.1:port, each
// with its parent. The parent comes in the same answer because a pid can be
// gone a moment later: a process that starts another shares its listeners with
// the child until the child execs.
func loopbackListenerPIDs(port int) (map[int]int, bool) {
	out, err := exec.Command("lsof", "-nP",
		"-iTCP@127.0.0.1:"+strconv.Itoa(port), "-sTCP:LISTEN", "-FpR").Output()
	if err != nil {
		return nil, false
	}
	return parseListenerPIDs(string(out)), true
}

// parseListenerPIDs reads lsof's field output: a "p<pid>" line starts each
// process, and "R<ppid>" gives its parent (0 when lsof does not say).
func parseListenerPIDs(out string) map[int]int {
	owners := map[int]int{}
	current := 0
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		n, err := strconv.Atoi(line[1:])
		switch line[0] {
		case 'p':
			current = 0
			if err == nil {
				current = n
				owners[n] = 0
			}
		case 'R':
			if err == nil && current != 0 {
				owners[current] = n
			}
		}
	}
	return owners
}

func processParents() (map[int]int, bool) {
	processes, err := exec.Command("ps", "-ax", "-o", "pid=,ppid=").Output()
	if err != nil {
		return nil, false
	}
	parents := map[int]int{}
	for line := range strings.SplitSeq(string(processes), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, pidErr := strconv.Atoi(fields[0])
		ppid, ppidErr := strconv.Atoi(fields[1])
		if pidErr == nil && ppidErr == nil {
			parents[pid] = ppid
		}
	}
	return parents, true
}

// ownerDescendsFrom places a listener's owner by the parent lsof named with it,
// and the rest of the way up by ps, where the owner itself may be missing.
func ownerDescendsFrom(owner, parent, rootPID int, parents map[int]int) bool {
	return owner == rootPID || parent > 1 && descendsFrom(parent, rootPID, parents) ||
		parent == 0 && descendsFrom(owner, rootPID, parents)
}

func descendsFrom(pid, rootPID int, parents map[int]int) bool {
	for depth := 0; pid > 1 && depth < 256; depth++ {
		if pid == rootPID {
			return true
		}
		parent, found := parents[pid]
		if !found || parent == pid {
			return false
		}
		pid = parent
	}
	return false
}

// HasLoopbackListener reports whether ANY process is listening on
// 127.0.0.1:port, so a caller can tell "never came up" from "someone else won
// the port" without touching the socket. It says nothing about whose it is.
func HasLoopbackListener(port int) bool {
	if port <= 0 || port > 65535 {
		return false
	}
	owners, ok := loopbackListenerPIDs(port)
	return ok && len(owners) > 0
}

// ProcessInSubtree has no Darwin implementation and therefore fails closed.
// The ownership proof above does not need it: it walks parents from the
// listener rather than descendants from the root.
func ProcessInSubtree(_, _ int) bool { return false }

// ProcessSubtree reports only the root itself on Darwin. Callers use it to
// bound bookkeeping, not to make a trust decision — ProcessOwnsLoopbackPort is
// the trust decision, and it does its own parent walk.
func ProcessSubtree(rootPID int) []int {
	if rootPID <= 1 {
		return nil
	}
	return []int{rootPID}
}
