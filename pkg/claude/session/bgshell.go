package session

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// This file decodes the two Claude Code hook payloads that move the
// background-shell ledger (db.BgShellSet): the PostToolUse of a `Bash`
// call launched with run_in_background, and the PostToolUse of a
// `TaskStop` that killed one.
//
// Both shapes are UNDOCUMENTED upstream and were established empirically
// (TCL-613). Every decoder here is therefore written to fail closed and
// silently: a payload that does not match is simply not evidence, never
// an error that could fail a hook. The ledger's TTL and the daemon's
// liveness reconcile are what keep the badge honest if a harness version
// changes these shapes out from under us.

// bashToolName / taskStopToolName are the tool names the ledger reacts to.
const (
	bashToolName     = "Bash"
	taskStopToolName = "TaskStop"
)

// bgShellToolInput is the subset of a Bash `tool_input` the ledger needs:
// whether the call was backgrounded, and the command itself (which is the
// only thing the liveness reconcile can match a live process against —
// Claude Code exposes no PID for a background task anywhere).
type bgShellToolInput struct {
	Command         string `json:"command"`
	RunInBackground bool   `json:"run_in_background"`
}

// bgShellToolResponse is the subset of a Bash `tool_response` the ledger
// needs. backgroundTaskId is the harness's handle for the launched task —
// the same id a later TaskStop names — and is the ledger key.
type bgShellToolResponse struct {
	BackgroundTaskID string `json:"backgroundTaskId"`
}

// taskStopToolInput is the subset of a TaskStop `tool_input` the ledger
// needs: which background task was killed.
type taskStopToolInput struct {
	TaskID string `json:"task_id"`
}

// harnessTracksBackgroundShells reports whether this session's harness has
// background shell commands tclaude can track. An unknown or unresolvable
// harness folds to FALSE — the opposite of harnessUsesSlashContextControls,
// deliberately: that helper defaults to the Claude Code behaviour because
// injecting a slash command a harness ignores is harmless, whereas adding
// ledger entries for a harness with no background-shell concept would grow
// a count nothing ever retires except the TTL.
func harnessTracksBackgroundShells(name string) bool {
	h, err := harness.Resolve(name)
	if err != nil {
		return false
	}
	return h.SupportsBackgroundShells()
}

// hasBackgroundActivity reports whether anything this session launched is
// believed to still be running past the end of the main thread's turn — a
// sub-agent, a background shell, or a monitor. It is the predicate the
// Stop / SubagentStop arms use to decide between plain idle and
// main_agent_idle.
//
// A fork counts only while it is at work: an idle fork waits in Claude
// Code's agent view for its operator, and holding the parent busy for that
// would never settle.
func (s *SessionState) hasBackgroundActivity() bool {
	return len(s.Subagents) > 0 || len(s.BgShells) > 0 || len(s.Monitors) > 0 || s.workingForks() > 0
}

// workingForks counts this session's live forks that are at work.
func (s *SessionState) workingForks() int {
	return s.Forks.Live(time.Now(), IsProcessAlive).Working()
}

// backgroundActivityDetail renders this session's status_detail for
// main_agent_idle.
func (s *SessionState) backgroundActivityDetail() string {
	return BackgroundActivityDetail(len(s.Subagents), len(s.BgShells), len(s.Monitors), s.workingForks())
}

// BackgroundActivityDetail renders the status_detail that accompanies
// main_agent_idle: what is still running now that the main thread's turn
// has ended.
//
// Each kind contributes a clause only when it is non-zero, and the clauses
// keep their historical wording: the sub-agent clause is the un-pluralized
// "%d subagents" it has been since before background shells existed, and
// the all-zero case still renders "0 subagents running". Existing read
// surfaces and their tests therefore keep seeing the exact strings they
// always did for the two-kind cases.
//
// Exported because the dashboard re-renders it from its own RECONCILED
// counts, which can differ from the stored row's (a ledger entry whose
// process is gone is dropped at read time). Sharing one formatter keeps the
// pill's text and the badges beside it from disagreeing.
//
// forks counts only the forks at work (see hasBackgroundActivity).
func BackgroundActivityDetail(subagents, shells, monitors, forks int) string {
	var parts []string
	if subagents > 0 {
		parts = append(parts, fmt.Sprintf("%d subagents", subagents))
	}
	if shells > 0 {
		parts = append(parts, pluralize(shells, "background shell"))
	}
	if monitors > 0 {
		parts = append(parts, pluralize(monitors, "monitor"))
	}
	if forks > 0 {
		parts = append(parts, pluralize(forks, "fork"))
	}
	if len(parts) == 0 {
		// Preserved verbatim: callers reach this when every ledger is
		// empty, and the historical string is what read surfaces expect.
		return fmt.Sprintf("%d subagents running", subagents)
	}
	return strings.Join(parts, ", ") + " running"
}

// pluralize renders "1 thing" / "N things".
func pluralize(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// bgShellLaunch decodes a PostToolUse payload into a background-shell
// launch. ok is false for anything that is not a `Bash` call that ended up
// in the background — the overwhelmingly common case, since this runs on
// every tool hook.
//
// A command can get there two ways, and both count:
//   - run_in_background in tool_input: launched in the background.
//   - a backgroundTaskId in tool_response with no run_in_background: a
//     FOREGROUND command Claude Code moved to the background mid-run, either
//     because it outlived its timeout (the response then carries
//     timedOutAfterMs) or because the user backgrounded it. It keeps
//     running past the turn exactly like a launched one. Requiring
//     run_in_background missed these, so an agent waiting on such a command
//     read as plain idle.
//
// A missing backgroundTaskId yields an empty id rather than a rejection:
// the launch DID happen (run_in_background said so), and db.BgShellSet.Add
// keys such an entry anonymously. The reconcile retires it on the same
// terms as a keyed one, since it matches on the command, so the degraded
// case still self-heals — it only loses the ability to honour a TaskStop
// naming that id.
func bgShellLaunch(input HookCallbackInput) (id, command string, ok bool) {
	if input.HookEventName != "PostToolUse" || input.ToolName != bashToolName {
		return "", "", false
	}
	var in bgShellToolInput
	if err := json.Unmarshal(input.ToolInput, &in); err != nil {
		return "", "", false
	}
	var resp bgShellToolResponse
	// A tool_response that is absent, or not an object at all, is not a
	// reason to drop a run_in_background launch — only to lose the id.
	_ = json.Unmarshal(input.ToolResponse, &resp)
	if !in.RunInBackground && resp.BackgroundTaskID == "" {
		return "", "", false
	}
	return resp.BackgroundTaskID, in.Command, true
}

// bgShellStop decodes a PostToolUse payload into "this background task was
// killed". ok is false for anything that is not a `TaskStop` call.
//
// An empty task_id still reports ok: db.BgShellSet.Remove treats it as
// "drop the oldest", which is a better approximation of a kill that
// definitely happened than ignoring the event and leaving a ghost.
func bgShellStop(input HookCallbackInput) (id string, ok bool) {
	if input.HookEventName != "PostToolUse" || input.ToolName != taskStopToolName {
		return "", false
	}
	var in taskStopToolInput
	if err := json.Unmarshal(input.ToolInput, &in); err != nil {
		return "", true
	}
	return in.TaskID, true
}
