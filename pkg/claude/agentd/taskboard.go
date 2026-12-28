package agentd

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/boardopts"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Group task board (tcl-uzmtah, docs/taskboard.md): a short-term, ordered list
// of tasks per agent group, on unless features.taskboard is false. This is the
// store: list, capture, edit, reorder, promote/demote, block/unblock, drop,
// close and history; assignment and reports are in taskboard_assign.go.
//
// Access: taskboard.read is group-scoped and conferred by active membership
// and by ownership of the group; taskboard.write by ownership only, so a
// member changes the board under taskboard.own (taskboard_own.go) unless it
// holds write through a grant (a group grant restores it for every member).
// Anyone else needs a grant, scoped with group=<name> or unscoped. write
// implies read. A task id in a
// group the caller cannot read answers 404, so existence does not leak.

const (
	PermTaskboardRead   = "taskboard.read"
	PermTaskboardWrite  = "taskboard.write"
	PermTaskboardManage = "taskboard.manage"
	// PermTaskboardColumns manages a board's columns: add, rename, reorder,
	// remove, hide, show, cordon and uncordon (taskboard_columns.go).
	// taskboard.manage implies it (permissionUmbrellaFor).
	PermTaskboardColumns = "taskboard.columns"
	// PermTaskboardTransfer moves or clones a task into a group's board from
	// another group (tclaude agent taskboard move-to-group).
	PermTaskboardTransfer = "taskboard.transfer"
	PermSelfTaskboard     = "self.taskboard"
)

const (
	maxTaskTitleBytes = 200
	maxTaskBodyBytes  = 8 << 10
	maxTaskReasonLen  = 400
)

// taskboardEnabled answers 404 when features.taskboard is off.
func taskboardEnabled(w http.ResponseWriter) bool {
	cfg, _ := config.Load()
	if cfg.TaskboardEnabled() {
		return true
	}
	writeError(w, http.StatusNotFound, "feature_disabled",
		"the task board is off; features.taskboard is false in ~/.tclaude/data/config.json")
	return false
}

func registerTaskboardRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/groups/{name}/taskboard", v1GroupRoute(handleTaskboardList))
	mux.HandleFunc("GET /v1/taskboard", handleTaskboardListOwnGroup)
	mux.HandleFunc("GET /v1/taskboard/context", handleTaskboardContext)
	mux.HandleFunc("POST /v1/groups/{name}/taskboard/tasks", v1GroupRoute(handleTaskboardCreate))
	mux.HandleFunc("GET /v1/taskboard/tasks/{id}", handleTaskboardTask(taskboardReadAccess, handleTaskboardShow))
	mux.HandleFunc("GET /v1/taskboard/tasks/{id}/events", handleTaskboardTask(taskboardReadAccess, handleTaskboardEvents))
	mux.HandleFunc("PATCH /v1/taskboard/tasks/{id}", handleTaskboardTask(taskboardOwnGate, handleTaskboardEdit))
	mux.HandleFunc("POST /v1/taskboard/tasks/{id}/move", handleTaskboardTask(taskboardOwnGate, handleTaskboardMove))
	mux.HandleFunc("POST /v1/taskboard/tasks/{id}/stage", handleTaskboardTask(taskboardOwnGate, handleTaskboardStage))
	registerTaskboardColumnRoutes(mux)
	registerTaskboardOptionRoutes(mux)
	mux.HandleFunc("POST /v1/taskboard/tasks/{id}/status", handleTaskboardTask(taskboardOwnGate, handleTaskboardStatus))
	mux.HandleFunc("POST /v1/taskboard/tasks/{id}/reopen", handleTaskboardTask(taskboardOwnGate, handleTaskboardReopen))
	mux.HandleFunc("POST /v1/taskboard/tasks/{id}/archive", handleTaskboardTask(taskboardOwnGate, handleTaskboardArchive))
	mux.HandleFunc("POST /v1/taskboard/tasks/{id}/unarchive", handleTaskboardTask(taskboardOwnGate, handleTaskboardUnarchive))
	mux.HandleFunc("POST /v1/groups/{name}/taskboard/archive-done", v1GroupRoute(handleTaskboardArchiveDone))
	mux.HandleFunc("POST /v1/groups/{name}/taskboard/archive-closed", v1GroupRoute(handleTaskboardArchiveClosed))
	mux.HandleFunc("POST /v1/taskboard/tasks/{id}/move-to-group", handleTaskboardTask(taskboardOtherGate, handleTaskboardMoveToGroup))
	mux.HandleFunc("POST /v1/taskboard/tasks/{id}/moved-away", handleTaskboardTask(taskboardOtherGate, handleTaskboardMovedAway))
	mux.HandleFunc("POST /v1/groups/{name}/taskboard/transfer-in", v1GroupRoute(handleTaskboardTransferIn))
	mux.HandleFunc("POST /v1/groups/{name}/taskboard/ask", v1GroupRoute(handleTaskboardAsk))
	mux.HandleFunc("POST /v1/groups/{name}/taskboard/ref-lookup", v1GroupRoute(handleTaskboardRefLookup))
	registerTaskboardAssignRoutes(mux)
	registerTaskboardQuestionRoutes(mux)
	registerTaskboardAttachmentRoutes(mux)
	registerTaskboardDrawingRoutes(mux)
	registerTaskboardCommentRoutes(mux)
}

// agentReadsTaskboard reports, silently, whether the agent reads group's
// board: taskboard.read, or taskboard.write unless read is explicitly denied.
func agentReadsTaskboard(r *http.Request, conv string, g *db.AgentGroup) bool {
	ctx := ActionContext{Group: g.Name, structuralGroup: g.Name}
	if silentAgentAllows(r, conv, PermTaskboardRead, ctx) {
		return true
	}
	if resolvePermissionVerdictForRequest(r, conv, PermTaskboardRead).denies(conv, ctx) {
		return false
	}
	return silentAgentAllows(r, conv, PermTaskboardWrite, ctx)
}

// requireTaskboard gates an access to group's board. The operator passes; an
// agent needs the slug (read is also satisfied by write); anyone else gets
// the shared gate's answer.
func requireTaskboard(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, write bool) bool {
	clearAuthorizedPermission(r)
	if !write {
		if conv := confirmedAgentConv(r); conv != "" && agentReadsTaskboard(r, conv, g) {
			return true
		}
		_, ok := requireGroupPermission(w, r, PermTaskboardRead, g)
		return ok
	}
	if _, ok := requireGroupPermission(w, r, PermTaskboardWrite, g); !ok {
		return false
	}
	return requireTaskboardUnlocked(w, r, g)
}

// requireTaskboardUnlocked refuses a confirmed agent's change of a locked
// board unless it is a listed writer, an owner of the group, or holds the
// write or assign slug through an explicit grant (not through membership)
// whose scope the group alone satisfies; an explicit taskboard.own grant passes too.
// The operator and other callers are not narrowed by the lock.
func requireTaskboardUnlocked(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) bool {
	conv := confirmedAgentConv(r)
	if conv == "" {
		return true
	}
	passes, err := taskboardLockPasses(r, g, conv)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return false
	}
	if passes {
		return true
	}
	writeError(w, http.StatusForbidden, "taskboard_locked",
		"the "+g.Name+" task board is locked to its listed writers; ask a group owner to add you (tclaude agent groups set-taskboard-writers)")
	return false
}

// taskboardLockPasses reports whether the agent behind conv passes g's writer
// lock: the board is open, or the agent is a listed writer, an owner of the
// group, or holds the write or assign slug through an explicit grant whose
// scope the group alone satisfies.
func taskboardLockPasses(r *http.Request, g *db.AgentGroup, conv string) (bool, error) {
	lock, err := db.GetTaskboardLock(g.ID)
	if err != nil {
		return false, err
	}
	if !lock.Locked {
		return true, nil
	}
	if agentID, err := db.AgentIDForConv(conv); err == nil && agentID != "" && slices.Contains(lock.Writers, agentID) {
		return true, nil
	}
	if owner, err := db.IsAgentGroupOwner(g.ID, conv); err == nil && owner {
		return true, nil
	}
	ctx := ActionContext{Group: g.Name}
	for _, slug := range []string{PermTaskboardWrite, PermTaskboardAssign, PermTaskboardOwn} {
		v := resolvePermissionVerdictForRequest(r, conv, slug)
		if v.Resolution == permAllow && evalPermissionScope(v, conv, ctx).Satisfied {
			return true, nil
		}
	}
	return false, nil
}

// taskboardActor names the caller in a task's history. A linked node's
// change is recorded as its own, never as this node's operator's.
func taskboardActor(r *http.Request) string {
	if author := taskboardPeerAuthor(r); author != "" {
		return "peer: " + author
	}
	if conv := confirmedAgentConv(r); conv != "" {
		if id, err := db.AgentIDForConv(conv); err == nil && id != "" {
			return "agent:" + id
		}
		return "agent:" + conv
	}
	if callerIsHuman(r) {
		return "human:operator"
	}
	return "unknown"
}

