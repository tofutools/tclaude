package agentd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// TestRequireScopedLinkAuthority_HumanPasses: the human (no claude
// ancestor in the process tree) bypasses every permission check.
func TestRequireScopedLinkAuthority_HumanPasses(t *testing.T) {
	setupTestDB(t)
	a, _ := db.CreateAgentGroup("a", "")
	b, _ := db.CreateAgentGroup("b", "")
	id, _ := db.InsertAgentGroupLink(a, b, db.LinkModeMembersToMembers, "", true)
	link, _ := db.GetAgentGroupLinkByID(id)
	groupA, _ := db.GetAgentGroupByID(a)

	w := httptest.NewRecorder()
	r := requestWithPeer(&peer{PID: 999, HumanTokenValid: true})
	_, ok := requireScopedLinkAuthority(w, r, groupA, link, PermGroupsLinkRemove)
	require.True(t, ok, "human should pass; body=%s", w.Body.String())
}

// TestRequireScopedLinkAuthority_OwnerOfFromBypasses: an owner of the
// link's FROM side passes without holding the slug.
func TestRequireScopedLinkAuthority_OwnerOfFromBypasses(t *testing.T) {
	setupTestDB(t)
	a, _ := db.CreateAgentGroup("a", "")
	b, _ := db.CreateAgentGroup("b", "")
	id, _ := db.InsertAgentGroupLink(a, b, db.LinkModeMembersToMembers, "", true)
	link, _ := db.GetAgentGroupLinkByID(id)
	groupA, _ := db.GetAgentGroupByID(a)
	require.NoError(t, db.AddAgentGroupOwner(a, "manager", "<test>"))

	w := httptest.NewRecorder()
	r := requestWithPeer(&peer{PID: 999, HasClaudeAncestor: true, ConvID: "manager"})
	caller, ok := requireScopedLinkAuthority(w, r, groupA, link, PermGroupsLinkRemove)
	require.True(t, ok, "owner of FROM should bypass slug; body=%s", w.Body.String())
	assert.Equal(t, "manager", caller, "caller")
}

// TestRequireScopedLinkAuthority_OwnerOfToDoesNotBypass: an owner of
// the link's TO side does NOT get the slug bypass. Owners can't
// unilaterally cut their inbound channels. Regression for the
// CodeRabbit critical comment on PR #51.
func TestRequireScopedLinkAuthority_OwnerOfToDoesNotBypass(t *testing.T) {
	setupTestDB(t)
	a, _ := db.CreateAgentGroup("a", "")
	b, _ := db.CreateAgentGroup("b", "")
	id, _ := db.InsertAgentGroupLink(a, b, db.LinkModeMembersToMembers, "", true)
	link, _ := db.GetAgentGroupLinkByID(id)
	groupB, _ := db.GetAgentGroupByID(b)
	require.NoError(t, db.AddAgentGroupOwner(b, "manager", "<test>"))

	w := httptest.NewRecorder()
	r := requestWithPeer(&peer{PID: 999, HasClaudeAncestor: true, ConvID: "manager"})
	_, ok := requireScopedLinkAuthority(w, r, groupB, link, PermGroupsLinkRemove)
	assert.False(t, ok, "owner of TO should NOT bypass; expected 403 forcing the slug")
}

// TestRequireScopedLinkAuthority_GrantedSlugAllowsRegardlessOfSide: an
// agent holding the slug passes even when scoped under the TO side.
func TestRequireScopedLinkAuthority_GrantedSlugAllowsRegardlessOfSide(t *testing.T) {
	setupTestDB(t)
	a, _ := db.CreateAgentGroup("a", "")
	b, _ := db.CreateAgentGroup("b", "")
	id, _ := db.InsertAgentGroupLink(a, b, db.LinkModeMembersToMembers, "", true)
	link, _ := db.GetAgentGroupLinkByID(id)
	groupB, _ := db.GetAgentGroupByID(b)
	require.NoError(t, db.GrantAgentPermission("manager", PermGroupsLinkRemove, "<test>"))

	w := httptest.NewRecorder()
	r := requestWithPeer(&peer{PID: 999, HasClaudeAncestor: true, ConvID: "manager"})
	caller, ok := requireScopedLinkAuthority(w, r, groupB, link, PermGroupsLinkRemove)
	require.True(t, ok, "slug holder should pass even on TO side; body=%s", w.Body.String())
	assert.Equal(t, "manager", caller, "caller")
}

