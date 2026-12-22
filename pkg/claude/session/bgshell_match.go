package session

import (
	"cmp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// bgShellNeedleMin is the shortest command fragment that may be used to
// claim a live process. A one- or two-character fragment would match
// almost any argv, so an entry that cannot offer more than this is
// reported UNDECIDED rather than matched against noise — the ledger's TTL
// then owns it. Long enough to be specific, short enough that ordinary
// commands ("go test", "make", "pytest") clear it.
const bgShellNeedleMin = 6

// BgShellLiveness is the verdict of one reconcile pass over a session's
// background-shell ledger.
type BgShellLiveness struct {
	// Dead lists ledger ids whose command matched no live process. The
	// caller removes these — this is the signal that replaces the exit
	// hook Claude Code never fires.
	Dead []string
	// Alive lists ledger ids matched to a live process, or accounted for by
	// a running shell whose command cannot be read. The caller re-stamps these so a genuinely long-running background shell
	// never ages out through the TTL.
	Alive []string
	// Undecided lists ids whose command was too short or too heavily
	// quoted to match on. They are neither confirmed nor retired; the TTL
	// is what bounds them.
	Undecided []string
}

// ReconcileBgShells decides, for each entry of a background-shell ledger,
// whether the command it recorded is still running among procs — every
// process below the agent's harness, as returned by DescendantProcessesSince.
//
// Matching is by command-fragment containment, because Claude Code exposes
// no PID for a background task: the wrapper shell it launches carries the
// command inside its own argv, or in one environment variable (verified
// empirically, see proctree.go), so "some descendant carries this command"
// is the available proxy for "this task is still running".
//
// Each live process may be claimed by at most one ledger entry. That is
// what makes N concurrent copies of the SAME command resolve correctly: if
// an agent launched `npm run dev` three times and two are still up, two
// entries claim the two survivors and the third is retired, instead of all
// three matching the same process (which would retire nothing) or none
// matching (which would retire all). Which specific id gets retired among
// interchangeable duplicates is arbitrary — they are indistinguishable by
// construction — so entries are walked in a stable sorted order to keep
// the outcome deterministic rather than map-iteration random.
func ReconcileBgShells(ledger map[string]db.BgShellSeen, procs []DescendantProcess) BgShellLiveness {
	return ReconcileBackground(ledger, nil, procs).Shells
}

// BackgroundLiveness is the result of ONE reconcile pass over both
// process-backed ledgers a session can hold.
type BackgroundLiveness struct {
	Shells   BgShellLiveness
	Monitors BgShellLiveness
}

// ReconcileBackground decides, for every entry of a session's
// background-shell and monitor ledgers at once, whether the command it
// recorded is still running among procs.
//
// The two ledgers MUST be reconciled together rather than in two passes,
// because each live process may be claimed by at most one entry and the
// two kinds are indistinguishable in the process table: a monitor's watch
// script is launched by the harness exactly the way a background shell is
// (the harness reports a command monitor's task type as `local_bash`). Two
// independent passes would let a background shell and a monitor with
// similar commands both claim the same process, so neither would ever be
// retired.
//
// Entries claim a process in order of how specific their fragment is, longest
// first, so `make` cannot take the shell running `make && make install`. Ties
// go shells-first and then by id, purely so the outcome is deterministic when
// interchangeable duplicates compete for the same process — which one of N
// identical commands gets retired is arbitrary by construction.
//
// A shell of the environment form (see envWrapper) is judged by its script
// alone. The processes below it prove nothing: `./ci.sh` may be running the
// very command another entry recorded. Where the script cannot be read, the
// shell still accounts for one entry nothing else matched: see
// claimUnreadableWrappers.
//
// WEBSOCKET monitors are never offered a process to match. A `ws` watch
// runs inside the harness process and has no descendant of its own, so
// asking this reconcile about it would retire it instantly and always;
// it is reported Undecided and left to its deadline and the TTL.
func ReconcileBackground(
	shells map[string]db.BgShellSeen,
	monitors map[string]db.MonitorSeen,
	procs []DescendantProcess,
) BackgroundLiveness {
	return reconcileBackground(shells, monitors, procs, hostEnvWrapperProbe)
}

// bgEntry is one ledger entry being judged.
type bgEntry struct {
	id      string
	needle  string // "" means "too generic to look for"
	seen    time.Time
	matched bool
	out     *BgShellLiveness
}

func reconcileBackground(
	shells map[string]db.BgShellSeen,
	monitors map[string]db.MonitorSeen,
	procs []DescendantProcess,
	probe envWrapperProbe,
) BackgroundLiveness {
	var out BackgroundLiveness
	if len(shells) == 0 && len(monitors) == 0 {
		return out
	}

	var entries []*bgEntry
	for _, id := range sortedKeys(shells) {
		e := shells[id]
		entries = append(entries, &bgEntry{id: id, needle: bgShellNeedle(e.Command), seen: e.Seen, out: &out.Shells})
	}
	for _, id := range sortedKeys(monitors) {
		e := monitors[id]
		if e.WS {
			out.Monitors.Undecided = append(out.Monitors.Undecided, id)
			continue
		}
		entries = append(entries, &bgEntry{id: id, needle: bgShellNeedle(e.Command), seen: e.Seen, out: &out.Monitors})
	}

	wrappers, inWrapper := groupEnvWrappers(procs)
	claimed := make([]bool, len(procs))
	claim := func(needle string) bool {
		for i, p := range procs {
			if claimed[i] || inWrapper[i] || !strings.Contains(p.Cmdline, needle) {
				continue
			}
			claimed[i] = true
			return true
		}
		for _, w := range wrappers {
			if w.claimed {
				continue
			}
			if w.load(probe); w.readable && strings.Contains(w.script, needle) {
				w.claimed = true
				return true
			}
		}
		return false
	}

	bySpecificity := slices.Clone(entries)
	slices.SortStableFunc(bySpecificity, func(a, b *bgEntry) int { return cmp.Compare(len(b.needle), len(a.needle)) })
	for _, e := range bySpecificity {
		e.matched = e.needle != "" && claim(e.needle)
	}
	claimUnreadableWrappers(entries, wrappers, probe)

	for _, e := range entries {
		e.out.record(e.id, e.matched, e.needle != "")
	}
	return out
}

// claimUnreadableWrappers lets each running shell whose command cannot be
// read account for one entry that matched nothing, so that a running task is
// not retired for good, nor aged out by the TTL, on missing evidence. A shell
// whose command WAS read and matched nothing is some other command, and
// accounts for none.
//
// The shell may just as well be a foreground call, so an entry is only held
// by one that was already running when the entry was last stamped: the
// launch hook fires after the fork. A finished entry then lingers no longer
// than the calls that overlapped it, however many follow.
//
// Entries go oldest stamp first, as those have the fewest shells to choose
// from. Which entry a shell stands for is a guess when their starts are close
// together or an entry was re-stamped since, but the number kept is right.
// The ones too generic to match on go last: they are not retired either
// way.
func claimUnreadableWrappers(entries []*bgEntry, wrappers []*envWrapper, probe envWrapperProbe) {
	var open []*bgEntry
	for _, e := range entries {
		if !e.matched {
			open = append(open, e)
		}
	}
	if len(open) == 0 {
		return
	}
	type candidate struct {
		w       *envWrapper
		started time.Time // zero when unknown
	}
	var free []candidate
	for _, w := range wrappers {
		if w.claimed {
			continue
		}
		if w.load(probe); w.readable {
			continue
		}
		started, _ := probe.startedAt(w.pids[0])
		free = append(free, candidate{w, started})
	}
	// Latest start first: an entry's own shell is the last to have started
	// before its launch stamp.
	slices.SortStableFunc(free, func(a, b candidate) int { return b.started.Compare(a.started) })
	slices.SortStableFunc(open, func(a, b *bgEntry) int {
		if (a.needle == "") != (b.needle == "") {
			if a.needle == "" {
				return 1
			}
			return -1
		}
		return a.seen.Compare(b.seen)
	})
	for _, e := range open {
		for _, c := range free {
			if c.w.claimed || c.started.After(e.seen.Add(envWrapperStartSlack)) {
				continue
			}
			c.w.claimed, e.matched = true, true
			break
		}
	}
}

// record files one entry's verdict into the right bucket.
func (v *BgShellLiveness) record(id string, matched, decided bool) {
	switch {
	case matched:
		v.Alive = append(v.Alive, id)
	case !decided:
		v.Undecided = append(v.Undecided, id)
	default:
		v.Dead = append(v.Dead, id)
	}
}

// sortedKeys returns a map's keys in a stable order.
func sortedKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// bgShellNeedle reduces a recorded shell command to the longest fragment
// that can be looked for verbatim inside a process's argv, or "" when no
// usable fragment exists.
//
// Three things stop the whole command from being usable as-is:
//
//   - SINGLE QUOTES. In either form the harness wraps the command in a single-quoted
//     `eval '<command>'`, so any single quote inside it is rewritten as
//     '"'"' and the original text no longer appears verbatim.
//   - NEWLINES. A multi-line command survives intact in a Linux
//     /proc/<pid>/cmdline, but macOS's `ps` output is line-oriented and a
//     multi-line argv cannot be read back whole.
//   - ANYTHING BUT PRINTABLE ASCII, AND BACKSLASH. macOS's `ps` passes
//     every argument through strvis(3): a TAB, newline or other control
//     character comes out as a `\^X` escape (`\t`-style with VIS_CSTYLE),
//     and every byte of a non-ASCII rune as `\M-X` / `\M^X`. A fragment
//     holding any of them can never be found in that output, so one check
//     would retire a shell that is still running. Whether a literal
//     backslash is doubled depends on the VIS_NOSLASH flag that ps build
//     passes, so a backslash is split on too: what remains appears verbatim
//     either way.
//
// Splitting on all of them and taking the longest surviving run yields the
// most specific fragment that appears verbatim on both platforms: Linux's
// raw argv contains it as well, so one matcher serves both. A fragment
// shorter than bgShellNeedleMin is rejected as too generic to distinguish
// processes, which leaves the entry Undecided rather than retired.
func bgShellNeedle(command string) string {
	best := ""
	for _, seg := range strings.FieldsFunc(command, bgShellNeedleSplit) {
		if seg = strings.TrimSpace(seg); len(seg) > len(best) {
			best = seg
		}
	}
	if len(best) < bgShellNeedleMin {
		return ""
	}
	return best
}

// bgShellNeedleSplit reports the runes a needle may not contain: a single
// quote, a backslash, and everything outside printable ASCII. An invalid
// UTF-8 byte
// (a command truncated mid-rune when it was recorded) decodes as
// utf8.RuneError, which is outside that range too.
func bgShellNeedleSplit(r rune) bool {
	return r == '\'' || r == '\\' || r < ' ' || r > '~'
}
