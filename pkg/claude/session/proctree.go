package session

import "time"

// Downward process-tree enumeration.
//
// The existing /proc helpers in process_unix.go all walk UPWARD (a hook
// callback asking "which harness am I running under"). Tracking background
// shell commands needs the opposite direction: given an agent's recorded
// pid, which processes are running BELOW it right now.
//
// This is the ground truth behind the dashboard's "⚙+N" badge. Claude Code
// exposes no PID for a background task anywhere — not in the hook payload,
// the tool result, or the transcript — and fires no hook when one exits, so
// matching a ledger entry's recorded command against the live descendant
// set is the only way to tell a running background shell from a finished
// one. See db.BgShellSet.
//
// The shape being matched was verified empirically on Linux (TCL-613). A
// background `Bash` launched by a sandboxed Claude Code session runs as:
//
//	claude                                  ← the harness
//	└── bwrap …                             ← sandbox wrapper
//	    └── bwrap …
//	        └── /bin/bash -c '… eval '\''<the command>'\'' …'
//	            └── <the command's own children, e.g. sleep 300>
//
// Unsandboxed, the bwrap hops are absent and the wrapper shell is a direct
// child. The wrapper shell lives for as long as the background task does.
//
// Its argv does NOT always contain the command. Since about 2.1.354 Claude
// Code starts some shells with the wrapper script in an environment variable,
// and then the whole argv is
//
//	/bin/bash -c \eval "\builtin unset -v __CLAUDE_CC_COMMAND_TEXT; ${__CLAUDE_CC_COMMAND_TEXT?}"
//
// Both forms run side by side on one machine. See bgshell_env_wrapper.go for
// how the second is matched. Nothing here assumes a fixed depth — the walk is fully recursive — because the
// wrapper's distance below the harness varies with the sandbox posture, and
// the recorded pid may be either the harness itself or the pane shell one
// hop above it.

// maxProcTreeNodes bounds a single descendant walk. A pathological or
// corrupted parent map (a cycle the visited-set somehow misses, a fork
// bomb) must not turn a dashboard poll into an unbounded scan. Far above
// any real agent subtree.
const maxProcTreeNodes = 4096

// procTable is one snapshot of the host's process list: every visible
// process's parent, plus a way to read a process's full argv.
type procTable struct {
	// parent maps pid → ppid for every process visible to this user.
	parent map[int]int
	// cmdline returns pid's full argv joined by spaces, or "" when it is
	// unreadable (the process exited between the snapshot and the read, or
	// belongs to another user).
	cmdline func(pid int) string
}

// DescendantProcess is one process found below an agent.
type DescendantProcess struct {
	PID     int
	Parent  int
	Cmdline string // the full argv joined by spaces
}

// commandLines returns just the argv of each process.
func commandLines(procs []DescendantProcess) []string {
	var out []string
	for _, p := range procs {
		out = append(out, p.Cmdline)
	}
	return out
}

// ProcessTreeCommandLines returns the root process argv followed by every
// visible descendant argv. Security-sensitive callers use this when the tmux
// pane may have exec'd the harness directly, making the harness the root rather
// than a descendant. ok=false means the process tree could not be proved.
func ProcessTreeCommandLines(rootPID int) ([]string, bool) {
	if rootPID <= 0 || !IsProcessAlive(rootPID) {
		return nil, false
	}
	table, ok := readProcTable()
	if !ok {
		return nil, false
	}
	root := table.cmdline(rootPID)
	if root == "" {
		return nil, false
	}
	descendants, ok := DescendantCommandLines(rootPID)
	if !ok {
		return nil, false
	}
	return append([]string{root}, descendants...), true
}

