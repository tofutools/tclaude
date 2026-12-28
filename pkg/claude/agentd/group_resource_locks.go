package agentd

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/process/store"
)

// The lock on a group resource (tcl-dwzsq0).
//
// A process template, a collab drawing board or a live page can be locked against
// agent changes. While locked, an agent's change is refused with
// resource_locked (403) whatever else it holds (a slug, a sudo grant, group
// ownership, a template), unless it holds groups.resources.lock in every group
// the resource belongs to (an unscoped grant for a resource in no group).
// Reads stay open.
//
// The operator sets or clears a lock through the dashboard API below (POST
// /api/resource-locks). An agent does it through POST /v1/resource-locks
// under the same groups.resources.lock, which is never default-granted and
// never conferred by ownership or membership: the operator grants it. A
// trusted peer's operator reaches the dashboard route through the peer view,
// only under its groups.resources.lock peer grants (peer_resource_locks.go).
// Process and drawing board locks are stored (group_resource_locks); a page's lock
// lives with the page (livePage.agentsLocked), and ends when it is closed.
//
// What a lock refuses an agent:
//   - process: saving or deleting the template, changing its library listing,
//     unpinning it from a group, and importing over it (a .pwf or a config
//     bundle). Pinning it to another group is allowed: that changes the group,
//     not the template.
//   - drawing board: every patch (the agent PATCH route); the operator's dashboard
//     patch stays open.
//   - page: patches, eval, close and re-show, by its shower or a member.
//   - wheel: every change to the wheel or its entries, its owner agent's
//     included. Draws stay open: drawing is reading.

// Resource kinds as the API names them.
const (
	resourceKindDrawingBoard = db.GroupResourceDrawingBoard
	resourceKindWheel        = db.GroupResourceWheel
	resourceKindPage         = "page"
)

func writeResourceLocked(w http.ResponseWriter, what string) {
	writeError(w, http.StatusForbidden, "resource_locked",
		what+" is locked: you can still read it, but it cannot be changed until it is unlocked "+
			"(the operator unlocks it in the dashboard, or an agent holding "+PermGroupsResourcesLock+" for it)")
}

// resourceLockedError is a planned change refused by a lock, for a caller
// that answers with writeResourceLocked later.
type resourceLockedError struct{ what string }

func (e *resourceLockedError) Error() string { return e.what + " is locked" }

// callerIsHuman reports whether the request comes from the operator (the
// dashboard, or a CLI call with no agent behind it).
func callerIsHuman(r *http.Request) bool {
	return classify(peerFromContext(r.Context())) == classHuman
}

// refuseLockedForAgent refuses an agent's change to a locked stored resource,
// and reports whether it did. The operator is never refused.
func refuseLockedForAgent(w http.ResponseWriter, r *http.Request, kind, id, what string) bool {
	if callerIsHuman(r) || !db.GroupResourceLocked(kind, id) || agentHoldsResourceLock(r, kind, id) {
		return false
	}
	writeResourceLocked(w, what)
	return true
}

// pageLockAllows is the page gate's lock check (pageForAs): on a locked page
// only reads pass, unless the caller holds the lock slug for the page. Every
// page caller is an agent.
func pageLockAllows(w http.ResponseWriter, r *http.Request, p *livePage, perm string) bool {
	if perm == PermGroupsPagesRead {
		return true
	}
	livePages.mu.Lock()
	locked, id := p.agentsLocked, p.id
	livePages.mu.Unlock()
	if locked && !agentHoldsResourceLock(r, resourceKindPage, id) {
		writeResourceLocked(w, "page "+p.owner+"/"+p.name)
		return false
	}
	return true
}

// lockedPagesFor is the locked pages a show of name by agentID would replace
// or adopt: its own live page by that name, the group page it adopts, and the
// saved page the show reopens or would shadow.
func lockedPagesFor(agentID, name string, adopt *db.AgentGroup, savedID string, savedLocked bool) []string {
	var ids []string
	livePages.mu.Lock()
	if p := livePages.byOwner[agentID][name]; p != nil && p.agentsLocked {
		ids = append(ids, p.id)
	}
	if adopt != nil {
		if gp := livePages.byOwner[groupPageOwner(adopt.ID)][name]; gp != nil && gp.agentsLocked {
			ids = append(ids, gp.id)
		}
	}
	livePages.mu.Unlock()
	if savedLocked && savedID != "" {
		ids = append(ids, savedID)
	}
	return ids
}

