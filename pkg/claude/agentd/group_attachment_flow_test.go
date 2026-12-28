package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type groupAttachmentResp struct {
	Group         string `json:"group"`
	URL           string `json:"attachment_url"`
	Label         string `json:"attachment_label"`
	LabelOverride string `json:"attachment_label_override"`
	Cleared       bool   `json:"cleared"`
}

func TestGroupAttachment_DashboardModeDefaultsOffAndRefreshes(t *testing.T) {
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	newFlow(t)

	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())
	assert.Equal(t, "off", snap.GroupAttachmentsMode)

	require.NoError(t, config.Save(&config.Config{
		Features: &config.FeaturesConfig{GroupAttachments: config.GroupAttachmentsFloat},
	}))
	snap = fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())
	assert.Equal(t, "float", snap.GroupAttachmentsMode)

	require.NoError(t, config.Save(&config.Config{
		Features: &config.FeaturesConfig{GroupAttachments: config.GroupAttachmentsFixed},
	}))
	snap = fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())
	assert.Equal(t, "fixed", snap.GroupAttachmentsMode)
}

func TestGroupAttachment_SetRenderAndClear(t *testing.T) {
	f := newFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f.HaveGroup("alpha")

	const refURL = "https://linear.app/acme/project/platform"
	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups/alpha/attachment",
		map[string]any{"url": refURL, "label": "Platform project"})))
	require.Equalf(t, http.StatusOK, rec.Code, "set body=%s", rec.Body.String())
	var set groupAttachmentResp
	testharness.DecodeJSON(t, rec, &set)
	assert.Equal(t, refURL, set.URL)
	assert.Equal(t, "Platform project", set.Label)
	assert.Equal(t, "Platform project", set.LabelOverride)

	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NotNil(t, g)
	assert.Equal(t, refURL, g.AttachmentURL)
	assert.Equal(t, "Platform project", g.AttachmentLabel)

	snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())
	require.Len(t, snap.Groups, 1)
	assert.Equal(t, refURL, snap.Groups[0].AttachmentURL)
	assert.Equal(t, "Platform project", snap.Groups[0].AttachmentLabel)
	assert.Equal(t, "Platform project", snap.Groups[0].AttachmentLabelOverride)

	rec = testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups/alpha/attachment", map[string]any{"clear": true})))
	require.Equalf(t, http.StatusOK, rec.Code, "clear body=%s", rec.Body.String())
	var cleared groupAttachmentResp
	testharness.DecodeJSON(t, rec, &cleared)
	assert.True(t, cleared.Cleared)
	assert.Empty(t, cleared.URL)

	g, err = db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	assert.Empty(t, g.AttachmentURL)
	assert.Empty(t, g.AttachmentLabel)
}

func TestGroupAttachment_RepositoryLabel(t *testing.T) {
	f := newFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	f.HaveGroup("alpha")
	const repoURL = "https://github.com/GiGurra/brain"
	for _, label := range []string{"", "Brain repository"} {
		rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(
			t, http.MethodPost, "/v1/groups/alpha/attachment",
			map[string]any{"url": repoURL, "label": label})))
		require.Equalf(t, http.StatusOK, rec.Code, "set body=%s", rec.Body.String())
		want := label
		if want == "" {
			want = "gh:GiGurra/brain"
		}
		var set groupAttachmentResp
		testharness.DecodeJSON(t, rec, &set)
		assert.Equal(t, want, set.Label)
		assert.Equal(t, label, set.LabelOverride)
		assert.Equal(t, repoURL, set.URL)

		snap := fetchDashSnapshot(t, agentd.BuildDashboardHandlerForTest())
		require.Len(t, snap.Groups, 1)
		assert.Equal(t, want, snap.Groups[0].AttachmentLabel)
		assert.Equal(t, label, snap.Groups[0].AttachmentLabelOverride)
		assert.Equal(t, repoURL, snap.Groups[0].AttachmentURL)
	}
}

func TestGroupAttachment_SubgroupCreateCarriesParentReference(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("parent")

	const refURL = "https://linear.app/acme/project/platform"
	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups",
		map[string]any{
			"name":             "child",
			"parent":           "parent",
			"attachment_url":   refURL,
			"attachment_label": "Platform project",
		})))
	require.Equalf(t, http.StatusCreated, rec.Code, "create subgroup body=%s", rec.Body.String())

	child, err := db.GetAgentGroupByName("child")
	require.NoError(t, err)
	require.NotNil(t, child)
	assert.Equal(t, refURL, child.AttachmentURL)
	assert.Equal(t, "Platform project", child.AttachmentLabel)
}