// handleTaskboardTask resolves {id} to a task and its group, answers 404 for
// a task in a group the calling agent cannot read, and gates the access.
// taskboardAccess is what a task-id route's wrapper gates before the handler.
type taskboardAccess int

const (
	taskboardReadAccess taskboardAccess = iota
	taskboardWriteAccess
	// taskboardOwnGate: the wrapper gates read (the 404 rule) and an active
	// group; the handler gates the change itself.
	taskboardOwnGate
	// taskboardAssignGate and taskboardOtherGate are taskboardOwnGate for a handler that
	// needs taskboard.assign, or something else than write (taskboardAskForTask).
	taskboardAssignGate
	taskboardOtherGate
)

func handleTaskboardTask(access taskboardAccess, fn func(http.ResponseWriter, *http.Request, *db.GroupTask, *db.AgentGroup)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !taskboardEnabled(w) {
			return
		}
		id := strings.TrimSpace(r.PathValue("id"))
		notFound := func() { writeError(w, http.StatusNotFound, "not_found", "no such task "+guideText(id, 40)) }
		if !db.IsGroupTaskID(id) {
			notFound()
			return
		}
		t, err := db.GetGroupTask(id)
		if errors.Is(err, db.ErrGroupTaskNotFound) {
			notFound()
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		g, err := db.GetAgentGroupByID(t.GroupID)
		if err != nil || g == nil {
			notFound()
			return
		}
		conv := confirmedAgentConv(r)
		approved := false
		if conv != "" && !agentReadsTaskboard(r, conv, g) {
			// The operator may let this one call through. Without that the answer is the
			// one for a missing task.
			if approved = parseAskHumanHeader(r) > 0 && taskboardAskForTask(r, g, access); !approved {
				notFound()
				return
			}
		}
		// A refused caller that is neither the operator nor a confirmed agent
		// (a peer, an unidentified or retired caller) gets the same 404 as for
		// a missing task, so it cannot confirm that an id exists. An agent
		// that reads the board but may not write it keeps the 403.
		gate := &taskboardGateWriter{header: http.Header{}}
		write := access == taskboardWriteAccess
		if !approved && !requireTaskboard(gate, r, g, write) {
			if conv == "" && !callerIsHuman(r) {
				notFound()
				return
			}
			gate.replay(w)
			return
		}
		if access != taskboardReadAccess && !requireGroupActive(w, g) {
			return
		}
		setAuditGroup(r, g.Name)
		fn(w, r, t, g)
		// A change may have freed a slot in a full lane: let the first in
		// line in (taskboard_limits.go).
		if access != taskboardReadAccess {
			taskboardFillLanes(g)
			chatLive.publish()
		}
	}
}

// taskboardAskForTask asks the operator to let an agent that cannot read g's board use one
// task of it, and reports whether they did. It asks for what the route needs, and the
// handler's own gate for the same slug takes that approval, so that the operator is asked
// once. An agent that has it already is one that lacks the read alone.
func taskboardAskForTask(r *http.Request, g *db.AgentGroup, access taskboardAccess) bool {
	conv := confirmedAgentConv(r)
	refused := &taskboardGateWriter{header: http.Header{}}
	if access != taskboardReadAccess && !requireGroupActive(refused, g) {
		return false
	}
	slug := PermTaskboardRead
	switch access {
	case taskboardOwnGate, taskboardWriteAccess:
		slug = PermTaskboardWrite
	case taskboardAssignGate:
		slug = PermTaskboardAssign
	}
	if held, _, err := permissionAllowsAction(r, conv, slug, groupResourceContext(g.Name)); err != nil {
		return false
	} else if held {
		slug = PermTaskboardRead
	}
	if slug == PermTaskboardWrite {
		// The lock would refuse the call whatever the operator says.
		if passes, err := taskboardLockPasses(r, g, conv); err != nil || !passes {
			return false
		}
	}
	_, ok := requireGroupPermission(refused, r, slug, g)
	// Only their yes counts here, never a grant.
	return ok && hasHumanApprovalContinuation(r, slug, conv)
}

// taskboardGateWriter holds a gate's refusal so the caller can replace it.
type taskboardGateWriter struct {
	header http.Header
	status int
	body   []byte
}

func (g *taskboardGateWriter) Header() http.Header { return g.header }
func (g *taskboardGateWriter) WriteHeader(status int) {
	if g.status == 0 {
		g.status = status
	}
}
func (g *taskboardGateWriter) Write(b []byte) (int, error) {
	if g.status == 0 {
		g.status = http.StatusOK
	}
	g.body = append(g.body, b...)
	return len(b), nil
}

func (g *taskboardGateWriter) replay(w http.ResponseWriter) {
	for k, v := range g.header {
		w.Header()[k] = v
	}
	if g.status == 0 {
		g.status = http.StatusForbidden
	}
	w.WriteHeader(g.status)
	_, _ = w.Write(g.body)
}

// taskTextForbidden reports a rune a task's text refuses: control
// characters (but newline and tab when multiline), line and paragraph
// separators, and format characters such as bidi overrides.
func taskTextForbidden(r rune, multiline bool) bool {
	if multiline && (r == '\n' || r == '\t') {
		return false
	}
	return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Cf)
}

// ---- wire shapes ----

type taskboardRef struct {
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
	PR *taskboardRefPR `json:"pr,omitempty"`
	// Tracker is a tracker issue's title and status at its last lookup.
	Tracker *taskboardRefTracker `json:"tracker,omitempty"`
}

type taskboardTaskView struct {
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
	ProcessStart *taskProcessStart `json:"process_start,omitempty"`
	Ref          *taskboardRef     `json:"ref,omitempty"`
	// ResolveNotes are why a resolve_ref in this write linked a ref not:
	// "<id>: <reason>" each (an add's or an edit's answer only).
	ResolveNotes []string `json:"resolve_notes,omitempty"`
	// Refs are all of the task's refs, Ref first (tk_01ad0884); [] without
	// one, never absent: a node from before sends no refs at all, and that
	// is how the dashboard tells it takes one ref only.
	Refs      []*taskboardRef `json:"refs"`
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
	Limit *taskboardLimitNote `json:"limit,omitempty"`
	// Assignee is the task's one assignee; absent when unassigned.
	Assignee   *taskboardAgentRef `json:"assignee,omitempty"`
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
	Questions     []*taskboardQuestionView `json:"questions,omitempty"`
	OpenQuestions int                      `json:"open_questions,omitempty"`
	Question      *taskboardQuestionView   `json:"question,omitempty"`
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
	Attachments []taskboardAttachmentView `json:"attachments,omitempty"`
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
	Children []taskboardTaskView `json:"children,omitempty"`
	// Threads are the chat threads that the task is on, those that the reader can read.
	Threads []taskboardThreadView `json:"threads,omitempty"`
}

// taskboardAgentRef names an agent on the wire.
type taskboardAgentRef struct {
	AgentID string `json:"agent_id"`
	Name    string `json:"name,omitempty"`
	// Operator marks the operator of the board's node as the assignee
	// (agent_id and name are "operator").
	Operator bool `json:"operator,omitempty"`
}

// taskboardAgentName is an agent's display name, "" when unknown, and for one that would
// pass for the operator.
func taskboardAgentName(agentID string) string {
	conv, err := db.CurrentConvForAgent(agentID)
	if err != nil || conv == "" {
		return ""
	}
	if t := agentwire.CachedTitle(conv); t != "" && t != agentwire.UnknownTitle && !agentwire.PassesForOperator(t) {
		return t
	}
	return ""
}

