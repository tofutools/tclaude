package agentd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// An agent deletes its own pages, open or closed, as the dashboard's 🗑 does:
// closing keeps a group page in the group's Resources, deleting removes it.

type closedPageOut struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Group        string `json:"group"`
	State        string `json:"state"`
	ClosedReason string `json:"closed_reason"`
	AgentsLocked bool   `json:"agents_locked"`
}

func (e *pageEnv) lsAll(t *testing.T, a pageAgent) (live []pageOut, closed []closedPageOut) {
	t.Helper()
	rec := e.call(t, a, http.MethodGet, "/v1/pages?all=1", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Pages  []pageOut       `json:"pages"`
		Closed []closedPageOut `json:"closed"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotNil(t, out.Closed, "?all=1 always lists closed pages")
	return out.Pages, out.Closed
}

func (e *pageEnv) rm(t *testing.T, a pageAgent, name, query string) *httptest.ResponseRecorder {
	t.Helper()
	return e.call(t, a, http.MethodPost, "/v1/pages/"+name+"/delete"+query, map[string]any{})
}

func pageIDs(pages []groupContextPage) []string {
	ids := []string{}
	for _, p := range pages {
		ids = append(ids, p.ID)
	}
	return ids
}

func TestPageRmOpenAndClosedPages(t *testing.T) {
	e := newPageEnv(t)
	pageShareDefaults(t, agentd.PermSelfPage)
	a := e.agent(t, "rm-owner", true)
	e.f.HaveGroup("crew")
	e.f.HaveMember("crew", a.conv)
	target := ":" + strconv.Itoa(devServer(t, "rm"))

	open, rec := e.show(t, a, target, "open-one", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	byAgent, rec := e.show(t, a, target, "by-agent", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	byOperator, rec := e.show(t, a, target, "by-operator", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, http.StatusNoContent, e.call(t, a, http.MethodDelete, "/v1/pages/by-agent", nil).Code)
	require.Equal(t, http.StatusOK, e.dash(t, http.MethodDelete, "/api/pages/"+byOperator.ID).Code)

	// ls hides closed pages; ls --all lists them with their state.
	assert.Len(t, e.ls(t, a), 1)
	live, closed := e.lsAll(t, a)
	require.Len(t, live, 1)
	assert.Equal(t, open.ID, live[0].ID)
	assert.Equal(t, []closedPageOut{
		{ID: byAgent.ID, Name: "by-agent", Group: "crew", State: "closed", ClosedReason: "closed by its agent"},
		{ID: byOperator.ID, Name: "by-operator", Group: "crew", State: "closed", ClosedReason: "closed by the operator"},
	}, closed)
	assert.ElementsMatch(t, []string{open.ID, byAgent.ID, byOperator.ID}, pageIDs(e.groupPages(t, "crew")), "closing keeps them in the group")

	// rm on an open page closes it and removes it.
	rec = e.rm(t, a, "open-one", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"deleted":true,"id":"`+open.ID+`","name":"open-one","group":"crew","was_open":true}`, rec.Body.String())
	assert.Empty(t, e.snapshotPages(t), "no stage serves it")

	// rm on a page the operator closed: still the shower's to delete.
	rec = e.rm(t, a, "by-operator", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.ElementsMatch(t, []string{byAgent.ID}, pageIDs(e.groupPages(t, "crew")))
	assert.Equal(t, http.StatusNotFound, e.rm(t, a, "by-operator", "").Code)

	// close --rm is close-then-delete on the same route: the CLI posts it.
	rec = e.rm(t, a, "by-agent", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, e.groupPages(t, "crew"))
	_, closed = e.lsAll(t, a)
	assert.Empty(t, closed)

	// Without self.page there is no page rm.
	noGrant := e.agent(t, "rm-nogrant", false)
	pageShareDefaults(t)
	assert.Equal(t, http.StatusForbidden, e.rm(t, noGrant, "anything", "").Code)
}

// --closed deletes every closed page; the CLI lists them with ls --all and
// deletes each by name and group. Same-named closed pages in two groups are
// told apart by ?group=.
func TestPageRmClosedAcrossGroups(t *testing.T) {
	e := newPageEnv(t)
	pageShareDefaults(t, agentd.PermSelfPage)
	a := e.agent(t, "rm-groups", true)
	e.f.HaveGroup("crew")
	e.f.HaveGroup("side")
	e.f.HaveMember("crew", a.conv)
	e.f.HaveMember("side", a.conv)
	target := ":" + strconv.Itoa(devServer(t, "two"))
	show := func(group string) {
		rec := e.call(t, a, http.MethodPost, "/v1/pages", map[string]any{"target": target, "name": "demo", "group": group})
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		require.Equal(t, http.StatusNoContent, e.call(t, a, http.MethodDelete, "/v1/pages/demo", nil).Code)
	}
	show("crew")
	show("side")

	rec := e.rm(t, a, "demo", "")
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "--group")

	_, closed := e.lsAll(t, a)
	require.Len(t, closed, 2)
	for _, c := range closed {
		rec := e.rm(t, a, c.Name, "?group="+c.Group)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	_, closed = e.lsAll(t, a)
	assert.Empty(t, closed)
	assert.Empty(t, e.groupPages(t, "crew"))
	assert.Empty(t, e.groupPages(t, "side"))
}

// A lock refuses page rm (open or closed) and resources rm, unless the agent
// holds groups.resources.lock.
func TestPageRmHonoursTheLock(t *testing.T) {
	e := newPageEnv(t)
	pageShareDefaults(t, agentd.PermSelfPage)
	a := e.agent(t, "rm-locked", true)
	e.f.HaveGroup("crew")
	e.f.HaveMember("crew", a.conv)
	target := ":" + strconv.Itoa(devServer(t, "lock"))
	open, rec := e.show(t, a, target, "open-locked", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	shut, rec := e.show(t, a, target, "closed-locked", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, http.StatusNoContent, e.call(t, a, http.MethodDelete, "/v1/pages/closed-locked", nil).Code)
	for _, id := range []string{open.ID, shut.ID} {
		rec := e.dashJSON(t, http.MethodPost, "/api/resource-locks", map[string]any{"kind": "page", "id": id, "locked": true})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}

	for _, name := range []string{"open-locked", "closed-locked"} {
		rec := e.rm(t, a, name, "")
		assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "resource_locked")
	}
	rec = e.call(t, a, http.MethodDelete, "/v1/groups/crew/resources/"+shut.ID, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "resource_locked")
	assert.Len(t, e.groupPages(t, "crew"), 2, "nothing was deleted")

	require.NoError(t, db.GrantAgentPermission(a.conv, agentd.PermGroupsResourcesLock, "test"))
	require.Equal(t, http.StatusOK, e.rm(t, a, "open-locked", "").Code)
	rec = e.call(t, a, http.MethodDelete, "/v1/groups/crew/resources/"+shut.ID, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, e.groupPages(t, "crew"))
}

// page rm acts only on the caller's own pages; another member deletes a
// shared page through resources rm, under groups.resources.write (plus
// groups.pages.manage while it is open), and its shower is told. An outsider
// without the grant cannot.
func TestResourcesRmPagesAndDrawingBoards(t *testing.T) {
	e := newPageEnv(t)
	pageShareDefaults(t, agentd.PermSelfPage)
	shower := e.agent(t, "rs-shower", true)
	member := e.agent(t, "rs-member", true)
	outsider := e.agent(t, "rs-outsider", true)
	e.f.HaveGroup("crew")
	e.f.HaveMember("crew", shower.conv)
	e.f.HaveMember("crew", member.conv)
	p, rec := e.show(t, shower, ":"+strconv.Itoa(devServer(t, "shared")), "app", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// page rm never reaches another agent's page, by name or as owner/name.
	assert.Equal(t, http.StatusNotFound, e.rm(t, member, "app", "").Code)
	assert.Equal(t, http.StatusForbidden, e.rm(t, member, "app", "?owner="+shower.id).Code)
	assert.Len(t, e.groupPages(t, "crew"), 1)

	// An outsider has no groups.resources.write in crew.
	rec = e.call(t, outsider, http.MethodDelete, "/v1/groups/crew/resources/"+p.ID, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Len(t, e.groupPages(t, "crew"), 1)

	// Deleting closes an open page, and closing another member's live page
	// takes groups.pages.manage, as page close does; resources.write is not
	// enough.
	rec = e.call(t, member, http.MethodDelete, "/v1/groups/crew/resources/"+p.ID, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), agentd.PermGroupsPagesManage)
	assert.Len(t, e.snapshotPages(t), 1, "still open")

	// With it, a member deletes it; the shower is told.
	require.NoError(t, db.GrantAgentPermission(member.conv, agentd.PermGroupsPagesManage, "test"))
	rec = e.call(t, member, http.MethodDelete, "/v1/groups/crew/resources/"+p.ID, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"deleted":true,"kind":"page","id":"`+p.ID+`"}`, rec.Body.String())
	assert.Empty(t, e.groupPages(t, "crew"))
	assert.Empty(t, e.snapshotPages(t))
	rows, err := db.ListAgentMessagesForConv(shower.conv, 10)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	assert.Equal(t, "[page app] deleted", rows[0].Subject)
	assert.Contains(t, rows[0].Body, member.id)

	// A drawing board of the group goes the same way, as the dashboard's 🗑.
	require.Equal(t, http.StatusCreated, e.dashJSON(t, http.MethodPost, "/api/drawing-boards", map[string]any{"id": "sketch", "title": "Sketch"}).Code)
	require.Equal(t, http.StatusOK, e.dashJSON(t, http.MethodPost, "/api/drawing-boards/sketch/group", map[string]any{"group": "crew"}).Code)
	assert.Equal(t, http.StatusForbidden, e.call(t, outsider, http.MethodDelete, "/v1/groups/crew/resources/sketch", nil).Code)
	rec = e.call(t, member, http.MethodDelete, "/v1/groups/crew/resources/sketch", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusNotFound, e.dashJSON(t, http.MethodGet, "/api/drawing-boards/sketch", nil).Code)

	// A closed page of another member needs only resources.write.
	other := e.agent(t, "rs-other", true)
	e.f.HaveMember("crew", other.conv)
	q, rec := e.show(t, shower, ":"+strconv.Itoa(devServer(t, "closed")), "old", "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, http.StatusNoContent, e.call(t, shower, http.MethodDelete, "/v1/pages/old", nil).Code)
	rec = e.call(t, other, http.MethodDelete, "/v1/groups/crew/resources/"+q.ID, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Something that is not the group's is not found there.
	assert.Equal(t, http.StatusNotFound, e.call(t, member, http.MethodDelete, "/v1/groups/crew/resources/nope", nil).Code)
}