// pageLocksHeld reports which of the pages ids the caller holds
// groups.resources.lock for. It takes livePages.mu itself
// (resourceLockGroups), so it is never called with it held.
func pageLocksHeld(r *http.Request, ids ...string) map[string]bool {
	held := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !held[id] && agentHoldsResourceLock(r, resourceKindPage, id) {
			held[id] = true
		}
	}
	return held
}

// POST /api/resource-locks {kind, id, locked} — the operator locks or
// unlocks a resource. kind is process (a template id), drawing_board (a drawing
// board id), wheel (a wheel id) or page (a page's public id). A trusted peer's operator reaches the same
// change through the peer view, under its groups.resources.lock grant
// (peer_resource_locks.go).
func handleDashboardResourceLock(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	req, ok := decodeResourceLock(w, r)
	if !ok {
		return
	}
	applyResourceLock(w, r, req)
}

type resourceLockRequest struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Locked *bool  `json:"locked"`
}

// decodeResourceLock reads a lock toggle's body, answering a malformed one.
func decodeResourceLock(w http.ResponseWriter, r *http.Request) (resourceLockRequest, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	var req resourceLockRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || req.Locked == nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", `body must be {"kind": "process"|"drawing_board"|"wheel"|"page", "id": "...", "locked": true|false}`)
		return req, false
	}
	req.ID = strings.TrimSpace(req.ID)
	return req, true
}

// applyResourceLock sets or clears one resource's lock for a caller already
// authorized to.
func applyResourceLock(w http.ResponseWriter, r *http.Request, req resourceLockRequest) {
	id := req.ID
	switch req.Kind {
	case core.ResourceKindProcess:
		if err := store.ValidateTemplateID(id); err != nil {
			writeError(w, http.StatusBadRequest, "process_template_id", err.Error())
			return
		}
		if *req.Locked && !theProcesses.Saved.Exists(w, r, id) {
			return
		}
	case resourceKindDrawingBoard:
		if _, err := db.GetCollabDrawingBoard(id); *req.Locked && err != nil {
			writeDrawingBoardStoreError(w, err)
			return
		}
	case resourceKindWheel:
		if _, err := db.GetWheel(id); *req.Locked && err != nil {
			writeWheelStoreError(w, err)
			return
		}
	case resourceKindPage:
		pageSaveMu.Lock()
		defer pageSaveMu.Unlock()
		livePages.mu.Lock()
		p := livePages.byID[id]
		label := ""
		if p != nil {
			p.agentsLocked = *req.Locked
			label = p.owner + "/" + p.name
		}
		livePages.mu.Unlock()
		// A page saved with its group keeps the lock while closed, too.
		row, err := db.GetGroupPage(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		if p == nil && row == nil {
			writeError(w, http.StatusNotFound, "not_found", "no such page")
			return
		}
		if row != nil {
			if err := db.SetGroupPageLocked(id, *req.Locked); err != nil {
				writeError(w, http.StatusInternalServerError, "resource_lock", err.Error())
				return
			}
			if label == "" {
				label = row.Owner + "/" + row.Name
			}
		}
		setAuditTargetLabel(r, "page "+label)
		writeJSON(w, http.StatusOK, map[string]any{"kind": req.Kind, "id": id, "locked": *req.Locked})
		return
	default:
		writeError(w, http.StatusBadRequest, "invalid_arg", "kind must be process, drawing_board, wheel or page")
		return
	}
	if err := db.SetGroupResourceLocked(req.Kind, id, *req.Locked); err != nil {
		writeError(w, http.StatusInternalServerError, "resource_lock", err.Error())
		return
	}
	if req.Kind == resourceKindDrawingBoard {
		drawingBoardLive.publish(id, "")
	}
	setAuditTargetLabel(r, req.Kind+" "+id)
	writeJSON(w, http.StatusOK, map[string]any{"kind": req.Kind, "id": id, "locked": *req.Locked})
}
