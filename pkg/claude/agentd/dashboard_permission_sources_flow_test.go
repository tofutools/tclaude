package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type editorSource struct {
	Source, Slug, Group, Effect string
	HoldsBack                   bool `json:"holds_back"`
	HeldBack                    bool `json:"held_back"`
}

type editorSources struct {
	Sources map[string][]editorSource `json:"sources"`
	Groups  []string                  `json:"groups"`
}

// The permission editor gets every source of a permission, and for a draft how it is after
// the save. Asking writes nothing.
func TestPermissionEditorSources_AnswersADraft(t *testing.T) {
	newHandOut(t)
	groupGives(t, "alpha", db.PermissionGrant{Slug: ruleSlug})
	require.NoError(t, db.SetAgentPermission(handWorker, ruleSlug, scopedGrant(db.GrantRuleUnset), "test"))
	dash := dashMessageMux(t)
	ask := func(draft map[string]any) []editorSource {
		t.Helper()
		body := map[string]any{"conv": handWorker}
		for key, value := range draft {
			body[key] = value
		}
		rec := testharness.Serve(dash, testharness.JSONRequest(t, http.MethodPost, "/api/permissions/sources", body))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var got editorSources
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		assert.Contains(t, got.Groups, "alpha")
		return got.Sources[ruleSlug]
	}
	own := func(holds bool) editorSource {
		return editorSource{Source: "override", Effect: "grant", HoldsBack: holds}
	}
	group := func(held bool) editorSource {
		return editorSource{Source: "group", Group: "alpha", Effect: "grant", HeldBack: held}
	}
	only := func(effect string) map[string]any { return map[string]any{ruleSlug: effect} }

	assert.Equal(t, []editorSource{own(true), group(true)}, ask(nil), "as it is stored")
	assert.Equal(t, []editorSource{own(false), group(false)},
		ask(map[string]any{"overrides": only("grant"), "rules": only("adds")}), "let it add")
	assert.Equal(t, []editorSource{own(false), group(false)},
		ask(map[string]any{"overrides": only("grant"), "scopes": map[string]any{ruleSlug: map[string]any{}}}), "without its scope")
	assert.Equal(t, []editorSource{group(false)}, ask(map[string]any{"overrides": only("default")}), "removed")
	assert.Equal(t, []editorSource{{Source: "override", Effect: "deny"}, group(true)},
		ask(map[string]any{"overrides": only("deny")}), "denied")
	assert.Equal(t, scopedGrant(db.GrantRuleUnset), ownRowOf(t, handWorker, ruleSlug), "nothing is written")

	for name, draft := range map[string]map[string]any{
		"an unknown effect": {"overrides": only("maybe")},
		"a bad rule":        {"overrides": only("grant"), "rules": only("perhaps")},
		"a bad scope":       {"overrides": only("grant"), "scopes": map[string]any{ruleSlug: map[string]any{"nonsense": []string{"x"}}}},
	} {
		draft["conv"] = handWorker
		rec := testharness.Serve(dash, testharness.JSONRequest(t, http.MethodPost, "/api/permissions/sources", draft))
		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
	}
}

// A retired agent has no permissions to show, whatever the draft says.
func TestPermissionEditorSources_RetiredAgent(t *testing.T) {
	newHandOut(t)
	_, err := db.RetireAgent(handWorker, "test", "done")
	require.NoError(t, err)
	dash := dashMessageMux(t)
	for _, effect := range []string{"default", "deny", "grant"} {
		rec := testharness.Serve(dash, testharness.JSONRequest(t, http.MethodPost, "/api/permissions/sources",
			map[string]any{"conv": handWorker, "overrides": map[string]any{ruleSlug: effect}}))
		assert.Equal(t, http.StatusConflict, rec.Code, "%s: %s", effect, rec.Body.String())
	}
}

// Access lists the grants that hold something back since the update: not one that was
// chosen to, nor one with nothing behind it.
func TestPermissionsHeldBack_ListsTheUpdatesOwn(t *testing.T) {
	newHandOut(t)
	dash := dashMessageMux(t)
	list := func() []string {
		t.Helper()
		rec := testharness.Serve(dash, testharness.JSONRequest(t, http.MethodGet, "/api/permissions/held-back", nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var got struct {
			Rows []struct {
				Conv, Group, Slug string
				HoldsBack         []string `json:"holds_back"`
			}
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		out := []string{}
		for _, row := range got.Rows {
			for _, held := range row.HoldsBack {
				out = append(out, row.Conv+row.Group+" "+row.Slug+": "+held)
			}
		}
		return out
	}
	set := func(rule db.GrantRule) {
		t.Helper()
		require.NoError(t, db.SetAgentPermission(handWorker, ruleSlug, scopedGrant(rule), "test"))
	}

	set(db.GrantRuleUnset)
	assert.Empty(t, list(), "nothing stands behind it")

	groupGives(t, "alpha", db.PermissionGrant{Slug: ruleSlug})
	assert.Equal(t, []string{handWorker + " " + ruleSlug + ": group alpha"}, list())
	set(db.GrantInstead)
	assert.Empty(t, list(), "chosen")
	set(db.GrantAdds)
	assert.Empty(t, list(), "it adds")

	require.NoError(t, config.Save(&config.Config{Agent: &config.AgentConfig{DefaultPermissions: []string{ruleSlug}}}))
	groupGives(t, "alpha", db.PermissionGrant{Slug: ruleSlug, Scope: ruleAlpha})
	assert.Equal(t, []string{"alpha " + ruleSlug + ": the defaults"}, list(), "a group's grant over the defaults")
}
