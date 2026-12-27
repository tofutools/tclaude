package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

type trustPreview struct {
	Was   string `json:"was"`
	Level string `json:"level"`
	Links []struct {
		ID          string `json:"id"`
		Group       string `json:"group"`
		RemoteGroup string `json:"remote_group"`
		Direction   string `json:"direction"`
		Messages    bool   `json:"messages"`
		Channels    *bool  `json:"channels"`
	} `json:"links"`
}

// Before the trust in a machine is changed, the preview names the links with it that are in
// force, and what each carries: they stay when the trust is lowered, and come back with it.
func TestFederation_TrustPreviewNamesTheLinks(t *testing.T) {
	fh := newFedHarness(t)
	f, bob := fh.f, fh.peer.id.ID()
	setChatMachines(t, true, true)
	g := f.HaveGroup("web")
	out, in := openTwoWayLink(t, fh, g.Name, nil)
	preview := func(peer string) trustPreview {
		t.Helper()
		var p trustPreview
		testharness.DecodeJSON(t, fedHuman(t, f, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": peer, "preview": true}), &p)
		return p
	}
	// opens says of each link that the preview names whether it opens channels.
	opens := func(p trustPreview) map[string]bool {
		got := map[string]bool{}
		for _, l := range p.Links {
			assert.Equal(t, "web", l.Group)
			assert.Equal(t, "counterslop", l.RemoteGroup)
			got[l.ID+" "+l.Direction] = l.Channels != nil && *l.Channels
		}
		return got
	}
	both := map[string]bool{out.ID + " out": true, in.ID + " in": true}
	set := func(body map[string]any) {
		t.Helper()
		require.Equal(t, http.StatusOK, fedHuman(t, f, http.MethodPatch, "/v1/groups/web/links/"+in.ID, body).Code)
	}

	setFedTrustLevel(t, fh, "unrestricted")
	p := preview("bob")
	assert.Equal(t, "unrestricted", p.Was)
	assert.Equal(t, "restricted", p.Level)
	assert.Equal(t, both, opens(p))
	setFedTrustLevel(t, fh, "restricted")
	assert.Equal(t, both, opens(preview("bob")), "lowered trust leaves them as they were set")

	set(map[string]any{"messaging": false})
	assert.Equal(t, map[string]bool{out.ID + " out": true, in.ID + " in": false}, opens(preview("bob")), "without messages a link opens nothing")
	set(map[string]any{"messaging": true, "channels": false})
	assert.Equal(t, map[string]bool{out.ID + " out": true, in.ID + " in": false}, opens(preview("bob")))

	// Taken back and given again.
	require.Equal(t, http.StatusOK, fedHuman(t, f, http.MethodPost, "/v1/federation/peers/untrust", map[string]any{"instance": "bob"}).Code)
	p = preview(bob)
	assert.Empty(t, p.Was)
	assert.Equal(t, map[string]bool{out.ID + " out": true, in.ID + " in": false}, opens(p))
	peer, err := db.GetFederationPeer(bob)
	require.NoError(t, err)
	assert.Nil(t, peer, "a preview trusts nobody")

	setChatMachines(t, true, false)
	for _, l := range preview(bob).Links {
		assert.Nil(t, l.Channels, "nothing about channels while the chat is not used across machines")
		assert.True(t, l.Messages)
	}
	require.NoError(t, db.ArchiveAgentGroup("web"))
	assert.Empty(t, preview(bob).Links, "an archived group's links carry nothing")
}

// The one message about the links: which open channels, which stay for messages, and why.
func TestChatMachines_TheNoticeOfTheLinks(t *testing.T) {
	fh := newFedHarness(t)
	setChatMachines(t, true, true)
	subject, body, err := agentd.MachineLinksNoticeForTest()
	require.NoError(t, err)
	assert.Empty(t, subject+body, "nothing for somebody without such a link")

	fh.f.HaveGroup("web")
	out, in := openTwoWayLink(t, fh, "web", nil)
	notice := func() string {
		t.Helper()
		subject, body, err := agentd.MachineLinksNoticeForTest()
		require.NoError(t, err)
		assert.Equal(t, "Links between machines now cover open channels too", subject)
		return body
	}
	const start = "The chat now works between linked machines. Until now, links between groups carried messages only. Since this version a link also opens the open chat channels of the group that it leads to, to read all of them and to post there. Private channels and direct messages stay closed.\n"
	there := "\nChannels on other machines, open from here if that machine opens them too:\n- “counterslop” on bob: the agents of “web”, and you\n"
	end := func(id string) string {
		return "\nNothing has to be done. To change one, click \"chat channels\" or \"messages only\" at the link (Groups, then the links), or: `tclaude agent groups link set web " + id + " --channels off` (or `on`). Messages go on as before."
	}
	assert.Equal(t, start+"\nChannels here, open to others:\n- “web”: the agents of “counterslop” on bob, and the operator there\n"+there+end(in.ID), notice())

	off, hidden, shown := true, true, false
	stays := "\nThese links carry messages only, as before:\n- “counterslop” on bob into “web”: "
	_, err = db.SetFederationGroupLinkFlags(in.ID, &hidden, nil, &off)
	require.NoError(t, err)
	assert.Contains(t, notice(), start+there+stays+"bob doesn't see who is in the group either\n")
	_, err = db.SetFederationGroupLinkFlags(in.ID, &shown, nil, nil)
	require.NoError(t, err)
	assert.Contains(t, notice(), stays+"it was accepted by a standing permission (groups.link.accept), not by you\n")

	// A link without messages has nothing to tell.
	for _, id := range []string{in.ID, out.ID} {
		_, err = db.SetFederationGroupLinkFlags(id, nil, &off, nil)
		require.NoError(t, err)
	}
	subject, body, err = agentd.MachineLinksNoticeForTest()
	require.NoError(t, err)
	assert.Empty(t, subject+body)
}
