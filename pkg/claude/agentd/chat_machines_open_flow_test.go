package agentd_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testharness"
)

// messagesAbout are the messages to the operator whose subject has the words.
func messagesAbout(t *testing.T, words string) (bodies []string) {
	t.Helper()
	d, err := db.Open()
	require.NoError(t, err)
	rows, err := d.Query(`SELECT body FROM human_messages WHERE subject LIKE ? ORDER BY id`, "%"+words+"%")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var body string
		require.NoError(t, rows.Scan(&body))
		bodies = append(bodies, body)
	}
	require.NoError(t, rows.Err())
	return bodies
}

// Scenario: links with Bob's machine are there from before. After the update they open no channel
// until the operator has the one message that says what they open, also when it can't be stored at
// first or the chat is switched on later. It comes once, also when it is deleted.
func TestChatMachinesOpen_ToldFirst(t *testing.T) {
	fh := newFedHarness(t)
	fh.f.HaveGroup("web")
	_, in := openTwoWayLink(t, fh, "web", nil)
	setChatMachines(t, false, false)
	d, err := db.Open()
	require.NoError(t, err)
	opens := func() bool {
		t.Helper()
		l, err := db.GetFederationGroupLink(in.ID)
		require.NoError(t, err)
		_, told, _, _, channels := agentd.LinkCarriesForTest(t, l)
		assert.Equal(t, told, channels)
		return channels
	}
	const about = "now cover open channels too"

	done, err := agentd.OpenChatMachinesForTest()
	require.NoError(t, err)
	assert.False(t, done, "the chat is off: it waits")
	assert.False(t, opens())
	assert.Empty(t, messagesAbout(t, about))

	cfg, err := config.Load()
	require.NoError(t, err)
	cfg.Features.Chat = true
	require.NoError(t, config.Save(cfg))
	assert.False(t, opens(), "the chat is on, and nobody was told yet")
	_, err = d.Exec(`CREATE TRIGGER no_message BEFORE INSERT ON human_messages BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
	require.NoError(t, err)
	done, err = agentd.OpenChatMachinesForTest()
	require.Error(t, err)
	assert.False(t, done)
	assert.False(t, opens(), "it could not be told")
	_, err = d.Exec(`DROP TRIGGER no_message`)
	require.NoError(t, err)

	done, err = agentd.OpenChatMachinesForTest()
	require.NoError(t, err)
	assert.True(t, done)
	assert.True(t, opens())
	require.Len(t, messagesAbout(t, about), 1)
	assert.Contains(t, messagesAbout(t, about)[0], "Channels here, open to others:\n- “web”: the agents of “counterslop” on bob", "it says what they open while they are closed")

	_, err = d.Exec(`DELETE FROM human_messages`)
	require.NoError(t, err)
	done, err = agentd.OpenChatMachinesForTest()
	require.NoError(t, err)
	assert.True(t, done)
	assert.Empty(t, messagesAbout(t, about), "once")
	assert.True(t, opens())
}

// Without a link there is nothing to tell, and it is open for those to come.
func TestChatMachinesOpen_NobodyToTell(t *testing.T) {
	newFedHarness(t)
	setChatMachines(t, true, false)
	done, err := agentd.OpenChatMachinesForTest()
	require.NoError(t, err)
	assert.True(t, done)
	assert.Empty(t, messagesAbout(t, ""))
	open, err := db.ChatMachinesOpen()
	require.NoError(t, err)
	assert.True(t, open)
}

// Who asks for a link or is asked for one reads there that it opens channels, and how it carries
// messages only. One that is accepted without a person says it in a message.
func TestChatMachinesOpen_ANewLinkSaysIt(t *testing.T) {
	fh := newFedHarness(t)
	f, p := fh.f, fh.peer
	setChatMachines(t, true, true)
	g := f.HaveGroup("web")
	gid, err := db.FederationGroupIdentity(g.ID)
	require.NoError(t, err)
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: p.id.ID(), Slug: agentd.PermGroupsVisibilityRead, Scope: db.FederationGroupScope(g.ID)}))
	sendProposalControl(p, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true, Groups: []proto.CatalogGroup{{ID: linkRemoteGroup, Name: "counterslop", Caps: []string{proto.CapGroupVisibility}}}})
	fedEventually(t, "catalog", func() bool {
		raw, _, _ := db.GetFederationCatalog(p.id.ID())
		return strings.Contains(raw, linkRemoteGroup)
	})
	var asked struct {
		Edges []struct {
			ID        string `json:"id"`
			Direction string `json:"direction"`
			Opens     string `json:"opens_channels"`
		} `json:"edges"`
		Note string `json:"channels_note"`
	}
	ask := func() {
		t.Helper()
		asked.Edges, asked.Note = nil, ""
		rec := fedHuman(t, f, http.MethodPost, "/v1/groups/web/links", map[string]any{"to_peer": "bob", "to_group_id": linkRemoteGroup, "mode": db.LinkModeMembersToMembers, "bidir": true})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		testharness.DecodeJSON(t, rec, &asked)
		require.Len(t, asked.Edges, 2)
	}
	ask()
	assert.Contains(t, asked.Note, "the agents of “web”, and you, can also read and post in the open chat channels of “counterslop” on bob, if that machine opens them")
	assert.Contains(t, asked.Note, "the agents of “counterslop” on bob, and the operator there, can also read and post in the open chat channels of “web”")
	for _, edge := range asked.Edges {
		require.NotEmpty(t, edge.Opens, edge.Direction)
		assert.Contains(t, asked.Note, edge.Opens+" For messages only: tclaude agent groups link set web "+edge.ID+" --channels off")
	}

	propose := func() (id, link string) {
		t.Helper()
		item := proto.ProposalItem{ID: proto.NewEnvelopeID(), Kind: proto.ProposalGroupLink, Host: p.agentdID, GroupID: gid, GroupName: g.Name,
			Source: p.id.ID(), SourceGroupID: linkRemoteGroup, SourceGroupName: "counterslop", Mode: db.LinkModeOwnersToMembers, Status: "pending"}
		first := proto.PeerProposalPayload{ID: proto.NewEnvelopeID(), Origin: p.id.ID(), Author: p.id.ID(), Revision: 1, Deadline: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano), Items: []proto.ProposalItem{item}}
		link = "xlink_" + first.ID + "_" + item.ID
		sendProposalControl(p, proto.KindPeerProposal, first)
		fedEventually(t, "the proposal is here", func() bool { l, _ := db.GetFederationGroupLink(link); return l != nil })
		return first.ID, link
	}
	note := func(id string) string {
		t.Helper()
		var view struct {
			Items []struct {
				Note string `json:"channels_note"`
			} `json:"items"`
		}
		testharness.DecodeJSON(t, fedHuman(t, f, http.MethodGet, "/v1/federation/proposals/"+id, nil), &view)
		require.Len(t, view.Items, 1)
		return view.Items[0].Note
	}
	id, link := propose()
	assert.Contains(t, note(id), "the owners of “counterslop” on bob, and the operator there, can also read and post in the open chat channels of “web”")
	assert.Contains(t, note(id), "tclaude agent groups link set web "+link+" --channels off")
	assert.Empty(t, messagesAbout(t, "opens chat channels"), "the operator decides")

	setFedTrustLevel(t, fh, "unrestricted")
	_, link = propose()
	fedEventually(t, "the operator is told", func() bool { return len(messagesAbout(t, "A new link with bob opens chat channels")) == 1 })
	assert.Contains(t, messagesAbout(t, "opens chat channels")[0], link+" --channels off")

	setChatMachines(t, true, false)
	assert.Empty(t, note(id), "nothing opens")
	ask()
	assert.Empty(t, asked.Note)
}
