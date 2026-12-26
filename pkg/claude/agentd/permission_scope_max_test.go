package agentd

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A number in a scope is one whole number from 1, only on a slug that counts something.
func TestPermissionScopeMax_Shape(t *testing.T) {
	canonical, err := canonicalPermissionScopeForSlug(PermChatChannelsCreate, `{"max":["3"],"group":["dev"]}`)
	require.NoError(t, err)
	assert.Equal(t, `{"group":["dev"],"max":["3"]}`, canonical)
	for _, bad := range []string{`["0"]`, `["-1"]`, `["03"]`, `["+3"]`, `["1.5"]`, `["many"]`, `["2","3"]`, `["99999999999999999999"]`, `["@all"]`, `[]`} {
		_, _, err := parsePermissionScope(json.RawMessage(`{"max":` + bad + `}`))
		assert.Error(t, err, bad)
	}
	_, err = canonicalPermissionScopeForSlug(PermChatPost, `{"max":["3"]}`)
	assert.Error(t, err, "nothing is counted there")
}

// A number covers what is within it, the highest of several counts, and an action that says
// nothing of a count is not covered.
func TestPermissionScopeMax_Covers(t *testing.T) {
	holds := func(count int, scopes ...string) bool {
		return evalPermissionScope(permVerdict{Resolution: permAllow, ScopeJSON: scopes}, "", ActionContext{Group: "dev", Count: count}).Satisfied
	}
	assert.True(t, holds(3, `{"max":["3"]}`))
	assert.False(t, holds(4, `{"max":["3"]}`))
	assert.False(t, holds(0, `{"max":["3"]}`))
	assert.True(t, holds(10, `{"max":["3"]}`, `{"max":["10"]}`), "as numbers, not as words")
	assert.False(t, holds(4, `{"max":["3"]}`, `{"group":["other"],"max":["9"]}`), "the other is for another group")
	assert.True(t, holds(99, `{"max":["3"]}`, ""), "one without a number sets no limit")

	// Nobody hands on more than they have.
	scope := func(raw string) PermissionScope { return permissionScopeFromJSON(raw) }
	for _, covers := range []func(PermissionScope, PermissionScope) bool{permissionScopeCovers, permissionScopeCoversForDescendantConferee} {
		assert.True(t, covers(scope(`{"max":["3"]}`), scope(`{"max":["3"]}`)))
		assert.True(t, covers(scope(`{"max":["10"]}`), scope(`{"max":["9"]}`)))
		assert.False(t, covers(scope(`{"max":["3"]}`), scope(`{"max":["4"]}`)))
		assert.False(t, covers(scope(`{"max":["3"]}`), nil), "without a number only from one without")
		assert.False(t, covers(scope(`{"max":["3"]}`), scope(`{"group":["dev"]}`)))
		assert.True(t, covers(nil, scope(`{"max":["4"]}`)))
	}
}

// A stored scope with a name that this tclaude does not know is no grant at all, which is
// also what one from before max reads in a grant with it.
func TestPermissionScopeUnknownDimensionIsNoGrant(t *testing.T) {
	v := permVerdict{Resolution: permAllow, ScopeJSON: []string{`{"newer":["3"]}`}}
	assert.False(t, evalPermissionScope(v, "", ActionContext{Group: "dev", Count: 1}).Satisfied)
}
