package agentd

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Deleting pages and group resources from an agent.
//
// Closing a page does not delete it: a page shared in a group is saved with
// it and stays in the group's Resources, closed, until someone deletes it.
// The operator deletes with the dashboard's 🗑; an agent deletes its own
// pages with `page rm` (POST /v1/pages/{name}/delete, under self.page) and
// any page or drawing board of a group with `resources rm` (DELETE
// /v1/groups/{name}/resources/{id}, under groups.resources.write). Both reach
// the same deletion as the dashboard (deletePage, deleteDrawingBoard), and
// both honour the lock: a locked resource is deleted only by an agent holding
// groups.resources.lock for it.

// closedPageView is one of the caller's closed pages, for `page ls --all`.
type closedPageView struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Title        string `json:"title"`
	Group        string `json:"group,omitempty"`
	State        string `json:"state"`
	ClosedReason string `json:"closed_reason,omitempty"`
	ClosedAt     string `json:"closed_at,omitempty"`
	AgentsLocked bool   `json:"agents_locked,omitempty"`
}

// ownSavedPages are the saved page rows agentID showed that no stage serves
// now: closed, whatever their stored state says (savedClosedPages).
func ownSavedPages(agentID string) []*db.GroupPage {
	rows, err := db.ListGroupPages()
	if err != nil {
		slog.Warn("pages: saved pages unavailable", "error", err)
		return nil
	}
	livePages.mu.Lock()
	defer livePages.mu.Unlock()
	var out []*db.GroupPage
	for _, row := range rows {
		if row.Owner == agentID && livePages.byID[row.ID] == nil {
			out = append(out, row)
		}
	}
	return out
}

func closedPagesOf(agentID string) []closedPageView {
	out := []closedPageView{}
	for _, row := range ownSavedPages(agentID) {
		v := closedPageView{ID: row.ID, Name: row.Name, Title: row.Title, Group: pageGroupName(row.GroupID),
			State: db.GroupPageClosed, ClosedReason: row.ClosedReason, AgentsLocked: row.AgentsLocked}
		if !row.ClosedAt.IsZero() {
			v.ClosedAt = row.ClosedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b closedPageView) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Group, b.Group)
	})
	return out
}

// pageLockedFor reports whether a page (live or saved) is locked against
// the calling agent: locked, and the caller holds no groups.resources.lock
// for it. The operator is never refused.
func pageLockedFor(r *http.Request, id string, locked bool) bool {
	return locked && !callerIsHuman(r) && !agentHoldsResourceLock(r, resourceKindPage, id)
}