type taskboardEventView struct {
	ID     int64  `json:"id,omitempty"`
	At     string `json:"at"`
	Actor  string `json:"actor"`
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"`
	// ActorName and DetailText read the actor and the detail with agents
	// named (taskboardLabeler); DetailText is absent when it says the same.
	ActorName  string `json:"actor_name,omitempty"`
	DetailText string `json:"detail_text,omitempty"`
	// Changes are a change entry's fields, before and after; Action names
	// an action on a resource (attached, assigned, …); Comment is a
	// comment's current state, and a comment_edited entry names the
	// comment and the body it replaced (tcl-jipq70).
	Changes      []taskboardChangeView `json:"changes,omitempty"`
	Action       string                `json:"action,omitempty"`
	Comment      *taskboardCommentView `json:"comment,omitempty"`
	CommentID    int64                 `json:"comment_id,omitempty"`
	PreviousBody string                `json:"previous_body,omitempty"`
}

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func taskboardViews(r *http.Request, group string, tasks []*db.GroupTask) ([]taskboardTaskView, error) {
	var depIDs []string
	for _, t := range tasks {
		depIDs = append(depIDs, t.DependsOn...)
	}
	statuses, err := db.GroupTaskStatuses(depIDs)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	files, err := db.ListGroupTaskAttachmentsBatch(ids)
	if err != nil {
		return nil, err
	}
	activity, err := db.GroupTaskActivitySummaries(ids)
	if err != nil {
		return nil, err
	}
	questions, err := db.ListGroupTaskQuestions(ids)
	if err != nil {
		return nil, err
	}
	var epicIDs []string
	for _, t := range tasks {
		if t.IsEpic() {
			epicIDs = append(epicIDs, t.ID)
		}
	}
	progress, err := db.GroupTaskEpicProgresses(epicIDs)
	if err != nil {
		return nil, err
	}
	processes, err := db.GroupTaskProcesses(ids)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	actorName := func(actor string) string {
		id, ok := strings.CutPrefix(actor, "agent:")
		if !ok {
			return ""
		}
		if n, seen := names[id]; seen {
			return n
		}
		names[id] = taskboardAgentName(id)
		return names[id]
	}
	out := make([]taskboardTaskView, 0, len(tasks))
	now := time.Now()
	staller := newTaskboardStaller(now)
	queues := taskboardQueueLines{}
	var linker taskRefLinker // links the refs that have none stored
	for _, t := range tasks {
		v := taskboardTaskView{
			ID: t.ID, Group: group, Title: t.Title, Body: t.Body, Stage: t.Stage, Status: t.Status, Rank: t.Rank,
			BlockReason: t.BlockReason, DependsOn: t.DependsOn, CreatedBy: t.CreatedBy,
			CreatedAt: rfc3339(t.CreatedAt), UpdatedAt: rfc3339(t.UpdatedAt), ClosedAt: rfc3339(t.ClosedAt),
			ArchivedAt: rfc3339(t.ArchivedAt), Process: processes[t.ID],
		}
		if v.DependsOn == nil {
			v.DependsOn = []string{}
		}
		v.Refs = []*taskboardRef{}
		for i, stored := range t.Refs() {
			if stored.Kind == "" {
				continue
			}
			ref := &taskboardRef{Kind: stored.Kind, URL: stored.URL, Label: stored.Label}
			// A ref stored without a link (an awb id from before its server
			// was known, a Linear id never looked up) is linked as it is read
			// whenever its tracker's link can be known, and says why not.
			linker.add(ref)
			if i == 0 {
				v.Ref = ref
			}
			v.Refs = append(v.Refs, ref)
		}
		for _, dep := range t.DependsOn {
			if s, ok := statuses[dep]; ok && s != db.GroupTaskDone {
				v.Unmet = append(v.Unmet, dep)
			}
		}
		v.Queued = t.Status == db.GroupTaskOpen && len(v.Unmet) > 0
		var reasons []string
		if v.Queued {
			reasons = append(reasons, "waiting on "+strings.Join(v.Unmet, ", "))
		}
		if t.QueuedFor != "" && t.Live() {
			lines := queues.of(t.GroupID)
			v.Queued, v.QueuedFor, v.QueuedAt = true, t.QueuedFor, rfc3339(t.QueuedAt)
			v.QueuedPosition = lines.positions[t.ID]
			reason := lines.label(t.QueuedFor) + " is full"
			if v.QueuedPosition > 0 {
				reason += ", " + clcommon.Ordinal(v.QueuedPosition) + " in line"
			}
			reasons = append(reasons, reason)
		}
		v.QueuedReason = strings.Join(reasons, "; ")
		switch t.AssigneeID {
		case "":
		case db.OperatorAssignee:
			v.Assignee = &taskboardAgentRef{AgentID: db.OperatorAssignee, Name: db.OperatorAssignee, Operator: true}
		default:
			v.Assignee = &taskboardAgentRef{AgentID: t.AssigneeID, Name: taskboardAgentName(t.AssigneeID)}
		}
		if t.AssigneeID != "" {
			v.AssignedBy, v.AssignedAt = t.AssignedBy, rfc3339(t.AssignedAt)
			v.Held, v.StartedAt = t.Live() && !t.Started(), rfc3339(t.StartedAt)
		}
		for _, q := range questions[t.ID] {
			qv := taskboardQuestionViewOf(t.ID, q, now)
			v.Questions = append(v.Questions, qv)
			if q.Open() {
				v.OpenQuestions++
			}
			v.Waiting = v.Waiting || qv.Waiting
		}
		if t.IsQuestionTask() && len(v.Questions) > 0 {
			v.Question = v.Questions[0]
		}
		v.BlockedOn, v.Column = t.BlockedOn, t.Column
		v.Outcome, v.OutcomeNote, v.Failures = t.Outcome, t.OutcomeNote, t.Failures
		if atts := files[t.ID]; len(atts) > 0 {
			v.Attachments = taskboardAttachmentViews(atts)
		}
		if since, ok := staller.stalled(t); ok {
			v.Stalled, v.IdleSince = true, rfc3339(since)
		}
		v.Kind, v.ParentID = t.Kind, t.ParentID
		if t.IsEpic() {
			v.Progress = progress[t.ID]
			if v.Progress == nil {
				v.Progress = &db.GroupTaskEpicProgress{}
			}
			v.CloseSuggestedAt = rfc3339(t.CloseSuggestedAt)
		}
		a := activity[t.ID]
		v.CommentCount = a.Comments
		v.LastEditedBy, v.LastEditedAt = a.LastEditedBy, rfc3339(a.LastEditedAt)
		v.LastEditedByName, v.CreatedByName = actorName(a.LastEditedBy), actorName(t.CreatedBy)
		out = append(out, v)
	}
	linker.finish()
	stampTaskRefStatus(out, taskboardShowsPRTitles(r))
	return out, nil
}

func writeTaskboardTask(w http.ResponseWriter, r *http.Request, status int, g *db.AgentGroup, t *db.GroupTask) {
	views, err := taskboardViews(r, g.Name, []*db.GroupTask{t})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, status, views[0])
}

// writeTaskboardTaskLimit is writeTaskboardTask with the limit the write
// met.
func writeTaskboardTaskLimit(w http.ResponseWriter, r *http.Request, status int, g *db.AgentGroup, t *db.GroupTask, note *taskboardLimitNote, started ...*taskProcessStart) {
	views, err := taskboardViews(r, g.Name, []*db.GroupTask{t})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	views[0].Limit = note
	if len(started) > 0 {
		views[0].ProcessStart = started[0]
	}
	writeJSON(w, status, views[0])
}

// writeTaskboardTaskLinked is writeTaskboardTask with the task's dashboard
// link, for show and add: a caller on this node gets it, a linked node's
// does not (its operator opens the task from its own dashboard).
func writeTaskboardTaskLinked(w http.ResponseWriter, r *http.Request, status int, g *db.AgentGroup, t *db.GroupTask, note *taskboardLimitNote, started ...*taskProcessStart) {
	views, err := taskboardViews(r, g.Name, []*db.GroupTask{t})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	views[0].Limit = note
	if len(started) > 0 {
		views[0].ProcessStart = started[0]
	}
	views[0].ResolveNotes = refResolveNotes(r)
	stampTaskThreads(r, views)
	if taskboardPeerAuthor(r) == "" {
		views[0].URL = taskboardTaskURL(g.Name, t.ID)
	}
	writeJSON(w, status, views[0])
}

// writeTaskboardError maps a store error onto the wire.
func writeTaskboardError(w http.ResponseWriter, err error) {
	var conflict *db.GroupTaskConflict
	switch {
	case errors.Is(err, db.ErrGroupTaskNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, db.ErrGroupTaskCap):
		writeError(w, http.StatusConflict, "cap", err.Error())
	case errors.As(err, &conflict):
		status := http.StatusConflict
		if conflict.Code == "invalid_arg" {
			status = http.StatusBadRequest
		}
		writeError(w, status, conflict.Code, conflict.Msg)
	default:
		writeError(w, http.StatusInternalServerError, "db", err.Error())
	}
}

// ---- validation ----

// validateTaskTitle: one line of valid UTF-8 with no control characters,
// 1-200 bytes. A title is shown in listings and inbox mail and never reaches
// tmux send-keys; a future path that sends one toward a pane must still run
// the rename-title gate at that sink.
func validateTaskTitle(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("a title is required")
	}
	if len(s) > maxTaskTitleBytes {
		return "", fmt.Errorf("a title is at most %d bytes", maxTaskTitleBytes)
	}
	if !utf8.ValidString(s) {
		return "", errors.New("a title must be valid UTF-8")
	}
	for _, r := range s {
		if taskTextForbidden(r, false) {
			return "", errors.New("a title is one line with no control or format characters")
		}
	}
	return s, nil
}

