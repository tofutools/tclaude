package session

import (
	"strings"
	"time"
)

// Claude Code starts some shells with the wrapper script in an environment
// variable rather than in the argv (seen in 2.1.354). It execs
//
//	__CLAUDE_CC_COMMAND_TEXT="$1" exec "$0" -c '\eval "\builtin unset -v __CLAUDE_CC_COMMAND_TEXT; ${__CLAUDE_CC_COMMAND_TEXT?}"'
//
// so the shell's argv is the same whatever it runs, and the variable holds
// the script the argv used to: `source <snapshot> … eval '<command>' …`. The
// unset hides it from the command's children, but /proc/<pid>/environ keeps
// showing the environment the shell was started with.
const envWrapperVar = "__CLAUDE_CC_COMMAND_TEXT"

// envWrapperArgvSuffix is how such a shell's argv ends. Matching the end
// keeps out an ordinary shell whose command merely mentions the variable:
// text follows the command in that form. It holds no backslash, which macOS's
// ps may double.
const envWrapperArgvSuffix = "${" + envWrapperVar + `?}"`

func isEnvWrapper(cmdline string) bool {
	return strings.HasSuffix(strings.TrimRight(cmdline, " "), envWrapperArgvSuffix)
}

// envWrapperStartSlack absorbs clock granularity between a process's start
// time and a ledger stamp.
const envWrapperStartSlack = 2 * time.Second

// envWrapperProbe asks the host about one wrapper shell; tests replace it.
type envWrapperProbe struct {
	// script returns the wrapper script pid was started with, ok=false when
	// it cannot be read.
	script func(pid int) (string, bool)
	// startedAt returns when pid started, ok=false when unknown.
	startedAt func(pid int) (time.Time, bool)
}

var hostEnvWrapperProbe = envWrapperProbe{script: readEnvWrapperScript, startedAt: processStartedAt}

// envWrapper is one running shell of the environment form with everything
// below it. Subshells the script forks keep its argv, so only the topmost
// process of that form counts: one background task is one envWrapper.
type envWrapper struct {
	pids    []int // the processes with the wrapper argv, topmost first
	claimed bool

	scriptRead bool
	script     string
	readable   bool
}

// load reads the script once, from the first process that shows it.
func (w *envWrapper) load(probe envWrapperProbe) {
	if w.scriptRead {
		return
	}
	w.scriptRead = true
	for _, pid := range w.pids {
		if w.script, w.readable = probe.script(pid); w.readable {
			return
		}
	}
}

// groupEnvWrappers finds the wrappers among procs (parents before children).
// inside[i] reports whether procs[i] is one, or runs below one.
func groupEnvWrappers(procs []DescendantProcess) (wrappers []*envWrapper, inside []bool) {
	inside = make([]bool, len(procs))
	byPID := make(map[int]*envWrapper)
	for i, p := range procs {
		w := byPID[p.Parent]
		if isEnvWrapper(p.Cmdline) {
			if w == nil {
				w = &envWrapper{}
				wrappers = append(wrappers, w)
			}
			w.pids = append(w.pids, p.PID)
		}
		if w != nil {
			inside[i] = true
			byPID[p.PID] = w
		}
	}
	return wrappers, inside
}