func TestGroupAttachment_GroupCreateRejectsUnsafeReference(t *testing.T) {
	f := newFlow(t)

	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups",
		map[string]any{
			"name":           "unsafe-child",
			"attachment_url": "javascript:alert(1)",
		})))
	assert.Equal(t, http.StatusBadRequest, rec.Code, "unsafe attachment must fail before create; body=%s", rec.Body.String())

	group, err := db.GetAgentGroupByName("unsafe-child")
	require.NoError(t, err)
	assert.Nil(t, group)
}

func TestGroupAttachment_DerivesLabelAndRejectsUnsafeURL(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")

	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups/alpha/attachment",
		map[string]any{"url": "https://github.com/tofutools/tclaude/issues/801"})))
	require.Equalf(t, http.StatusOK, rec.Code, "set body=%s", rec.Body.String())
	var set groupAttachmentResp
	testharness.DecodeJSON(t, rec, &set)
	assert.Equal(t, "#801", set.Label)
	assert.Empty(t, set.LabelOverride)

	rec = testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups/alpha/attachment",
		map[string]any{"url": "javascript:alert(1)"})))
	assert.Equal(t, http.StatusBadRequest, rec.Code, "unsafe href must be rejected; body=%s", rec.Body.String())
}

func TestGroupAttachment_OwnerMayWriteButUnrelatedAgentMayNot(t *testing.T) {
	f := newFlow(t)
	const owner = "gatt-aaaa-bbbb-cccc-dddd"
	const stranger = "gatt-eeee-ffff-gggg-hhhh"
	g := f.HaveGroup("alpha")
	f.HaveEnrolledAgent(owner)
	f.HaveEnrolledAgent(stranger)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, owner, "test"))

	rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups/alpha/attachment",
		map[string]any{"url": "https://example.com/project"}), owner))
	require.Equalf(t, http.StatusOK, rec.Code, "owner write body=%s", rec.Body.String())

	rec = testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups/alpha/attachment",
		map[string]any{"url": "https://example.com/other"}), stranger))
	assert.Equal(t, http.StatusForbidden, rec.Code, "unrelated agent must need groups.attachment")

	require.NoError(t,
		db.SetAgentPermissionOverride(stranger, agentd.PermGroupsRename, db.PermEffectGrant, "test"))
	rec = testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups/alpha/attachment",
		map[string]any{"url": "https://example.com/still-forbidden"}), stranger))
	assert.Equal(t, http.StatusForbidden, rec.Code,
		"legacy groups.rename grants must not silently widen into attachment writes")

	require.NoError(t,
		db.SetAgentPermissionOverride(stranger, agentd.PermGroupsAttachment, db.PermEffectGrant, "test"))
	rec = testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups/alpha/attachment",
		map[string]any{"url": "https://example.com/allowed"}), stranger))
	assert.Equal(t, http.StatusOK, rec.Code, "dedicated groups.attachment grant should allow the write")

	rec = testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(
		t, http.MethodGet, "/v1/groups/alpha/attachment", nil), stranger))
	assert.Equal(t, http.StatusOK, rec.Code, "read-only group references are open like groups ls")
}

func TestGroupAttachment_AuditsValidatedSuccessDetailAndDenial(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("alpha")
	const (
		stranger = "gatt-audit-ffff-gggg-hhhh"
		refURL   = "https://example.com/private-project-reference"
	)
	f.HaveEnrolledAgent(stranger)

	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups/alpha/attachment", map[string]any{"url": refURL})))
	require.Equalf(t, http.StatusOK, rec.Code, "human set body=%s", rec.Body.String())

	rec = testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups/alpha/attachment", map[string]any{"clear": true}), stranger))
	require.Equalf(t, http.StatusForbidden, rec.Code, "denied clear body=%s", rec.Body.String())

	rec = testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(
		t, http.MethodPost, "/v1/groups/alpha/attachment", map[string]any{"clear": true})))
	require.Equalf(t, http.StatusOK, rec.Code, "human clear body=%s", rec.Body.String())

	rows, err := db.ListAuditLog(db.AuditLogFilter{Verb: "group.attachment"})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, http.StatusOK, rows[0].Status)
	assert.Equal(t, db.AuditActorHuman, rows[0].ActorKind)
	assert.Equal(t, "cleared", rows[0].Detail)
	assert.Equal(t, http.StatusForbidden, rows[1].Status)
	assert.Equal(t, db.AuditActorAgent, rows[1].ActorKind)
	assert.Equal(t, stranger, rows[1].ActorConv)
	assert.Empty(t, rows[1].Detail, "denied request bodies must not flow into audit detail")
	assert.Equal(t, http.StatusOK, rows[2].Status)
	assert.Equal(t, db.AuditActorHuman, rows[2].ActorKind)
	assert.Equal(t, "set "+refURL, rows[2].Detail)
	for _, row := range rows {
		assert.Equal(t, "alpha", row.GroupName)
		assert.NotContains(t, row.Path, refURL)
	}
}
