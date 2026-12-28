package agentd

import (
	"log/slog"
	"sort"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// A group's collab resources beside its saved processes (tcl-dwzsq0): the
// drawing boards linked to it and the live pages shown into it, each with the
// operator's lock. They feed the dashboard's Resources section, so they are
// listed only to the operator (processContextVisible.human).

// groupResources lists every group's drawing boards and pages, by group id.
func groupResources() (map[int64][]core.ProcessGroupDrawingBoard, map[int64][]core.ProcessGroupPage) {
	drawingBoards := map[int64][]core.ProcessGroupDrawingBoard{}
	all, err := db.ListCollabDrawingBoards()
	if err != nil {
		slog.Warn("process context: drawing boards unavailable", "error", err)
	}
	editing := map[string]int{}
	if sessions, err := db.ListCollabDrawingBoardSessions(); err == nil {
		for _, s := range sessions {
			editing[s.DrawingBoardID]++
		}
	}
	locked, err := db.GroupResourceLocks(db.GroupResourceDrawingBoard)
	if err != nil {
		locked = map[string]bool{}
	}
	for _, b := range all {
		if b.GroupID == 0 {
			continue
		}
		drawingBoards[b.GroupID] = append(drawingBoards[b.GroupID], core.ProcessGroupDrawingBoard{
			ID: b.ID, Title: b.Title, Editing: editing[b.ID], AgentsLocked: locked[b.ID],
		})
	}
	pages := map[int64][]core.ProcessGroupPage{}
	for _, p := range livePages.list("") {
		livePages.mu.Lock()
		groupID := p.groupID
		v := core.ProcessGroupPage{ID: p.id, Name: p.name, Title: p.title, Owner: p.owner, Kind: p.kind, AgentsLocked: p.agentsLocked,
			State: db.GroupPageOpen}
		livePages.mu.Unlock()
		if !pageOwnerInGroup(v.Owner, groupID) {
			continue
		}
		if isGroupPageOwner(v.Owner) {
			// The operator created it and no member has taken it over.
			v.Owner, v.GroupOwned = "", true
		}
		pages[groupID] = append(pages[groupID], v)
	}
	for groupID, closed := range savedClosedPages() {
		pages[groupID] = append(pages[groupID], closed...)
	}
	for _, list := range pages {
		sort.Slice(list, func(i, j int) bool { return list[i].Owner+"/"+list[i].Name < list[j].Owner+"/"+list[j].Name })
	}
	return drawingBoards, pages
}
