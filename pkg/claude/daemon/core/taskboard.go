package core

import (
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

type TaskboardRef struct {
	Kind  string `json:"kind"`
	URL   string `json:"url,omitempty"`
	Label string `json:"label,omitempty"`
	// Local marks an awb ref whose link is this node's awb server's (the
	// configured agent.awb_proxy.url, which may be a local address). A move
	// to another node sends the id instead (ID), and that node links it on
	// its own awb server.
	Local bool   `json:"local,omitempty"`
	ID    string `json:"id,omitempty"`
	// LinkNote says why a ref has no link (no awb server configured, a
	// Linear workspace not yet known): set only when URL is empty
	// (taskboard_reflinks.go).
	LinkNote string `json:"link_note,omitempty"`
	// PR is a GitHub pull request's or GitLab merge request's status, as
	// the agent rows show it, from the same caches (taskboard_refs.go).
	// Its title and who reviewed it are for the operator alone.
	PR *TaskboardRefPR `json:"pr,omitempty"`
	// Tracker is a tracker issue's title and status at its last lookup.
	Tracker *TaskboardRefTracker `json:"tracker,omitempty"`
}

type TaskboardTaskView struct {
	ID          string `json:"id"`
	Group       string `json:"group"`
	Title       string `json:"title"`
	Body        string `json:"body,omitempty"`
	Stage       string `json:"stage"`
	Status      string `json:"status"`
	Rank        string `json:"rank"`
	BlockReason string `json:"block_reason,omitempty"`
	// BlockedOn is the task a blocked task waits on (block --on, add
	// --blocks): closing it as done reopens this one.
	BlockedOn string `json:"blocked_on,omitempty"`
	// Process is the task's own choice of process against its board's
	// default way of working: a template id, "none", or "" to follow the
	// board (process_run_task.go).
	Process string `json:"process,omitempty"`
	// ProcessStart is the process run this write started for the task (add
	// --process, or the task's way of working when it started), or why it
	// could not start. Only on the answer to that write.
	ProcessStart *TaskProcessStart `json:"process_start,omitempty"`
	Ref          *TaskboardRef     `json:"ref,omitempty"`
	// ResolveNotes are why a resolve_ref in this write linked a ref not:
	// "<id>: <reason>" each (an add's or an edit's answer only).
	ResolveNotes []string `json:"resolve_notes,omitempty"`
	// Refs are all of the task's refs, Ref first (tk_01ad0884); [] without
	// one, never absent: a node from before sends no refs at all, and that
	// is how the dashboard tells it takes one ref only.
	Refs      []*TaskboardRef `json:"refs"`
	DependsOn []string        `json:"depends_on"`
	// Unmet lists the dependencies not yet done; an open task with any is
	// queued.
	Unmet []string `json:"unmet,omitempty"`
	// Queued marks a task that waits: on its dependencies (Unmet), or in
	// line for a full lane (QueuedFor). QueuedReason says why, for people:
	// "waiting on tk_…" or "In progress is full, 1st in line".
	Queued       bool   `json:"queued,omitempty"`
	QueuedReason string `json:"queued_reason,omitempty"`
	// QueuedFor is the full lane the task is in line for: in_progress or a
	// custom column's slug (docs/taskboard.md "Limits"); QueuedPosition its
	// place in that line, from 1, and QueuedAt when it got in line.
	QueuedFor      string `json:"queued_for,omitempty"`
	QueuedPosition int    `json:"queued_position,omitempty"`
	QueuedAt       string `json:"queued_at,omitempty"`
	// Limit is set on a write's answer only: the full lane the write met,
	// and what came of it (queued, warned, over).
	Limit *TaskboardLimitNote `json:"limit,omitempty"`
	// Assignee is the task's one assignee; absent when unassigned.
	Assignee   *TaskboardAgentRef `json:"assignee,omitempty"`
	AssignedBy string             `json:"assigned_by,omitempty"`
	AssignedAt string             `json:"assigned_at,omitempty"`
	// Held marks a live task its assignee holds without starting it: it
	// sits in its stage in the assignee's lane, not in progress
	// (tk_3826822a). StartedAt is when a started one was started. A node
	// that predates holding sends neither: its assigned tasks are started.
	Held      bool   `json:"held,omitempty"`
	StartedAt string `json:"started_at,omitempty"`
	// Column is the custom column (its slug) a live task of stage next
	// stands in, such as in-review; absent for none (tcl-plby5h). A task in
	// a custom column never stalls.
	Column string `json:"column,omitempty"`
	// Questions are the questions asked on the task, in order, each with
	// its state and answer (tk_8b2c86f7); OpenQuestions counts those still
	// waiting on the operator. Question is a question task's own question
	// (ask-operator <group>, tk_aa049a67): its first. Waiting marks a task
	// whose asker is polling for an answer (ask-operator --wait) right now.
	Questions     []*TaskboardQuestionView `json:"questions,omitempty"`
	OpenQuestions int                      `json:"open_questions,omitempty"`
	Question      *TaskboardQuestionView   `json:"question,omitempty"`
	Waiting       bool                     `json:"waiting,omitempty"`
	Outcome       string                   `json:"outcome,omitempty"`
	OutcomeNote   string                   `json:"outcome_note,omitempty"`
	Failures      int                      `json:"failures,omitempty"`
	// Stalled marks an open task whose assignee has sat idle past
	// taskboard.idle_grace without reporting; IdleSince is since when.
	// Derived on read: a new turn or a report clears it.
	Stalled   bool   `json:"stalled,omitempty"`
	IdleSince string `json:"idle_since,omitempty"`
	// Attachments are the task's files, in the order they were added.
	Attachments []TaskboardAttachmentView `json:"attachments,omitempty"`
	// CommentCount counts the comments not deleted; LastEditedBy (with
	// LastEditedByName for an agent) and LastEditedAt are the latest edit
	// of the task's text, ref or dependencies (tcl-jipq70).
	CommentCount     int    `json:"comment_count"`
	LastEditedBy     string `json:"last_edited_by,omitempty"`
	LastEditedByName string `json:"last_edited_by_name,omitempty"`
	LastEditedAt     string `json:"last_edited_at,omitempty"`
	CreatedBy        string `json:"created_by"`
	CreatedByName    string `json:"created_by_name,omitempty"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
	ClosedAt         string `json:"closed_at,omitempty"`
	// ArchivedAt is when a closed task was archived (by hand or by the
	// sweep); an archived task is on no list but ls --archived.
	ArchivedAt string `json:"archived_at,omitempty"`
	// URL is the task's dashboard link (taskboard_link.go), on show and
	// add only, for a caller on this node: a linked node's caller could not
	// open this node's dashboard listener.
	URL string `json:"url,omitempty"`
	// Kind is "epic" for an epic (a container of the board's tasks), absent
	// for a task. ParentID is the epic a task is in.
	Kind     string `json:"kind,omitempty"`
	ParentID string `json:"parent_id,omitempty"`
	// Progress counts an epic's children by where they stand (always set
	// on an epic). CloseSuggestedAt is when its last open child closed:
	// the board asks "close epic?" until it is closed or a child reopens.
	Progress         *db.GroupTaskEpicProgress `json:"progress,omitempty"`
	CloseSuggestedAt string                    `json:"close_suggested_at,omitempty"`
	// Children are an epic's tasks, archived ones included, on show only.
	Children []TaskboardTaskView `json:"children,omitempty"`
	// Threads are the chat threads that the task is on, those that the reader can read.
	Threads []TaskboardThreadView `json:"threads,omitempty"`
}

// TaskboardAgentRef names an agent on the wire.
type TaskboardAgentRef struct {
	AgentID string `json:"agent_id"`
	Name    string `json:"name,omitempty"`
	// Operator marks the operator of the board's node as the assignee
	// (agent_id and name are "operator").
	Operator bool `json:"operator,omitempty"`
}

func Rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

const PermTaskboardRead = "taskboard.read"

const PermTaskboardWrite = "taskboard.write"

const PermTaskboardManage = "taskboard.manage"

// PermTaskboardColumns manages a board's columns: add, rename, reorder,
// remove, hide, show, cordon and uncordon (taskboard_columns.go).
// taskboard.manage implies it (permissionUmbrellaFor).
const PermTaskboardColumns = "taskboard.columns"

// PermTaskboardTransfer moves or clones a task into a group's board from
// another group (tclaude agent taskboard move-to-group).
const PermTaskboardTransfer = "taskboard.transfer"

const PermSelfTaskboard = "self.taskboard"

// TaskboardCounts are a board's counts. Live is every open or blocked task
// not parked in the backlog;
// the stage buckets split the open ones: Stalled is assigned to an agent idle
// past taskboard.idle_grace without reporting, InProgress is the other
// started ones (WaitingOnYou the operator's, started or queued for it), Next
// and Ideas are the rest in that stage, unassigned or held by an agent
// (IdeasForYou the operator's ideas). Backlog counts the parked ones apart,
// outside Live, blocked or not: they wait on nobody now. Queued (open with an
// unmet dependency) overlaps the others. NeedsYou is WaitingOnYou: what needs
// the operator is what is assigned to it (tk_3cb51ce0). A blocked or stalled
// task is only that, not the operator's to act on.
type TaskboardCounts struct {
	Live       int `json:"live"`
	NeedsYou   int `json:"needs_you"`
	InProgress int `json:"in_progress"`
	Next       int `json:"next"`
	Ideas      int `json:"ideas"`
	// Backlog counts the tasks parked in the backlog (tk_5d2547b0).
	Backlog int `json:"backlog"`
	Blocked int `json:"blocked"`
	Stalled int `json:"stalled"`
	// WaitingOnYou counts the live tasks assigned to the operator (a blocked
	// one counts in Blocked too), and the open questions on the other live
	// tasks; NeedsYou is the same count.
	WaitingOnYou int `json:"waiting_on_you"`
	// IdeasForYou counts the ideas the operator holds to triage
	// (tk_3826822a); they are not waiting on it.
	IdeasForYou  int `json:"ideas_for_you,omitempty"`
	Queued       int `json:"queued"`
	DoneThisWeek int `json:"done_this_week"`
	Dropped      int `json:"dropped"`
	// InColumns counts the open tasks in the board's custom columns
	// (per column in the group's Columns), so the buckets add up to Live.
	InColumns int `json:"in_columns,omitempty"`
}