// Owning the FROM group is not enough to create a link. The refusal says how to get one, and
// the grant for the group is the way to have an owner do it alone.
func TestRequireGroupLinkAuthority_OwnerNeedsTheGrant(t *testing.T) {
	setupTestDB(t)
	a, _ := db.CreateAgentGroup("a", "")
	groupA, _ := db.GetAgentGroupByID(a)
	require.NoError(t, db.AddAgentGroupOwner(a, "manager", "<test>"))

	w := httptest.NewRecorder()
	r := requestWithPeer(&peer{PID: 999, HasClaudeAncestor: true, ConvID: "manager"})
	_, ok := requireGroupLinkAuthority(w, r, groupA, PermGroupsLinkAdd)
	require.False(t, ok)
	assert.Equal(t, http.StatusForbidden, w.Code)
	var refusal struct{ Error string }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &refusal))
	for _, say := range []string{"owning a group does not give it", askHumanHint, "permissions grant", "--scope group="} {
		assert.Contains(t, refusal.Error, say)
	}
	_, ok = requireGroupLinkAuthority(httptest.NewRecorder(), r, groupA, PermGroupsLinkRemove)
	assert.True(t, ok, "and it may cut the group's links")

	require.NoError(t, db.SetAgentPermissionOverrideWithScope("manager", PermGroupsLinkAdd, db.PermEffectGrant, `{"group":["a"]}`, "<test>"))
	w = httptest.NewRecorder()
	caller, ok := requireGroupLinkAuthority(w, r, groupA, PermGroupsLinkAdd)
	require.True(t, ok, "body=%s", w.Body.String())
	assert.Equal(t, "manager", caller, "caller")
}

// TestRequireGroupLinkAuthority_DenyBeatsOwnerBypass: an explicit
// per-agent deny on groups.link.remove is authoritative and suppresses the
// owner-of-FROM bypass, matching every other owner-implied slug
// (TCL-1018).
func TestRequireGroupLinkAuthority_DenyBeatsOwnerBypass(t *testing.T) {
	setupTestDB(t)
	a, _ := db.CreateAgentGroup("a", "")
	groupA, _ := db.GetAgentGroupByID(a)
	require.NoError(t, db.AddAgentGroupOwner(a, "manager", "<test>"))
	require.NoError(t, db.SetAgentPermissionOverride("manager", PermGroupsLinkRemove, db.PermEffectDeny, "<test>"))

	w := httptest.NewRecorder()
	r := requestWithPeer(&peer{PID: 999, HasClaudeAncestor: true, ConvID: "manager"})
	_, ok := requireGroupLinkAuthority(w, r, groupA, PermGroupsLinkRemove)
	require.False(t, ok, "denied owner should be refused")
	assert.Equal(t, http.StatusForbidden, w.Code, "status")
	assert.Contains(t, w.Body.String(), PermGroupsLinkRemove, "403 should name the slug")
}

