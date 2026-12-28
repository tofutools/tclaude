package agentd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// An agent pairs two of three options with their pictures. The Messages
// reader (the mailbox route) and the snapshot both give each option its
// picture as an attachment id, 0 for the option without one, and a pair
// naming a file the message does not carry is refused.
func TestHumanDecision_OptionImages(t *testing.T) {
	f := newFlow(t)
	const sender = "himg-aaaa-bbbb-cccc-000000000003"
	f.HaveGroup("design")
	f.HaveMember("design", sender)
	f.HaveAliveSession(sender, "himg", "tclaude-himg", f.TestCwd("work"))
	require.NoError(t, db.GrantAgentPermission(sender, agentd.PermHumanNotify, "test"))
	files := []notifyFile{
		{"overview.png", "image/png", onePixelPNG},
		{"wheel.png", "image/png", onePixelPNG},
		{"quota.png", "image/png", onePixelPNG},
	}
	decision := func(pairs []int) map[string]any {
		return map[string]any{
			"subject": "Polish which?", "body": "Pick one.",
			"options": []string{"Wheel view", "Quota chart", "None"}, "option_attachments": pairs,
		}
	}

	// An earlier message's file, so ids are not the files' places.
	require.Equal(t, http.StatusOK, postNotifyMultipartAttachments(t, f.Mux, sender, files[:1]).Code)

	bad := postNotifyMultipartWith(t, f.Mux, sender, decision([]int{2, 4, 0}), files)
	assert.Equal(t, http.StatusBadRequest, bad.Code, "a pair past the files is refused")
	assert.Contains(t, bad.Body.String(), "option 2 names attachment 4")
	short := postNotifyMultipartWith(t, f.Mux, sender, decision([]int{2}), files)
	assert.Equal(t, http.StatusBadRequest, short.Code, "one entry per option")
	shared := postNotifyMultipartWith(t, f.Mux, sender, decision([]int{2, 2, 0}), files)
	assert.Equal(t, http.StatusBadRequest, shared.Code, "one picture per option")
	noFiles := testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/notify-human", decision([]int{1, 0, 0})), sender))
	assert.Equal(t, http.StatusBadRequest, noFiles.Code, "a message without files has no pictures to pair")

	rec := postNotifyMultipartWith(t, f.Mux, sender, decision([]int{2, 3, 0}), files)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	type row struct {
		Subject     string   `json:"subject"`
		Options     []string `json:"options"`
		Pairs       []int64  `json:"option_attachments"`
		Attachments []struct {
			ID       int64  `json:"id"`
			Filename string `json:"filename"`
		} `json:"attachments"`
	}
	check := func(where string, got row) {
		t.Helper()
		require.Len(t, got.Attachments, 3, where)
		require.Equal(t, "overview.png", got.Attachments[0].Filename, where)
		byName := map[string]int64{}
		for _, a := range got.Attachments {
			byName[a.Filename] = a.ID
		}
		assert.Equal(t, []int64{byName["wheel.png"], byName["quota.png"], 0}, got.Pairs, where)
	}
	mailboxRow := func() row {
		t.Helper()
		page := testharness.Serve(dashMessageMux(t), testharness.JSONRequest(t, http.MethodGet, "/api/mailbox?id=human", nil))
		require.Equal(t, http.StatusOK, page.Code, page.Body.String())
		var mailbox struct {
			Messages []row `json:"messages"`
		}
		require.NoError(t, json.Unmarshal(page.Body.Bytes(), &mailbox))
		for _, m := range mailbox.Messages {
			if m.Subject == "Polish which?" {
				return m
			}
		}
		t.Fatal("the decision is not in the mailbox")
		return row{}
	}
	got := mailboxRow()
	check("mailbox", got)
	assert.NotEqual(t, []int64{2, 3, 0}, got.Pairs, "ids, not places")

	snapPage := testharness.Serve(dashMessageMux(t), testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
	require.Equal(t, http.StatusOK, snapPage.Code)
	var snap struct {
		Messages []row `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(snapPage.Body.Bytes(), &snap))
	found := false
	for _, m := range snap.Messages {
		if m.Subject == "Polish which?" {
			check("snapshot", m)
			found = true
		}
	}
	require.True(t, found, "the decision is in the snapshot")

	// A file whose row is dropped (the cleanup drops one whose file is lost)
	// moves no other option's picture.
	require.NoError(t, db.DeleteHumanMessageAttachment(got.Attachments[0].ID))
	after := mailboxRow()
	require.Len(t, after.Attachments, 2)
	assert.Equal(t, got.Pairs, after.Pairs, "wheel and quota keep their options")
}