// validateTaskText bounds a body or a reason: valid UTF-8, no control
// characters but newline and tab.
func validateTaskText(what, s string, max int) (string, error) {
	if len(s) > max {
		return "", fmt.Errorf("%s is at most %d bytes", what, max)
	}
	if !utf8.ValidString(s) {
		return "", fmt.Errorf("%s must be valid UTF-8", what)
	}
	for _, r := range s {
		if taskTextForbidden(r, true) {
			return "", fmt.Errorf("%s has a control or format character", what)
		}
	}
	return s, nil
}

var (
	taskRefIDRe     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*-[A-Za-z0-9]+$`)
	taskRefLinearRe = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[0-9]+$`)
	taskRefGitHubRe = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9._-]+)#([0-9]+)$`)
)

// parseTaskRef reads a task's external reference: an http(s) URL (its kind
// derived from the host), owner/repo#n for GitHub, or a bare tracker id —
// UPPER-123 is Linear, lower-case <workspace>-<hash> is awb — optionally
// prefixed awb: or linear:. The URL is the ref's main datum: an awb id takes
// its link from the configured awb server (awbIssueURL); a Linear id has
// none until a lookup gives it one (resolve_ref, an import).
func parseTaskRef(raw, label string) (kind, refURL, refLabel string, err error) {
	raw, label = strings.TrimSpace(raw), strings.TrimSpace(label)
	if err := validateTaskRefLabel(label); err != nil {
		return "", "", "", err
	}
	if raw == "" {
		return "", "", "", nil
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if err := validateTaskRefURL(raw); err != nil {
			return "", "", "", err
		}
		derived := deriveTaskLabel(raw)
		host := ""
		if u, perr := url.Parse(raw); perr == nil {
			host = strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
		}
		kind = "url"
		switch {
		case (host == "linear.app" || strings.HasSuffix(host, ".linear.app")) && linearIssueRe.MatchString(derived):
			kind = "linear"
		case host == "github.com":
			kind = "github"
		case derived != "" && derived != host && strings.Contains(raw, "#/issues/"):
			kind = "awb"
		}
		return kind, raw, firstNonEmpty(label, derived), nil
	}
	if m := taskRefGitHubRe.FindStringSubmatch(raw); m != nil {
		u := "https://github.com/" + m[1] + "/" + m[2] + "/issues/" + m[3]
		return "github", u, firstNonEmpty(label, m[1]+"/"+m[2]+"#"+m[3]), nil
	}
	id, explicit := raw, ""
	if p, rest, ok := strings.Cut(raw, ":"); ok && (strings.EqualFold(p, "awb") || strings.EqualFold(p, "linear")) {
		id, explicit = strings.TrimSpace(rest), strings.ToLower(p)
	}
	if !taskRefIDRe.MatchString(id) {
		return "", "", "", fmt.Errorf("%q is not a ref: give an http(s) URL, owner/repo#n, or a tracker id such as tcl-a1b2c3 or LIN-123", raw)
	}
	if explicit == "linear" || explicit == "" && taskRefLinearRe.MatchString(id) {
		id = strings.ToUpper(id)
		if !taskRefLinearRe.MatchString(id) {
			return "", "", "", fmt.Errorf("%q is not a Linear issue id (TEAM-123)", raw)
		}
		return "linear", "", firstNonEmpty(label, id), nil
	}
	norm, fault := validateAWBIssueRef(id)
	if fault != nil {
		return "", "", "", errors.New(fault.Msg)
	}
	return "awb", awbIssueURL(norm), firstNonEmpty(label, norm), nil
}

// awbBaseURL is the awb server's web base, or "" when none is known: the
// configured awb proxy's, or the awb CLI's (awbLinkBase).
func awbBaseURL() string {
	base, _ := awbLinkBase()
	return base
}

// linkLocalAWBRef links a link-less awb ref (its label the id) on the awb
// server at base, and marks a ref linked there as Local, with its id.
func linkLocalAWBRef(ref *taskboardRef, base string) {
	if base == "" {
		return
	}
	if ref.URL == "" {
		id, fault := validateAWBIssueRef(ref.Label)
		if fault != nil {
			return
		}
		u := base + "/#/issues/" + id
		if validateTaskRefURL(u) != nil {
			return
		}
		ref.URL = u
	}
	if strings.HasPrefix(ref.URL, base+"/#/issues/") {
		if id, fault := validateAWBIssueRef(deriveTaskLabel(ref.URL)); fault == nil {
			ref.Local, ref.ID = true, id
		}
	}
}

// awbIssueURL is an awb issue's link on the configured awb server, as
// deriveTaskLabel reads it back: <base>/#/issues/<id>. It is "" without a
// configured server or for something that is not an awb id.
func awbIssueURL(id string) string {
	norm, fault := validateAWBIssueRef(id)
	if fault != nil {
		return ""
	}
	base := awbBaseURL()
	if base == "" {
		return ""
	}
	u := base + "/#/issues/" + norm
	if validateTaskRefURL(u) != nil {
		return ""
	}
	return u
}

func decodeTaskboardBody(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeTaskboardBodyLimit(w, r, v, 64<<10)
}

// decodeTaskboardBodyLimit is decodeTaskboardBody for a body of up to limit
// bytes.
func decodeTaskboardBodyLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