// TestRequireScopedLinkAuthority_DenyBeatsOwnerBypass: same for the
// PATCH/DELETE path — owning the FROM side no longer overrides a deny
// on groups.link.remove (TCL-1018).
func TestRequireScopedLinkAuthority_DenyBeatsOwnerBypass(t *testing.T) {
	setupTestDB(t)
	a, _ := db.CreateAgentGroup("a", "")
	b, _ := db.CreateAgentGroup("b", "")
	id, _ := db.InsertAgentGroupLink(a, b, db.LinkModeMembersToMembers, "", true)
	link, _ := db.GetAgentGroupLinkByID(id)
	groupA, _ := db.GetAgentGroupByID(a)
	require.NoError(t, db.AddAgentGroupOwner(a, "manager", "<test>"))
	require.NoError(t, db.SetAgentPermissionOverride("manager", PermGroupsLinkRemove, db.PermEffectDeny, "<test>"))

	w := httptest.NewRecorder()
	r := requestWithPeer(&peer{PID: 999, HasClaudeAncestor: true, ConvID: "manager"})
	_, ok := requireScopedLinkAuthority(w, r, groupA, link, PermGroupsLinkRemove)
	require.False(t, ok, "denied owner should be refused link-rm on the FROM side")
	assert.Equal(t, http.StatusForbidden, w.Code, "status")
	assert.Contains(t, w.Body.String(), PermGroupsLinkRemove, "403 should name the slug")
}

// addLinkAs posts a link-add body to handleGroupLinksAdd as the given peer.
func addLinkAs(t *testing.T, p *peer, from *db.AgentGroup, body string) map[string]any {
	t.Helper()
	r := requestWithPeer(p)
	r.Body = io.NopCloser(strings.NewReader(body))
	w := httptest.NewRecorder()
	handleGroupLinksAdd(w, r, from)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

// An agent that holds the slug for FROM alone gets the forward edge but not
// TO → FROM, and is told why. Two-way is the clients' default.
func TestHandleGroupLinksAdd_ReverseNeedsAuthorityOnTo(t *testing.T) {
	setupTestDB(t)
	a, _ := db.CreateAgentGroup("a", "")
	b, _ := db.CreateAgentGroup("b", "")
	groupA, _ := db.GetAgentGroupByID(a)
	may := func(scope string) {
		require.NoError(t, db.SetAgentPermissionOverrideWithScope("manager", PermGroupsLinkAdd, db.PermEffectGrant, scope, "<test>"))
	}
	may(`{"group":["a"]}`)
	require.NoError(t, db.AddAgentGroupOwner(b, "manager", "<test>"), "owning TO does not help")

	out := addLinkAs(t, &peer{PID: 999, HasClaudeAncestor: true, ConvID: "manager"}, groupA, `{"to":"b","bidir":true}`)
	require.NotContains(t, out, "reverse_id")
	require.Contains(t, out["reverse_error"], PermGroupsLinkAdd)
	back, err := db.ListAgentGroupLinks(b, db.LinkOut)
	require.NoError(t, err)
	require.Empty(t, back, "no b → a edge")

	// Holding it for both sides, or being the operator, creates both.
	_, _ = db.CreateAgentGroup("c", "")
	may(`{"group":["a","c"]}`)
	out = addLinkAs(t, &peer{PID: 999, HasClaudeAncestor: true, ConvID: "manager"}, groupA, `{"to":"c","bidir":true}`)
	require.Contains(t, out, "reverse_id", out)
	out = addLinkAs(t, &peer{PID: 999, HumanTokenValid: true}, groupA, `{"to":"b","mode":"owners->members","bidir":true}`)
	require.Contains(t, out, "reverse_id", out)
}

// Only the operator's answer in the popup counts as their approval, not that the gate let the
// request through.
func TestOperatorApprovedLink(t *testing.T) {
	setupTestDB(t)
	a, _ := db.CreateAgentGroup("a", "")
	groupA, _ := db.GetAgentGroupByID(a)
	require.NoError(t, db.GrantAgentPermission("manager", PermGroupsLinkAdd, "<test>"))
	r := requestWithPeer(&peer{PID: 999, HasClaudeAncestor: true, ConvID: "manager"})
	_, ok := requireGroupLinkAuthority(httptest.NewRecorder(), r, groupA, PermGroupsLinkAdd)
	require.True(t, ok)
	assert.False(t, operatorApprovedLink(r))
	markHumanApprovalContinuation(r, PermGroupsLinkAdd, "manager")
	assert.True(t, operatorApprovedLink(r))
}
