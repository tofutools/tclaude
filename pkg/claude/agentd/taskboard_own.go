package agentd

import (
	"context"
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// taskboard.own (tcl-h4zc3i, docs/taskboard.md): an agent tracks its own work
// on the board of a group it is an active member of, without the broad
// taskboard.write. It is member-implied, scoped by group, and never reaches a
// board of a group the agent is not an active member of, whatever a grant's
// scope says. Under it an agent:
//
//   - creates tasks, each assigned to itself as it is created (in progress,
//     blocked or done); an unassigned task (an idea, or in next) needs write;
//   - edits, promotes/demotes, blocks, unblocks, reopens, closes and reports
//     on the tasks assigned to it;
//   - attaches files to and detaches them from the tasks assigned to it;
//   - takes any open, unassigned task (an idea is promoted on the way) and
//     releases its own; an assigned task is taskboard.assign's.
//
// It is narrowed by the writer lock, as write is, except a report; an explicit
// taskboard.own grant scoped to the group passes the lock, as an explicit
// write or assign grant does. self.taskboard, the slug it replaces, stays a
// deprecated alias: an explicit deny of it still denies own.

const PermTaskboardOwn = "taskboard.own"

// taskboardSlugDenied reports whether an explicit deny of slug is in force for
// conv on g's board.
func taskboardSlugDenied(r *http.Request, conv, slug string, g *db.AgentGroup) bool {
	return resolvePermissionVerdictForRequest(r, conv, slug).denies(conv, groupResourceContext(g.Name))
}

// agentOwnsTaskboard reports, silently, whether the agent behind conv holds
// taskboard.own on g: it is an active member of g, neither taskboard.own nor
// its alias self.taskboard is denied, and the slug resolves.
func agentOwnsTaskboard(r *http.Request, conv string, g *db.AgentGroup) bool {
	if conv == "" || g == nil {
		return false
	}
	if id, err := db.AgentIDForConv(conv); err != nil || id == "" || core.ActiveGroupMember(g, id) == "" {
		return false
	}
	if taskboardSlugDenied(r, conv, PermSelfTaskboard, g) {
		return false
	}
	allowed, _, err := permissionAllowsAction(r, conv, PermTaskboardOwn, groupResourceContext(g.Name))
	return err == nil && allowed
}

// agentWritesTaskboard reports, silently and without recording an audit
// source, whether the agent behind conv holds taskboard.write on g.
func agentWritesTaskboard(r *http.Request, conv string, g *db.AgentGroup) bool {
	if conv == "" || g == nil {
		return false
	}
	allowed, _, err := permissionAllowsAction(r, conv, PermTaskboardWrite, groupResourceContext(g.Name))
	return err == nil && allowed
}

// taskboardOwnOnly reports whether the calling agent acts on g under
// taskboard.own alone: it owns its board but does not write it.
func taskboardOwnOnly(r *http.Request, g *db.AgentGroup) bool {
	conv := confirmedAgentConv(r)
	return conv != "" && !agentWritesTaskboard(r, conv, g) && agentOwnsTaskboard(r, conv, g)
}

// requireTaskboardOwn gates a self-tracking action on g's board by the
// calling agent: taskboard.own, on a group it is an active member of, and,
// when lockApplies, a pass of the writer lock. A refusal writes the 403.
func requireTaskboardOwn(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, lockApplies bool) bool {
	clearAuthorizedPermission(r)
	conv := confirmedAgentConv(r)
	if conv != "" {
		if id, err := db.AgentIDForConv(conv); err != nil || id == "" || core.ActiveGroupMember(g, id) == "" {
			writeError(w, http.StatusForbidden, "permission",
				PermTaskboardOwn+" covers only the board of a group you are an active member of; "+g.Name+" is not one")
			return false
		}
		if taskboardSlugDenied(r, conv, PermSelfTaskboard, g) {
			writeError(w, http.StatusForbidden, "permission",
				PermSelfTaskboard+" (the deprecated alias of "+PermTaskboardOwn+") is denied to you")
			return false
		}
	}
	if _, ok := requireGroupPermission(w, r, PermTaskboardOwn, g); !ok {
		return false
	}
	return !lockApplies || requireTaskboardUnlocked(w, r, g)
}

// requireTaskboardTaskChange gates a change of task t on g's board: its
// assignee (or the agent that asked the operator, on an operator task)
// changes it under taskboard.own, anyone else needs
// taskboard.write. Both are narrowed by the writer lock.
func requireTaskboardTaskChange(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, t *db.GroupTask) bool {
	if self, conv := callerAgentID(r); self != "" && (t.AssigneeID == self || taskboardAskedByCaller(r, t)) &&
		!agentWritesTaskboard(r, conv, g) && agentOwnsTaskboard(r, conv, g) {
		return requireTaskboardOwn(w, r, g, true)
	}
	return requireTaskboard(w, r, g, true)
}

// taskboardMemberWrites reports whether the member (or owner) behind conv may
// change g's board as a writer: it holds taskboard.write and passes the
// writer lock. It is evaluated for that member alone, so none of the
// caller's own grants (a sudo, say) count for it.
func taskboardMemberWrites(r *http.Request, g *db.AgentGroup, conv string) bool {
	alone := r.WithContext(context.Background())
	if !agentWritesTaskboard(alone, conv, g) {
		return false
	}
	ok, err := taskboardLockPasses(alone, g, conv)
	return err == nil && ok
}

// requireTaskboardMove gates a reorder of t: taskboard.write, or, for the
// task's own assignee under taskboard.own, a place before or after another
// live task it also holds (handleTaskboardMove). Both are narrowed by the
// writer lock. A refusal writes the error.
func requireTaskboardMove(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, t *db.GroupTask, pos db.GroupTaskPosition) bool {
	self, conv := callerAgentID(r)
	if self == "" || t.AssigneeID != self || agentWritesTaskboard(r, conv, g) || !agentOwnsTaskboard(r, conv, g) {
		return requireTaskboard(w, r, g, true)
	}
	anchorID := pos.Before
	if anchorID == "" {
		anchorID = pos.After
	}
	ownRule := PermTaskboardOwn + " orders only your own tasks among themselves: move it --before or --after another task you hold; anything else needs " + PermTaskboardWrite
	if anchorID == "" {
		writeError(w, http.StatusForbidden, "permission", ownRule)
		return false
	}
	anchor, err := db.GetGroupTask(anchorID)
	if err != nil || anchor.GroupID != g.ID || anchor.AssigneeID != self {
		writeError(w, http.StatusForbidden, "permission", ownRule)
		return false
	}
	return requireTaskboardOwn(w, r, g, true)
}