type taskboardPositionBody struct {
	Top    bool   `json:"top,omitempty"`
	Bottom bool   `json:"bottom,omitempty"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	// Stage, on a move, is the stage the caller expects the task to land
	// in (idea or next): a move whose anchor has since crossed to the other
	// stage answers 409 stale instead of promoting or demoting the task.
	Stage string `json:"stage,omitempty"`
}

func (p taskboardPositionBody) position() (db.GroupTaskPosition, error) {
	n := 0
	for _, set := range []bool{p.Top, p.Bottom, p.Before != "", p.After != ""} {
		if set {
			n++
		}
	}
	if n > 1 {
		return db.GroupTaskPosition{}, errors.New("give at most one of top, bottom, before, after")
	}
	stage := strings.TrimSpace(p.Stage)
	if stage != "" && !db.IsGroupTaskStage(stage) {
		return db.GroupTaskPosition{}, errors.New("stage is backlog, idea or next")
	}
	return db.GroupTaskPosition{Top: p.Top, Bottom: p.Bottom,
		Before: strings.TrimSpace(p.Before), After: strings.TrimSpace(p.After), Stage: stage}, nil
}

func cleanTaskIDs(ids []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		if !db.IsGroupTaskID(id) {
			return nil, fmt.Errorf("%q is not a task id (tk_ and 8 hex digits)", guideText(id, 40))
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) > db.GroupTaskDepsCap {
		return nil, fmt.Errorf("a task depends on at most %d tasks", db.GroupTaskDepsCap)
	}
	return out, nil
}

// ---- handlers ----

// GET /v1/groups/{name}/taskboard[?stage=backlog|idea|next][&all=1] — the
// board in the operator's order: next, then ideas, then the backlog; with
// all, the done and dropped tasks not yet archived.
func handleTaskboardList(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	if !taskboardEnabled(w) || !requireTaskboard(w, r, g, false) {
		return
	}
	stage := r.URL.Query().Get("stage")
	if stage != "" && !db.IsGroupTaskStage(stage) {
		writeError(w, http.StatusBadRequest, "invalid_arg", "stage is backlog, idea or next")
		return
	}
	all, archived := r.URL.Query().Get("all"), r.URL.Query().Get("archived")
	// kind=epic|task and parent=tk_… narrow the list (`ls --epic`,
	// `taskboard epics`).
	kind, parent := r.URL.Query().Get("kind"), r.URL.Query().Get("parent")
	if (kind != "" && kind != db.GroupTaskKindEpic && kind != "task") || (parent != "" && !db.IsGroupTaskID(parent)) {
		writeError(w, http.StatusBadRequest, "invalid_arg", "kind is epic or task, and parent an epic's task id")
		return
	}
	tasks, err := db.ListGroupTasks(g.ID, db.GroupTaskListOpts{Stage: stage, Closed: all == "1" || all == "true",
		Archived: archived == "1" || archived == "true", Kind: kind, Parent: parent})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	views, err := taskboardViews(r, g.Name, tasks)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	stampTaskThreads(r, views)
	lock, err := db.GetTaskboardLock(g.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	columns, err := taskboardColumnViews(g)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	out := map[string]any{"group": g.Name, "tasks": views, "locked": lock.Locked, "columns": columns}
	if builtins := taskboardBuiltinColumnStates(g); len(builtins) > 0 {
		out["builtin_columns"] = builtins
	}
	if lock.Locked {
		out["writers"] = lock.Writers
		// writer_names reads the same list as a person would say it.
		labels := newTaskboardLabeler(g)
		for _, id := range lock.Writers {
			labels.learn(id)
		}
		names := make([]string, 0, len(lock.Writers))
		for _, id := range lock.Writers {
			names = append(names, labels.label(id))
		}
		out["writer_names"] = names
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /v1/taskboard — the board of the calling agent's group, when it is an
// active member of exactly one group; `taskboard ls` with no group.
func handleTaskboardListOwnGroup(w http.ResponseWriter, r *http.Request) {
	if !taskboardEnabled(w) {
		return
	}
	conv := confirmedAgentConv(r)
	if conv == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "name a group")
		return
	}
	groups, err := db.ListGroupsForConv(conv)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	var active []*db.AgentGroup
	for _, g := range groups {
		if !g.IsArchived() {
			active = append(active, g)
		}
	}
	if len(active) != 1 {
		writeError(w, http.StatusBadRequest, "invalid_arg",
			fmt.Sprintf("you are in %d active groups; name the group", len(active)))
		return
	}
	handleTaskboardList(w, r, active[0])
}

// POST /v1/groups/{name}/taskboard/tasks {title, body, ref, ref_label, stage,
// after:[deps], position:{top|bottom|before|after}, resolve_ref} — capture
// lands in ideas unless stage is next. resolve_ref fills the link of a bare
// awb or Linear id through the tracker proxy, as an import does (the title
// stays the one given). {refs:[…]} and/or {lines:[…]} (with an optional stage)
// import a batch instead; see handleTaskboardImport.
func handleTaskboardCreate(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	r = withRefNotes(r) // a resolve_ref that links nothing says why
	if !taskboardEnabled(w) {
		return
	}
	var body struct {
		Title    string                `json:"title"`
		Body     string                `json:"body"`
		Ref      string                `json:"ref"`
		RefLabel string                `json:"ref_label"`
		Stage    string                `json:"stage"`
		After    []string              `json:"after"`
		Position taskboardPositionBody `json:"position"`
		// ResolveRef looks a bare awb or Linear id up, as the caller, to fill
		// its link (`taskboard add --resolve-ref`).
		ResolveRef bool `json:"resolve_ref"`
		// AddRefs are the task's refs after ref, or all of them without
		// one (tk_01ad0884).
		AddRefs []string `json:"add_refs"`
		// Refs and Lines make the request an import (taskboard_import.go):
		// one task per ref or line, refused per item.
		Refs  []string `json:"refs"`
		Lines []string `json:"lines"`
		// The task's start state, in this one create: status open (the
		// default), blocked (with block_reason) or done (logged after the
		// fact); to is its assignee: who holds it (in progress, so next) or,
		// done, who did it. With "start": false the assignee holds it in
		// stage (idea, the default, or next) without starting it.
		Status      string `json:"status"`
		BlockReason string `json:"block_reason"`
		To          string `json:"to"`
		Start       *bool  `json:"start"`
		// Mine assigns the task to the calling agent (`add --mine`).
		Mine bool `json:"mine"`
		// Blocks names a live task of the board that waits on the new
		// operator task (`add --assignee operator --blocks tk_…`): in the
		// same write it gains the new task as a dependency and is blocked on
		// it. It is gated as a change of that task.
		Blocks string `json:"blocks"`
		// Question makes the task a question for the operator (`taskboard
		// ask-operator <group>`), its first question: to is the operator,
		// implied when left out.
		Question *db.GroupTaskQuestion `json:"question"`
		// Kind "epic" makes the task an epic (`add --epic`); parent puts
		// the new task in an epic of the board (`add --parent tk_…`).
		Kind   string `json:"kind"`
		Parent string `json:"parent"`
		// OverLimit lets the operator put the task in a full lane
		// (docs/taskboard.md "Limits").
		OverLimit bool `json:"over_limit"`
		// Process is the task's choice of process (`add --process`): a
		// template id starts it for the new task at once, as the caller;
		// "none" keeps the board's default way of working off it.
		Process string `json:"process"`
		// Thread is a post (po_…) of the chat thread that gets the task (`add --thread`).
		Thread string `json:"thread"`
		// Note are the assigner's words, as in an assign.
		Note string `json:"note"`
	}
	// A multipart create carries its files beside the JSON (a "task" part);
	// the task and its files land in one transaction.
	files, ok := decodeTaskboardRequest(w, r, &body)
	if !ok {
		return
	}
	// An agent that owns the board but does not write it creates its own
	// tasks only: each is assigned to it as it is created. What taskboard.own
	// does not cover (an import, an unassigned task, a place in the queue)
	// goes through the write gate, so --ask-human can still ask for write.
	needsWrite := len(body.Refs) > 0 || len(body.Lines) > 0 || body.Position != (taskboardPositionBody{}) ||
		(strings.TrimSpace(body.To) == "" && !body.Mine && body.Stage != "")
	ownOnly := !needsWrite && taskboardOwnOnly(r, g)
	if ownOnly {
		if !requireTaskboardOwn(w, r, g, true) {
			return
		}
	} else if !requireTaskboard(w, r, g, true) {
		return
	}
	if !requireGroupActive(w, g) {
		return
	}
	if len(body.Refs) > 0 || len(body.Lines) > 0 {
		if body.Title != "" || body.Body != "" || body.Ref != "" || body.RefLabel != "" || len(body.AddRefs) > 0 || len(body.After) > 0 ||
			body.Position != (taskboardPositionBody{}) || body.ResolveRef || body.Status != "" || body.BlockReason != "" || body.To != "" || body.Mine || body.Blocks != "" || body.Start != nil || body.Question != nil || len(files) > 0 ||
			body.Kind != "" || body.Parent != "" || body.Thread != "" || body.Note != "" {
			writeError(w, http.StatusBadRequest, "invalid_arg",
				"an import (refs or lines) takes only stage; title, body, ref, after, position and files are for one task")
			return
		}
		if body.Stage != "" && !db.IsGroupTaskStage(body.Stage) {
			writeError(w, http.StatusBadRequest, "invalid_arg", "stage is backlog, idea or next")
			return
		}
		handleTaskboardImport(w, r, g, body.Refs, body.Lines, body.Stage)
		return
	}
	title, err := validateTaskTitle(body.Title)
	if err == nil {
		body.Body, err = validateTaskText("the body", body.Body, maxTaskBodyBytes)
	}
	var kind, refURL, refLabel string
	if err == nil {
		kind, refURL, refLabel, err = parseTaskRef(body.Ref, body.RefLabel)
	}
	var deps []string
	if err == nil {
		deps, err = cleanTaskIDs(body.After)
	}
	var pos db.GroupTaskPosition
	if err == nil {
		pos, err = body.Position.position()
	}
	// A custom column of the board stands in next (tcl-plby5h): the task
	// starts there in the same write.
	var column string
	if err == nil {
		var bad error
		if body.Stage, column, bad, err = taskboardStageColumn(g, strings.TrimSpace(body.Stage)); err != nil {
			writeError(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		err = bad
	}
	// A board that hides its Ideas starts a new task in next unless the
	// caller names the stage (tk_bf5d2b02).
	if err == nil && body.Stage == "" && taskboardIdeasHidden(g) {
		body.Stage = db.GroupTaskStageNext
	}
	status := strings.TrimSpace(body.Status)
	reason := strings.TrimSpace(body.BlockReason)
	if err == nil {
		switch {
		case status != "" && status != db.GroupTaskOpen && status != db.GroupTaskBlocked && status != db.GroupTaskDone:
			err = errors.New("a new task's status is open, blocked or done")
		case status == db.GroupTaskBlocked && reason == "":
			err = errors.New("a blocked task needs block_reason")
		case reason != "" && status != db.GroupTaskBlocked:
			err = errors.New("block_reason is for status blocked")
		}
	}
	if err == nil && reason != "" {
		reason, err = validateTaskText("the block reason", reason, maxTaskReasonLen)
	}
	taskKind, parent := strings.TrimSpace(body.Kind), strings.TrimSpace(body.Parent)
	if err == nil {
		switch {
		case taskKind != "" && taskKind != db.GroupTaskKindEpic:
			err = errors.New("kind is epic, or none for a task")
		case parent != "" && !db.IsGroupTaskID(parent):
			err = errors.New("parent is an epic's task id (tk_…)")
		}
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	// The assignee is gated as an assign is: the caller itself (taking it)
	// on its own taskboard.own, anyone else on taskboard.assign; it must be
	// an active member.
	to := strings.TrimSpace(body.To)
	if body.Question != nil {
		switch {
		case body.Mine || (to != "" && to != db.OperatorAssignee):
			err = errors.New("a question is for the operator (to: operator)")
		case status != "" && status != db.GroupTaskOpen:
			err = errors.New("a question starts open")
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
		if err := db.NormalizeGroupTaskQuestion(body.Question); err != nil {
			writeTaskboardError(w, err)
			return
		}
		// Who asked is the daemon's to say, never the body's.
		body.Question.AskedBy, body.Question.AskedVia, body.Question.Source = "", taskboardPeerAskerPrincipal(r), ""
		to = db.OperatorAssignee
	}
	if body.Mine {
		self, _ := callerAgentID(r)
		switch {
		case to != "":
			err = errors.New("give to or mine, not both")
		case self == "":
			err = errors.New("mine is for an agent: name the assignee (to)")
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
		to = self
	}
	if ownOnly && to == "" {
		to, _ = callerAgentID(r)
	}
	words, err := validateTaskboardNote(body.Note)
	if err == nil && words != "" && to == "" {
		err = errors.New("a note is for whoever is assigned the task (to); without one, write it in the body")
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	var assignee, assigneeConv string
	if to != "" {
		if assignee, assigneeConv, err = resolveTaskboardAssignee(g, to); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
		if assignee == db.OperatorAssignee {
			if !requireTaskboardOperatorAssign(w, r, g, nil) {
				return
			}
		} else if !requireTaskboardAssigneeAction(w, r, g, assignee, true) {
			return
		}
	}
	hold := ""
	if body.Start != nil && !*body.Start {
		switch {
		case assignee == "":
			err = errors.New("start is for a task with an assignee (to)")
		case status == db.GroupTaskDone:
			err = errors.New("a task logged as done is not held")
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
		hold = firstNonEmpty(body.Stage, db.GroupTaskStageIdea)
	}
	// A parked task is never started: an assignee holds it in the backlog.
	if body.Stage == db.GroupTaskStageBacklog && assignee != "" && status != db.GroupTaskDone {
		if body.Start != nil && *body.Start {
			writeError(w, http.StatusBadRequest, "invalid_arg", "a task in the backlog is not started; add it to next or the ideas to start it")
			return
		}
		hold = db.GroupTaskStageBacklog
	}
	// A task that waits on the new operator task is changed in the same
	// write, so its change is gated here too.
	var blocks *db.GroupTask
	if b := strings.TrimSpace(body.Blocks); b != "" {
		switch {
		case assignee != db.OperatorAssignee:
			err = errors.New("blocks is for a task assigned to the operator (to: operator)")
		case status != "" && status != db.GroupTaskOpen:
			err = errors.New("a task that blocks another starts open")
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
		var ok bool
		if blocks, ok = requireTaskboardWaitOn(w, g, b); !ok || !requireTaskboardTaskChange(w, r, g, blocks) {
			return
		}
	}
	if body.ResolveRef {
		refURL = resolveTaskboardRefLink(r, kind, refURL, refLabel)
	}
	kind, refURL, refLabel, moreRefs, err := withAddedTaskRefs(r, kind, refURL, refLabel, body.AddRefs, body.ResolveRef)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	// Before the lanes are locked: it can ask the human.
	var thread *db.ChatPost
	var linker chatCaller
	if body.Thread != "" {
		if linker, thread, ok = taskboardNewTaskThread(w, r, body.Thread); !ok {
			return
		}
	}
	// A task created in a lane (started for an agent, or in a column) meets
	// the lane's limit. Queued, it is created short of the lane: held in
	// next, or out of the column.
	defer lockTaskboardLanes(g.ID)()
	want := &db.GroupTask{GroupID: g.ID, Status: firstNonEmpty(status, db.GroupTaskOpen), AssigneeID: assignee, Column: column}
	if assignee != "" && hold == "" {
		want.StartedAt = time.Now()
	}
	hit, ok := checkTaskboardLimit(w, r, g, nil, want, body.OverLimit)
	if !ok {
		return
	}
	if hit.queued() && column != "" {
		// Kept out of the column, a task started for its assignee lands in
		// In progress, and meets that lane's limit instead.
		column = ""
		if hit, ok = recheckTaskboardInProgress(w, r, g, nil, want, hit, body.OverLimit); !ok {
			return
		}
	}
	if hit.queued() && hit.note.Lane == db.QueueLaneInProgress {
		hold = db.GroupTaskStageNext
	}
	process := strings.TrimSpace(body.Process)
	if process != "" && (taskKind == db.GroupTaskKindEpic || status == db.GroupTaskDone) {
		writeError(w, http.StatusBadRequest, "invalid_arg", "a process runs for a live task, not an epic or one logged done")
		return
	}
	if !validateTaskProcessChoice(w, r, g, process) {
		return
	}
	actor := taskboardActor(r)
	atts, ok := storeTaskUploadsOrFail(w, files, actor)
	if !ok {
		return
	}
	in := db.NewGroupTask{GroupID: g.ID, Title: title, Body: body.Body, Stage: body.Stage,
		RefKind: kind, RefURL: refURL, RefLabel: refLabel, MoreRefs: moreRefs, DependsOn: deps, Position: pos, Actor: actor,
		Status: status, BlockReason: reason, AssigneeID: assignee, AssignedBy: actor, Hold: hold, Attachments: atts,
		Question: body.Question, Column: column, Kind: taskKind, ParentID: parent}
	if blocks != nil {
		in.Blocks, in.BlocksExpect = blocks.ID, blocks.AssigneeID
	}
	t, err := db.CreateGroupTask(in)
	if err != nil {
		writeTaskboardError(w, err)
		return
	}
	if thread != nil {
		// The task is there: without the link the answer has no threads, and chat task add
		// links it.
		if _, err := db.SetChatThreadTask(thread.ID, t.ID, linker.ID, true); err != nil {
			slog.Warn("taskboard: the new task could not be linked to its chat thread", "task", t.ID, "thread", thread.ID, "error", err)
		}
	}
	t, note := queueTaskboardLimit(r, g, hit, t)
	setAuditDetail(r, "created "+t.ID+" in "+g.Name)
	if body.Question != nil {
		// A task made for a question (`ask-operator <group>`) asks its
		// first one; without a title of its own, the task's is the question.
		q := strings.TrimSpace(body.Question.Title)
		if q == "" {
			q = title
		}
		pushOperatorQuestion(r, g.Name, q)
	}
	var started *taskProcessStart
	if process != "" {
		if err := db.SetGroupTaskProcess(t.ID, process); err != nil {
			slog.Warn("taskboard: record the task's process", "task", t.ID, "error", err)
		}
	}
	if process != "" && process != db.GroupTaskProcessNone {
		run := startTaskProcess(r, g, t, process, true)
		started = &run
	} else {
		started = startTaskProcessOnStart(r, g, t)
	}
	// Someone else's new task is briefed as an assign is; work logged as
	// done tells nobody.
	sent := t.Status == db.GroupTaskDone
	if assignee != "" && assignee != db.OperatorAssignee && t.Status != db.GroupTaskDone {
		self, _ := callerAgentID(r)
		by := taskboardCallerName(r)
		n := newTaskboardNotice(r, g, t, boardopts.EventAssigned)
		if assignee != self {
			setAuditTargetConv(r, assigneeConv)
			if note.queued() && t.QueuedFor == db.QueueLaneInProgress {
				subject, text := taskboardQueuedNote(g, t, by, note)
				sent = n.mail(boardopts.RecipientAssignee, assignee, assigneeConv, subject, taskboardWithNote(r, by, words, text))
			} else if !t.Started() {
				subject, text := taskboardHeldNote(g, t, by)
				sent = n.mail(boardopts.RecipientAssignee, assignee, assigneeConv, subject, taskboardWithNote(r, by, words, text))
			} else {
				brief := taskboardBrief(g, t, by)
				if t.Status == db.GroupTaskBlocked {
					brief = "It starts blocked: " + t.BlockReason + "\n" + brief
				}
				sent = n.mail(boardopts.RecipientAssignee, assignee, assigneeConv, taskboardSubject(g, t, "assigned to you by "+by),
					taskboardWithNote(r, by, words, taskboardLinked(g, t, brief)))
			}
		}
		n.others(fmt.Sprintf("added and assigned to %s by %s", taskboardAgentLabel(assignee), by), "", boardopts.RecipientAssignee)
		announceTaskboardLimit(r, g, t, note, n.told)
	} else {
		announceTaskboardLimit(r, g, t, note, nil)
	}
	recordTaskboardNote(r, g, t, words, !sent)
	writeTaskboardTaskLinked(w, r, http.StatusCreated, g, t, note, started)
}

func handleTaskboardShow(w http.ResponseWriter, r *http.Request, t *db.GroupTask, g *db.AgentGroup) {
	if !t.IsEpic() {
		writeTaskboardTaskLinked(w, r, http.StatusOK, g, t, nil)
		return
	}
	views, err := taskboardViews(r, g.Name, []*db.GroupTask{t})
	if err == nil {
		var children []*db.GroupTask
		if children, err = db.ListGroupTaskChildren(t.ID); err == nil {
			views[0].Children, err = taskboardViews(r, g.Name, children)
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	stampTaskThreads(r, views)
	if taskboardPeerAuthor(r) == "" {
		views[0].URL = taskboardTaskURL(g.Name, t.ID)
	}
	writeJSON(w, http.StatusOK, views[0])
}

// GET /v1/taskboard/tasks/{id}/events: the activity stream, as "events"
// (taskboard_comments.go).
func handleTaskboardEvents(w http.ResponseWriter, r *http.Request, t *db.GroupTask, g *db.AgentGroup) {
	handleTaskboardActivity(w, r, t, g)
}

// PATCH /v1/taskboard/tasks/{id} {title?, body?, ref?, ref_label?,
// clear_ref?, resolve_ref?, add_refs?, rm_refs?, first_ref?, add_deps?, rm_deps?} —
// resolve_ref looks a bare awb or Linear id up through its tracker proxy to
// fill its link, as an add does: the new ref's (and add_refs'), or with no
// ref given the task's own link-less one. ref and ref_label are the task's
// first ref, and clear_ref takes it off (the next one becomes first);
// clear_refs takes them all off; rm_refs takes refs off by #position, link
// or label, and add_refs appends refs (tk_01ad0884). first_ref, named as
// rm_refs names one, moves that ref to the front after the others apply:
// the first ref is what --ref and the List show (tk_39630a0f).
func handleTaskboardEdit(w http.ResponseWriter, r *http.Request, t *db.GroupTask, g *db.AgentGroup) {
	r = withRefNotes(r) // a resolve_ref that links nothing says why
	var body struct {
		Title      *string  `json:"title"`
		Body       *string  `json:"body"`
		Ref        *string  `json:"ref"`
		RefLabel   *string  `json:"ref_label"`
		ClearRef   bool     `json:"clear_ref"`
		ClearRefs  bool     `json:"clear_refs"`
		ResolveRef bool     `json:"resolve_ref"`
		AddRefs    []string `json:"add_refs"`
		RmRefs     []string `json:"rm_refs"`
		FirstRef   string   `json:"first_ref"`
		AddDeps    []string `json:"add_deps"`
		RmDeps     []string `json:"rm_deps"`
		// Parent moves the task into that epic of the board; clear_parent
		// takes it out of its epic (`edit --parent tk_… | --rm-parent`).
		Parent      *string `json:"parent"`
		ClearParent bool    `json:"clear_parent"`
		// Process changes the task's choice of process (`edit --process`): a
		// template id, "none", or "" to follow the board's default again.
		Process *string `json:"process"`
	}
	if !requireTaskboardTaskChange(w, r, g, t) || !decodeTaskboardBody(w, r, &body) {
		return
	}
	if body.Process != nil {
		choice := strings.TrimSpace(*body.Process)
		if choice != "" && t.IsEpic() {
			writeError(w, http.StatusBadRequest, "invalid_arg", "an epic runs no process: give one to its tasks")
			return
		}
		if !validateTaskProcessChoice(w, r, g, choice) {
			return
		}
		body.Process = &choice
	}
	if body.Title != nil || body.Body != nil {
		// A question task made for a mirrored question shows its original
		// (the access request the operator decides on it, say): only the
		// original says what it asks (taskboard_mirror.go).
		if mirrored, err := db.IsMirroredQuestionTask(t); err != nil {
			writeError(w, http.StatusInternalServerError, "db", err.Error())
			return
		} else if mirrored {
			writeError(w, http.StatusConflict, "mirrored", "this task mirrors a question asked in Messages or an access request; its title and text are not edited")
			return
		}
	}
	edit := db.GroupTaskEdit{Actor: taskboardActor(r)}
	var err error
	if body.Title != nil {
		var title string
		if title, err = validateTaskTitle(*body.Title); err == nil {
			edit.Title = &title
		}
	}
	if err == nil && body.Body != nil {
		var text string
		if text, err = validateTaskText("the body", *body.Body, maxTaskBodyBytes); err == nil {
			edit.Body = &text
		}
	}
	if err == nil {
		switch {
		case body.ClearRef:
			empty := ""
			edit.RefKind, edit.RefURL, edit.RefLabel = &empty, &empty, &empty
		case body.Ref != nil:
			label := ""
			if body.RefLabel != nil {
				label = *body.RefLabel
			}
			var kind, refURL, refLabel string
			if kind, refURL, refLabel, err = parseTaskRef(*body.Ref, label); err == nil {
				if body.ResolveRef {
					refURL = resolveTaskboardRefLink(r, kind, refURL, refLabel)
				}
				edit.RefKind, edit.RefURL, edit.RefLabel = &kind, &refURL, &refLabel
			}
		case body.ResolveRef && body.RefLabel != nil:
			err = errors.New("resolve_ref links a ref: give it with ref, or alone for the task's own")
		case body.ResolveRef && len(body.AddRefs) > 0:
			// It links the refs being added.
		case body.ResolveRef:
			// The task's own ref, linked now if it has no link yet: the id
			// is its label (an awb or Linear ref stored without a link).
			if t.RefKind == "" {
				err = errors.New("the task has no ref to resolve")
			} else if t.RefURL == "" {
				if kind, refURL, _, perr := parseTaskRef(t.RefKind+":"+t.RefLabel, ""); perr == nil && kind == t.RefKind {
					if refURL == "" {
						refURL = resolveTaskboardRefLink(r, kind, refURL, t.RefLabel)
					}
					if refURL != "" {
						edit.RefURL = &refURL
					}
				} else {
					noteRefResolve(r, t.RefLabel, "only an awb or Linear id is resolved")
				}
			}
		case body.RefLabel != nil:
			if t.RefKind == "" {
				err = errors.New("the task has no ref to label")
			} else if err = validateTaskRefLabel(*body.RefLabel); err == nil {
				label := strings.TrimSpace(*body.RefLabel)
				edit.RefLabel = &label
			}
		}
	}
	// Every ref change is made on the whole list, so a first ref taken off
	// (clear_ref, ref "") makes the next one first, and one set to a ref the
	// task already has is not there twice.
	if err == nil && (body.ClearRef || body.ClearRefs || body.Ref != nil || body.RefLabel != nil || body.ResolveRef ||
		len(body.AddRefs) > 0 || len(body.RmRefs) > 0 || strings.TrimSpace(body.FirstRef) != "") {
		list := editRefsOf(t, edit)
		if body.ClearRefs {
			list = nil
		}
		var add []db.GroupTaskRef
		if list, err = removeTaskRefs(list, body.RmRefs); err == nil {
			add, err = parseTaskRefs(r, body.AddRefs, body.ResolveRef)
		}
		if err == nil {
			list, err = addTaskRefs(nil, append(list, add...))
		}
		// first_ref names a ref of the list as it now is, one just added
		// included.
		if err == nil && strings.TrimSpace(body.FirstRef) != "" {
			list, err = firstTaskRef(list, body.FirstRef)
		}
		if err == nil {
			setTaskRefs(&edit, list)
		}
	}
	if err == nil {
		edit.AddDeps, err = cleanTaskIDs(body.AddDeps)
	}
	if err == nil {
		edit.RmDeps, err = cleanTaskIDs(body.RmDeps)
	}
	if err == nil {
		switch {
		case body.ClearParent && body.Parent != nil:
			err = errors.New("give parent or clear_parent, not both")
		case body.ClearParent:
			none := ""
			edit.ParentID = &none
		case body.Parent != nil:
			p := strings.TrimSpace(*body.Parent)
			if !db.IsGroupTaskID(p) {
				err = errors.New("parent is an epic's task id (tk_…); clear_parent takes the task out of its epic")
			}
			edit.ParentID = &p
		}
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	out, err := db.EditGroupTask(t.ID, edit)
	if err != nil {
		writeTaskboardError(w, err)
		return
	}
	setAuditDetail(r, "edited "+t.ID)
	var started *taskProcessStart
	if body.Process != nil {
		if err := db.SetGroupTaskProcess(out.ID, *body.Process); err != nil {
			writeError(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		// A task already under way starts the process it now follows: as
		// its editor's run when the edit named it, as the board's way of
		// working when it went back to the board's default.
		named := *body.Process != "" && *body.Process != db.GroupTaskProcessNone
		started = startTaskProcessOnStart(r, g, out, named)
	}
	views, err := taskboardViews(r, g.Name, []*db.GroupTask{out})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	views[0].ResolveNotes = refResolveNotes(r)
	views[0].ProcessStart = started
	writeJSON(w, http.StatusOK, views[0])
}

// POST /v1/taskboard/tasks/{id}/move {top|bottom|before|after, stage?} —
// crossing the ideas divider (before/after a task of the other stage)
// promotes or demotes, unless stage says where the caller expects it.
//
// Reordering is a board write (taskboard.write). An agent with only
// taskboard.own orders its own tasks among themselves: it moves a task it
// holds before or after another task it holds. That reorders its own lane;
// in the stage's order the task may pass others' tasks that sit between its
// own, but it never lands anywhere but beside one of its own. Top and bottom
// are of the whole stage, so they stay a write.
func handleTaskboardMove(w http.ResponseWriter, r *http.Request, t *db.GroupTask, g *db.AgentGroup) {
	var body taskboardPositionBody
	if !decodeTaskboardBody(w, r, &body) {
		return
	}
	pos, err := body.position()
	if err == nil && !pos.Top && !pos.Bottom && pos.Before == "" && pos.After == "" {
		err = errors.New("give one of top, bottom, before, after")
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	if !requireTaskboardMove(w, r, g, t, pos) {
		return
	}
	out, err := db.MoveGroupTask(t.ID, pos, taskboardActor(r))
	if err != nil {
		writeTaskboardError(w, err)
		return
	}
	setAuditDetail(r, "moved "+t.ID)
	writeTaskboardTask(w, r, http.StatusOK, g, out)
}

// POST /v1/taskboard/tasks/{id}/stage {"stage":"next"|"idea"|"backlog"} —
// promote to the end of the queue, or demote to the top of the ideas or of
// the backlog (parked: held, out of its column and queue).
func handleTaskboardStage(w http.ResponseWriter, r *http.Request, t *db.GroupTask, g *db.AgentGroup) {
	var body struct {
		Stage string `json:"stage"`
		// OverLimit lets the operator move the task into a full lane.
		OverLimit bool `json:"over_limit"`
	}
	if !requireTaskboardTaskChange(w, r, g, t) || !decodeTaskboardBody(w, r, &body) {
		return
	}
	stage := strings.TrimSpace(body.Stage)
	var out *db.GroupTask
	var err error
	// A move into a column, or out of one back to In progress, meets the
	// lane's limit; queued, the task stays where it is, in line.
	var hit *taskboardLimitHit
	toColumn := func(slug string) bool {
		want := *t
		want.Column, want.Stage = slug, db.GroupTaskStageNext
		var ok bool
		hit, ok = checkTaskboardLimit(w, r, g, t, &want, body.OverLimit)
		return ok
	}
	if !requireTaskboardOverLimit(w, r, g, body.OverLimit) {
		return
	}
	defer lockTaskboardLanes(g.ID)()
	ft, fresh := freshTaskboardTask(w, t)
	if !fresh {
		return
	}
	t = ft
	switch stage {
	case "":
		writeError(w, http.StatusBadRequest, "invalid_arg", "stage is backlog, idea, next or a custom column of the board")
		return
	case db.GroupTaskStageNext:
		// Back to next from a custom column (In progress for a started task).
		if t.Column != "" {
			if !toColumn("") {
				return
			}
			if hit.queued() {
				out = t
				break
			}
			out, err = db.SetGroupTaskColumn(t.ID, "", taskboardActor(r), t.AssigneeID)
			break
		}
		out, err = db.SetGroupTaskStage(t.ID, stage, taskboardActor(r))
	case db.GroupTaskStageIdea, db.GroupTaskStageBacklog:
		if t.IsEpic() && stage == db.GroupTaskStageBacklog {
			writeError(w, http.StatusBadRequest, "invalid_arg", "an epic is not parked; park its tasks")
			return
		}
		out, err = db.SetGroupTaskStage(t.ID, stage, taskboardActor(r))
	default:
		// A custom column of the board (tcl-plby5h), by slug or label.
		col, ok, ferr := findTaskboardColumn(g, stage)
		if ferr != nil {
			writeError(w, http.StatusInternalServerError, "db", ferr.Error())
			return
		}
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_arg",
				fmt.Sprintf("stage is backlog, idea, next or a custom column of the board; %s has no column %q", g.Name, guideText(stage, 40)))
			return
		}
		stage = col.Slug
		if !toColumn(col.Slug) {
			return
		}
		if hit.queued() {
			out = t
			break
		}
		out, err = db.SetGroupTaskColumn(t.ID, col.Slug, taskboardActor(r), t.AssigneeID)
	}
	if err != nil {
		writeTaskboardError(w, err)
		return
	}
	out, note := finishTaskboardLimit(r, g, hit, out)
	setAuditDetail(r, t.ID+" to "+stage)
	writeTaskboardTaskLimit(w, r, http.StatusOK, g, out, note)
}

// POST /v1/taskboard/tasks/{id}/status {"status":"blocked","reason":…} |
// {"status":"open"} (unblock, or reopen a closed task where it was) |
// {"status":"done"|"dropped","reason"?}
func handleTaskboardStatus(w http.ResponseWriter, r *http.Request, t *db.GroupTask, g *db.AgentGroup) {
	var body struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
		// On, with status blocked, blocks the task waiting on another task
		// of the board (`block --on tk_…`): it becomes a dependency, the
		// reason says "waiting on operator: <title>", and closing it as
		// done reopens this task.
		On string `json:"on"`
		// Force closes an epic as done while children of it are still open.
		Force bool `json:"force"`
		// OverLimit lets the operator reopen an assigned task into a full In
		// progress.
		OverLimit bool `json:"over_limit"`
	}
	if !decodeTaskboardBody(w, r, &body) {
		return
	}
	if on := strings.TrimSpace(body.On); on != "" {
		handleTaskboardBlockOn(w, r, t, g, on, body.Status, body.Reason)
		return
	}
	reason, err := validateTaskText("the reason", strings.TrimSpace(body.Reason), maxTaskReasonLen)
	switch {
	case err != nil:
	case body.Status == db.GroupTaskBlocked && reason == "":
		err = errors.New("a block needs a reason")
	case body.Status != db.GroupTaskOpen && body.Status != db.GroupTaskBlocked &&
		body.Status != db.GroupTaskDone && body.Status != db.GroupTaskDropped:
		err = errors.New("status is open, blocked, done or dropped")
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	// Closing an assigned task (done or dropped) is the assignee's own
	// (taskboard.own) or an assigner's (taskboard.assign); everything else is
	// a write, or the assignee's own change of its task.
	closing := body.Status == db.GroupTaskDone || body.Status == db.GroupTaskDropped
	if closing && body.Status == db.GroupTaskDone && t.AssigneeID == db.OperatorAssignee && t.Live() {
		// Only the operator, or an assigner, closes an operator task as done:
		// the agent that asked may withdraw it (drop), not answer it.
		if _, ok := requireGroupPermission(w, r, PermTaskboardAssign, g, ActionContext{Group: g.Name}); !ok {
			return
		}
	} else if closing && t.AssigneeID != "" && t.Live() {
		if !requireTaskboardHolderAction(w, r, g, t, false) {
			return
		}
	} else if !requireTaskboardTaskChange(w, r, g, t) {
		return
	}
	var waiters []string
	if closing {
		waiters = taskboardWaitersBefore(t)
	}
	// Reopened where it was, a started task is back in In progress and
	// meets its limit; queued, it comes back held, in line.
	var hit *taskboardLimitHit
	if body.Status == db.GroupTaskOpen && !t.Live() {
		defer lockTaskboardLanes(g.ID)()
		ft, fresh := freshTaskboardTask(w, t)
		if !fresh {
			return
		}
		t = ft
		want := *t
		want.Status = db.GroupTaskOpen
		var ok bool
		if hit, ok = checkTaskboardLimit(w, r, g, t, &want, body.OverLimit); !ok {
			return
		}
	} else if !requireTaskboardOverLimit(w, r, g, body.OverLimit) {
		return
	}
	out, err := db.SetGroupTaskStatusForced(t.ID, body.Status, reason, taskboardActor(r), t.AssigneeID, body.Force)
	if err != nil {
		writeTaskboardError(w, err)
		return
	}
	out, note := finishTaskboardLimit(r, g, hit, out)
	setAuditDetail(r, t.ID+" "+body.Status)
	if closing && t.Live() {
		mailTaskboardWaiters(r, g, out, body.Status, reason, waiters, t.AssigneeID == db.OperatorAssignee)
	}
	writeTaskboardTaskLimit(w, r, http.StatusOK, g, out, note)
}

// taskboardSweepInterval is how often done and dropped tasks are archived and
// purged.
const taskboardSweepInterval = time.Hour

// startTaskboardSweep runs sweepTaskboard at start and then hourly.
func startTaskboardSweep(stop <-chan struct{}) {
	go func() {
		sweepTaskboard(time.Now())
		t := time.NewTicker(taskboardSweepInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				sweepTaskboard(time.Now())
			}
		}
	}()
}

// sweepTaskboard archives the done and dropped tasks closed longer ago than
// taskboard.archive_after_days and purges those past taskboard.retention_days.
// It does nothing while features.taskboard is off.
func sweepTaskboard(now time.Time) {
	cfg, _ := config.Load()
	if !cfg.TaskboardEnabled() {
		return
	}
	archiveDays, retentionDays := cfg.TaskboardRetention()
	day := 24 * time.Hour
	archived, purged, err := db.SweepGroupTasks(now.Add(-time.Duration(archiveDays)*day),
		now.Add(-time.Duration(retentionDays)*day))
	if err != nil {
		slog.Warn("taskboard sweep failed", "error", err)
		return
	}
	if archived > 0 || purged > 0 {
		slog.Info("taskboard sweep", "archived", archived, "purged", purged)
	}
	// A purged task took its files' rows with it; their blobs go here.
	collectTaskBlobs(now)
}