// POST /v1/pages/{name}/delete[?group=<group>] — delete one of the caller's
// own pages, open or closed: an open one closes first. A page the operator
// closed is still its shower's to delete. ?group= picks among closed pages
// of that name saved in several groups.
func handlePageDelete(w http.ResponseWriter, r *http.Request) {
	_, agentID, ok := pageCaller(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if !pageNamePattern.MatchString(name) {
		writeError(w, http.StatusBadRequest, "invalid_arg", "invalid page name")
		return
	}
	if owner := strings.TrimSpace(r.URL.Query().Get("owner")); owner != "" && owner != agentID {
		writeError(w, http.StatusForbidden, "not_owner", "page rm deletes only your own pages; a group member deletes another's with `tclaude agent resources rm <group> <id>`")
		return
	}
	group := strings.TrimSpace(r.URL.Query().Get("group"))

	type candidate struct {
		id, group string
		locked    bool
	}
	var found []candidate
	var liveGroup int64
	livePages.mu.Lock()
	if p := livePages.byOwner[agentID][name]; p != nil {
		found = append(found, candidate{id: p.id, locked: p.agentsLocked})
		liveGroup = p.groupID
	}
	livePages.mu.Unlock()
	if len(found) == 1 {
		// Read after the registry lock: pageGroupName reads the database.
		found[0].group = pageGroupName(liveGroup)
	}
	for _, row := range ownSavedPages(agentID) {
		// A page that closed since the live lookup is listed once.
		if row.Name == name && !slices.ContainsFunc(found, func(c candidate) bool { return c.id == row.ID }) {
			found = append(found, candidate{id: row.ID, group: pageGroupName(row.GroupID), locked: row.AgentsLocked})
		}
	}
	if group != "" {
		found = slices.DeleteFunc(found, func(c candidate) bool { return c.group != group })
	}
	switch {
	case len(found) == 0:
		where := ""
		if group != "" {
			where = " in group " + group
		}
		writeError(w, http.StatusNotFound, "not_found", "you have no page named "+name+where)
		return
	case len(found) > 1:
		var groups []string
		for _, c := range found {
			groups = append(groups, dashIfNone(c.group))
		}
		writeError(w, http.StatusConflict, "ambiguous", fmt.Sprintf("you have %d pages named %s (in groups %s); pick one with --group",
			len(found), name, strings.Join(groups, ", ")))
		return
	}
	c := found[0]
	if pageLockedFor(r, c.id, c.locked) {
		writeResourceLocked(w, "page "+agentID+"/"+name)
		return
	}
	_, wasLive, removed, err := deletePage(c.id, anyPageGroup)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if !wasLive && !removed {
		writeError(w, http.StatusNotFound, "not_found", "you have no page named "+name)
		return
	}
	setAuditTargetLabel(r, "page "+name)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": c.id, "name": name, "group": c.group, "was_open": wasLive})
}

func dashIfNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// DELETE /v1/groups/{name}/resources/{id} — delete a group's page or drawing
// board, as the dashboard's 🗑 does. It needs groups.resources.write in the
// group (membership confers it; drawing-boards.write also reaches a drawing
// board), and a locked resource needs groups.resources.lock as well. Another
// agent's OPEN page also needs groups.pages.manage, since deleting closes it.
// The page's shower is told when another member deletes it.
func handleAgentGroupResourceDelete(w http.ResponseWriter, r *http.Request) {
	g, err := db.GetAgentGroupByName(r.PathValue("name"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if g == nil || g.IsArchived() {
		writeError(w, http.StatusNotFound, "not_found", "no active group "+guideText(r.PathValue("name"), 80))
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	kind, owner, name, locked, live, ok := groupResourceToDelete(g, id)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "group "+g.Name+" has no page or drawing board "+guideText(id, 80)+
			" (process templates are unpinned or deleted with `tclaude agent process-templates`)")
		return
	}

	var conv string
	if kind == resourceKindDrawingBoard {
		if conv, ok = requireGroupResourceAccess(w, r, PermDrawingBoardsWrite, g.Name, resourceRef(kind, id), true); !ok {
			return
		}
	} else {
		clearAuthorizedPermission(r)
		conv = confirmedAgentConv(r)
		if conv == "" || !agentHoldsGroupResource(r, conv, g.Name, true) {
			if conv, ok = requireGroupPermission(w, r, PermGroupsResourcesWrite, g); !ok {
				return
			}
		}
	}
	callerID := ""
	if conv != "" {
		callerID, _ = db.AgentIDForConv(conv)
	}
	// Deleting a live page closes it, and closing another member's live page
	// takes groups.pages.manage (page close <owner>/<name>): resources.write
	// alone must not reach past that. A closed page is the group's to tidy.
	if kind == resourceKindPage && live && conv != "" && owner != callerID {
		if _, ok := requirePermission(w, r, PermGroupsPagesManage, ActionContext{Group: g.Name}); !ok {
			return
		}
	}

	if kind == resourceKindDrawingBoard {
		if refuseLockedForAgent(w, r, kind, id, "drawing board "+id) {
			return
		}
		if deleteDrawingBoard(w, r, id, drawingBoardDeleter{agentID: callerID, conv: conv, group: g.Name}) {
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "kind": kind, "id": id})
		}
		return
	}
	if pageLockedFor(r, id, locked) {
		writeResourceLocked(w, "page "+dashIfNone(owner)+"/"+name)
		return
	}
	_, wasLive, removed, err := deletePage(id, g.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if !wasLive && !removed {
		writeError(w, http.StatusNotFound, "not_found", "group "+g.Name+" has no page "+guideText(id, 80))
		return
	}
	setAuditTargetLabel(r, "page "+id)
	if owner != "" && owner != callerID {
		tellPageDeleted(owner, name, callerID, conv, g.Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "kind": kind, "id": id})
}

// groupResourceToDelete finds id among g's pages (live or saved) and drawing
// boards. owner is "" for a page the group itself owns; live says the page
// is open.
func groupResourceToDelete(g *db.AgentGroup, id string) (kind, owner, name string, locked, live, ok bool) {
	if id == "" {
		return "", "", "", false, false, false
	}
	livePages.mu.Lock()
	p := livePages.byID[id]
	inGroup := p != nil && p.groupID == g.ID
	if inGroup {
		owner, name, locked = p.owner, p.name, p.agentsLocked
	}
	livePages.mu.Unlock()
	if p != nil {
		if !inGroup {
			return "", "", "", false, false, false
		}
		if isGroupPageOwner(owner) {
			owner = ""
		}
		return resourceKindPage, owner, name, locked, true, true
	}
	if row, err := db.GetGroupPage(id); err == nil && row != nil {
		if row.GroupID != g.ID {
			return "", "", "", false, false, false
		}
		owner = row.Owner
		if isGroupPageOwner(owner) {
			owner = ""
		}
		return resourceKindPage, owner, row.Name, row.AgentsLocked, false, true
	}
	if b, err := db.GetCollabDrawingBoard(id); err == nil && b != nil && b.GroupID == g.ID {
		return resourceKindDrawingBoard, "", "", false, false, true
	}
	return "", "", "", false, false, false
}

// tellPageDeleted tells a page's shower that another member, or the
// operator at the CLI, deleted it. It quotes only the page name
// (charset-checked) and ids.
func tellPageDeleted(owner, name, byAgent, byConv, group string) {
	to := humanActionLiveConv(owner)
	if to == "" {
		return
	}
	body := fmt.Sprintf("The operator deleted your page %q.", name)
	if byAgent != "" {
		body = fmt.Sprintf("Agent %s, a member of group %s, deleted your page %q.", byAgent, group, name)
	}
	if _, _, err := queueRegularAgentMessage(&db.AgentMessage{
		FromConv: byConv, ToConv: to, Subject: "[page " + name + "] deleted", Body: body,
		ToRecipients: []string{to}, OperatorAuthored: byAgent == "",
	}); err != nil {
		slog.Warn("pages: tell the shower its page was deleted", "page", name, "err", err)
	}
}
