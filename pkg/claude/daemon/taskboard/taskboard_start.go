package taskboard

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/boardopts"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Assigned ideas (tk_3826822a). An assignee, agent or operator, may hold a
// task without starting it: an idea to triage, or queued in next. It is in
// progress only once started.

// POST /v1/taskboard/tasks/{id}/start {"start": true|false, "stage": "backlog"|"idea"|"next"}
// — start a task its assignee holds (the default), or put a started one back
// to be held in stage (its own stage when omitted). The holder's action: the
// assignee itself under taskboard.own, anyone else under taskboard.assign.
func handleTaskboardStart(w http.ResponseWriter, r *http.Request, t *db.GroupTask, g *db.AgentGroup) {
	var body struct {
		Start *bool  `json:"start"`
		Stage string `json:"stage"`
		// OverLimit lets the operator start the task in a full In progress.
		OverLimit bool `json:"over_limit"`
	}
	if r.ContentLength != 0 && !decodeTaskboardBody(w, r, &body) {
		return
	}
	start := body.Start == nil || *body.Start
	stage := strings.TrimSpace(body.Stage)
	if start && stage != "" {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "a started task is in progress; stage names where a held one sits")
		return
	}
	if t.AssigneeID == "" {
		core.WriteError(w, http.StatusConflict, "not_assigned", "task "+t.ID+" is not assigned; take it or assign it")
		return
	}
	if !requireTaskboardHolderAction(w, r, g, t, true) {
		return
	}
	// A start enters In progress and meets its limit; queued, the task
	// stays held and waits in line.
	defer lockTaskboardLanes(g.ID)()
	ft, fresh := freshTaskboardTask(w, t)
	if !fresh {
		return
	}
	t = ft
	want := *t
	if start {
		want.StartedAt = time.Now()
	}
	hit, ok := checkTaskboardLimit(w, r, g, t, &want, body.OverLimit)
	if !ok {
		return
	}
	out := t
	if !hit.queued() {
		var err error
		if out, err = db.StartGroupTask(t.ID, start, stage, taskboardActor(r), t.AssigneeID); err != nil {
			writeTaskboardError(w, err)
			return
		}
	}
	// Held by hand, a task waiting for In progress leaves the line: its
	// holder means it to wait, not to start when a slot frees.
	if !start && out.QueuedFor != "" {
		if err := db.ClearGroupTaskQueue(out.ID); err != nil {
			core.WriteError(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		if again, err := db.GetGroupTask(out.ID); err == nil {
			out = again
		}
	}
	out, note := finishTaskboardLimit(r, g, hit, out)
	verb := "started "
	if !start {
		verb = "held "
	}
	need.Audit.Detail(r, verb+t.ID)
	// Started by someone else: the assignee gets its brief, as on an assign.
	if start && !t.Started() && out.Started() && t.AssigneeID != db.OperatorAssignee {
		by := taskboardCallerName(r)
		n := newTaskboardNotice(r, g, out, boardopts.EventStarted)
		if conv := core.ActiveGroupMember(g, t.AssigneeID); conv != "" {
			n.mail(boardopts.RecipientAssignee, t.AssigneeID, conv,
				taskboardSubject(g, out, "started for you by "+by), taskboardLinked(g, out, taskboardBrief(g, out, by)))
		}
		what := "started by " + by
		if self, _ := need.Who.AgentID(r); self != t.AssigneeID {
			what = fmt.Sprintf("started for %s by %s", taskboardAgentLabel(t.AssigneeID), by)
		}
		n.others(what, "", boardopts.RecipientAssignee)
	}
	writeTaskboardTaskLimit(w, r, http.StatusOK, g, out, note, need.Runs.OnStart(r, g, out))
}

// taskboardHeldNote is the light mail an agent gets for a task assigned to
// it without being started: an idea to triage, or one queued for it.
func taskboardHeldNote(g *db.AgentGroup, t *db.GroupTask, by string) (subject, text string) {
	what, next, where := "queued for you", "Start it when you get to it", "in your lane"
	switch t.Stage {
	case db.GroupTaskStageIdea:
		what, next = "an idea for you to triage", "Start it, drop it, or give it back"
	case db.GroupTaskStageBacklog:
		what, next, where = "parked for you", "Nothing to do now; when it is time", "in the backlog"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s put task %s %q in %s %s, %s. It is not started.\n", by, t.ID, t.Title, g.Name, where, what)
	fmt.Fprintf(&b, "\n%s:\n", next)
	fmt.Fprintf(&b, "Show it:     tclaude agent taskboard show %s\n", t.ID)
	fmt.Fprintf(&b, "Start it:    tclaude agent taskboard start %s\n", t.ID)
	fmt.Fprintf(&b, "Give back:   tclaude agent taskboard release %s\n", t.ID)
	return taskboardSubject(g, t, what+", from "+by), taskboardLinked(g, t, b.String())
}