// DescendantCommandLines returns the full argv of every process running
// below rootPID — recursively, excluding rootPID itself.
//
// The bool reports whether the host's process table could be read at all.
// That distinction is load-bearing for the caller: an empty slice with
// ok=true is positive evidence that nothing is running below the agent (so
// ledger entries can be retired), while ok=false means "cannot tell" and
// must leave the ledger alone for its TTL to handle. Conflating the two
// would silently disable the badge on any host where enumeration is
// unavailable — or, worse, retire every entry there.
//
// A rootPID that is not alive reports ok=false for the same reason: an
// agent whose recorded pid is stale or zero yields no information about
// its background shells, and must not be read as "none running".
func DescendantCommandLines(rootPID int) ([]string, bool) {
	if rootPID <= 0 || !IsProcessAlive(rootPID) {
		return nil, false
	}
	// Prefer walking the subtree directly. Reconstructing it from a full
	// process-table snapshot costs one /proc/<pid>/stat read per process ON THE
	// HOST — measured at ~15.5us each, so ~3.6ms per 235 processes — and the
	// dashboard pays it once per agent with live background work, on every
	// 2-second poll. An agent's actual subtree is a handful of processes; the
	// kernel can name its children directly, so ask for those instead. Falls
	// back below on a kernel that cannot answer.
	if out, ok, supported := descendantsViaChildren(rootPID); supported {
		return commandLines(out), ok
	}
	table, ok := readProcTable()
	if !ok {
		return nil, false
	}
	return commandLines(descendantsIn(table, rootPID)), true
}

// DescendantProcessesSince is DescendantCommandLines, with pids, for the
// background-work reconcile, which runs for every agent with tracked
// shells on every dashboard poll and reaper tick. Where the subtree has to
// be read out of a host-wide snapshot (macOS's `ps`, or a Linux kernel
// without a children list), that snapshot is SHARED across every agent: one
// table read per window, however many agents and sub-agents are running,
// rather than one `ps` fork per agent per second.
//
// notBefore is what keeps sharing safe. A snapshot taken before a shell
// forked is not "slightly stale"; it is evidence that the shell is not
// running, and the reconcile would retire the entry for good. So the caller
// passes the newest launch or re-stamp time across the ledgers it is about
// to judge, and only a snapshot whose read STARTED at or after it is used;
// anything older is replaced by a fresh read. See sharedProcTable.
//
// The Linux children walk is per-subtree and cheap already, so it is not
// shared and ignores notBefore.
func DescendantProcessesSince(rootPID int, notBefore time.Time) ([]DescendantProcess, bool) {
	if rootPID <= 0 || !IsProcessAlive(rootPID) {
		return nil, false
	}
	if out, ok, supported := descendantsViaChildren(rootPID); supported {
		return out, ok
	}
	table, ok := hostProcTable.get(notBefore)
	if !ok {
		return nil, false
	}
	return descendantsIn(table, rootPID), true
}

// descendantsIn walks table from rootPID down, breadth first, and returns
// every process below it (rootPID excluded), parents before children. Only rootPID's own
// subtree is visited, so two agents whose shells run identical commands
// never see, and so never claim, each other's processes; a shell launched
// for a sub-agent is a descendant of the same harness and is found at
// whatever depth it sits.
func descendantsIn(table procTable, rootPID int) []DescendantProcess {
	children := make(map[int][]int, len(table.parent))
	for pid, ppid := range table.parent {
		if pid != ppid {
			children[ppid] = append(children[ppid], pid)
		}
	}
	var out []DescendantProcess
	visited := map[int]struct{}{rootPID: {}}
	queue := append([]int(nil), children[rootPID]...)
	for len(queue) > 0 && len(visited) < maxProcTreeNodes {
		pid := queue[0]
		queue = queue[1:]
		if _, seen := visited[pid]; seen {
			continue
		}
		visited[pid] = struct{}{}
		if cmd := table.cmdline(pid); cmd != "" {
			out = append(out, DescendantProcess{PID: pid, Parent: table.parent[pid], Cmdline: cmd})
		}
		queue = append(queue, children[pid]...)
	}
	return out
}
