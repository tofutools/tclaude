package chat_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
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

const linksOpen = "now cover open channels too"

func tellOfLinks(t *testing.T) {
	t.Helper()
	require.NoError(t, chat.TellOfLinkChannelsForTest())
}

// linkOpens says whether the link opens channels, by what is told of it and by what it does.
func linkOpens(t *testing.T, id string) bool {
	t.Helper()
	l, err := db.GetFederationGroupLink(id)
	require.NoError(t, err)
	require.NotNil(t, l)
	_, told, _, _, channels := agentd.LinkCarriesForTest(t, l)
	assert.Equal(t, told, channels)
	return channels
}

// Scenario: links with Bob's machine are there from before. After the update they open no channel
// until the operator has the message that says what they open, also when it can't be stored at
// first or the chat is switched on later. It comes once, also when it is deleted.
func TestChatMachinesOpen_ToldFirst(t *testing.T) {
	fh := flowtest.NewFedHarness(t)
	fh.F.HaveGroup("web")
	flowtest.SetChatMachines(t, false, false)
	_, in := flowtest.OpenTwoWayLink(t, fh, "web", nil)
	d, err := db.Open()
	require.NoError(t, err)

	tellOfLinks(t)
	assert.False(t, linkOpens(t, in.ID), "the chat is off")
	assert.Empty(t, messagesAbout(t, linksOpen))

	flowtest.SetChatMachines(t, true, false)
	assert.False(t, linkOpens(t, in.ID), "the chat is on, and nobody was told yet")
	_, err = d.Exec(`CREATE TRIGGER no_message BEFORE INSERT ON human_messages BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
	require.NoError(t, err)
	require.Error(t, chat.TellOfLinkChannelsForTest())
	assert.False(t, linkOpens(t, in.ID), "it could not be told")
	_, err = d.Exec(`DROP TRIGGER no_message`)
	require.NoError(t, err)

	tellOfLinks(t)
	assert.True(t, linkOpens(t, in.ID))
	require.Len(t, messagesAbout(t, linksOpen), 1)
	assert.Contains(t, messagesAbout(t, linksOpen)[0], "Channels here, open to others:\n- “web”: the agents of “counterslop” on bob")

	_, err = d.Exec(`DELETE FROM human_messages`)
	require.NoError(t, err)
	tellOfLinks(t)
	assert.Empty(t, messagesAbout(t, linksOpen), "once")
	assert.True(t, linkOpens(t, in.ID))
}

// A link that carried nothing when the others were told of opens its channels only with a message
// of its own: whatever kept it, and also one that was made while the chat was off.
func TestChatMachinesOpen_ALinkThatComesLater(t *testing.T) {
	fh := flowtest.NewFedHarness(t)
	f := fh.F
	f.HaveGroup("web")
	flowtest.SetChatMachines(t, false, false)
	out, in := flowtest.OpenTwoWayLink(t, fh, "web", nil)
	d, err := db.Open()
	require.NoError(t, err)
	exec := func(query string) {
		t.Helper()
		_, err := d.Exec(query)
		require.NoError(t, err)
	}
	for name, c := range map[string]struct{ rests, comes func() }{
		"archived": {func() { require.NoError(t, db.ArchiveAgentGroup("web")) }, func() {
			require.Equal(t, http.StatusOK, flowtest.FedHuman(t, f, http.MethodPost, "/v1/groups/web/unarchive", nil).Code)
			assert.False(t, linkOpens(t, in.ID), "nobody was told yet")
			tellOfLinks(t)
		}},
		"not confirmed": {func() { exec(`UPDATE federation_group_links SET local_state = 'pending', remote_state = 'unknown'`) }, func() {
			exec(`UPDATE federation_group_links SET local_state = 'active', remote_state = 'active'`)
			assert.False(t, linkOpens(t, in.ID), "active, and nobody was told")
			tellOfLinks(t)
		}},
		"no messages": {func() { exec(`UPDATE federation_group_links SET messaging_off = 1`) }, func() {
			for _, id := range []string{in.ID, out.ID} {
				require.Equal(t, http.StatusOK, flowtest.FedHuman(t, f, http.MethodPatch, "/v1/groups/web/links/"+id, map[string]any{"messaging": true}).Code)
				assert.False(t, linkOpens(t, id))
			}
			tellOfLinks(t)
		}},
		"chat off": {func() { flowtest.SetChatMachines(t, false, false) }, func() {
			flowtest.SetChatMachines(t, true, false)
			assert.False(t, linkOpens(t, in.ID))
			tellOfLinks(t)
		}},
	} {
		flowtest.SetChatMachines(t, true, false)
		exec(`DELETE FROM human_messages`)
		c.rests()
		tellOfLinks(t)
		assert.Empty(t, messagesAbout(t, linksOpen), name)
		c.comes()
		require.Len(t, messagesAbout(t, linksOpen), 1, name)
		assert.Contains(t, messagesAbout(t, linksOpen)[0], "“web”: the agents of “counterslop” on bob", name)
		assert.True(t, linkOpens(t, in.ID), name)
		assert.True(t, linkOpens(t, out.ID), name)
	}

	// Bob's agents were shut out when it was told, and are let in now: that is more than it said.
	exec(`DELETE FROM human_messages; UPDATE federation_group_links SET channels_told = 0`)
	views := func(policy string) {
		t.Helper()
		require.Equal(t, http.StatusOK, flowtest.FedHuman(t, f, http.MethodPost, "/v1/federation/peers/agent-views", map[string]any{"instance": "bob", "policy": policy}).Code)
	}
	views("deny")
	tellOfLinks(t)
	assert.Contains(t, messagesAbout(t, linksOpen)[0], "“web”: the operator of bob")
	assert.True(t, linkOpens(t, in.ID))
	views("allow")
	assert.False(t, linkOpens(t, in.ID))
	tellOfLinks(t)
	require.Len(t, messagesAbout(t, linksOpen), 2)
	assert.Contains(t, messagesAbout(t, linksOpen)[1], "“web”: the agents of “counterslop” on bob, and the operator there")
	views("allow")
	assert.True(t, linkOpens(t, in.ID), "nothing changed")

	// One more beside those that they know of: it is about that one alone.
	exec(`DELETE FROM human_messages; UPDATE federation_group_links SET channels_told = 0 WHERE direction = 'out'`)
	tellOfLinks(t)
	require.Len(t, messagesAbout(t, linksOpen), 1)
	assert.NotContains(t, messagesAbout(t, linksOpen)[0], "Channels here")
	assert.Contains(t, messagesAbout(t, linksOpen)[0], "- “counterslop” on bob: the agents of “web”, and you")
}

// Scenario: two groups with a link each are unarchived in a row. The daemon hears of both, and tells
// of them in one message before they open anything.
func TestChatMachinesOpen_InARow(t *testing.T) {
	fh := flowtest.NewFedHarness(t)
	f := fh.F
	f.HaveGroup("web")
	docs := f.HaveGroup("docs")
	flowtest.SetChatMachines(t, false, false)
	out, _ := flowtest.OpenTwoWayLink(t, fh, "web", nil)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO federation_group_links (id, local_group_id, peer, remote_group_id, remote_group_name, direction, mode, local_state, remote_state, proposal_id, item_id, created_at, updated_at)
		SELECT 'xlink_docs', ?, peer, remote_group_id, remote_group_name, direction, mode, local_state, remote_state, 'p-docs', 'i-docs', created_at, updated_at FROM federation_group_links WHERE id = ?`, docs.ID, out.ID)
	require.NoError(t, err)
	for _, g := range []string{"web", "docs"} {
		require.NoError(t, db.ArchiveAgentGroup(g))
	}
	flowtest.SetChatMachines(t, true, false)
	gathered := make(chan time.Time)
	defer chat.RunLinkChannelsNoticeForTest(gathered)()
	for _, g := range []string{"web", "docs"} {
		require.Equal(t, http.StatusOK, flowtest.FedHuman(t, f, http.MethodPost, "/v1/groups/"+g+"/unarchive", nil).Code)
	}
	assert.Empty(t, messagesAbout(t, linksOpen))
	assert.False(t, linkOpens(t, "xlink_docs"))
	select {
	case gathered <- time.Now():
	case <-time.After(10 * time.Second):
		t.Fatal("the daemon didn't hear that the groups are back")
	}
	flowtest.FedEventually(t, "the message", func() bool { return len(messagesAbout(t, linksOpen)) > 0 })
	require.Len(t, messagesAbout(t, linksOpen), 1)
	for _, g := range []string{"web", "docs"} {
		assert.Contains(t, messagesAbout(t, linksOpen)[0], "- “counterslop” on bob: the agents of “"+g+"”, and you")
	}
	assert.True(t, linkOpens(t, out.ID))
	assert.True(t, linkOpens(t, "xlink_docs"))
}

// Who asks for a link or is asked for one reads there that it opens channels, and how it carries
// messages only. One that is accepted without a person says it in a message.
func TestChatMachinesOpen_ANewLinkSaysIt(t *testing.T) {
	fh := flowtest.NewFedHarness(t)
	f, p := fh.F, fh.Peer
	flowtest.SetChatMachines(t, true, true)
	g := f.HaveGroup("web")
	gid, err := db.FederationGroupIdentity(g.ID)
	require.NoError(t, err)
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: p.Id.ID(), Slug: agentd.PermGroupsVisibilityRead, Scope: db.FederationGroupScope(g.ID)}))
	flowtest.SendProposalControl(p, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true, Groups: []proto.CatalogGroup{{ID: flowtest.LinkRemoteGroup, Name: "counterslop", Caps: []string{proto.CapGroupVisibility}}}})
	flowtest.FedEventually(t, "catalog", func() bool {
		raw, _, _ := db.GetFederationCatalog(p.Id.ID())
		return strings.Contains(raw, flowtest.LinkRemoteGroup)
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
		rec := flowtest.FedHuman(t, f, http.MethodPost, "/v1/groups/web/links", map[string]any{"to_peer": "bob", "to_group_id": flowtest.LinkRemoteGroup, "mode": db.LinkModeMembersToMembers, "bidir": true})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		testharness.DecodeJSON(t, rec, &asked)
		require.Len(t, asked.Edges, 2)
	}
	ask()
	assert.Contains(t, asked.Note, "the agents of “web”, and you, can also read all of the open chat channels of “counterslop” on bob, and there post, open and send files, react, and mark as done the threads that they began or are asked in, if that machine opens them")
	assert.Contains(t, asked.Note, "the agents of “counterslop” on bob, and the operator there, can also read all of the open chat channels of “web”, and there post, open and send files, react, and mark as done the threads that they began or are asked in.")
	for _, edge := range asked.Edges {
		require.NotEmpty(t, edge.Opens, edge.Direction)
		assert.Contains(t, asked.Note, edge.Opens+" For messages only: tclaude agent groups link set web "+edge.ID+" --channels off")
		l, err := db.GetFederationGroupLink(edge.ID)
		require.NoError(t, err)
		assert.True(t, l.ChannelsTold, "they read it here")
		// What it says there works at once, before the other side has decided.
		rec := flowtest.FedHuman(t, f, http.MethodPatch, "/v1/groups/web/links/"+edge.ID, map[string]any{"channels": false})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		l, err = db.GetFederationGroupLink(edge.ID)
		require.NoError(t, err)
		assert.True(t, l.ChannelsOff)
	}

	propose := func() (id, link string) {
		t.Helper()
		item := proto.ProposalItem{ID: proto.NewEnvelopeID(), Kind: proto.ProposalGroupLink, Host: p.AgentdID, GroupID: gid, GroupName: g.Name,
			Source: p.Id.ID(), SourceGroupID: flowtest.LinkRemoteGroup, SourceGroupName: "counterslop", Mode: db.LinkModeOwnersToMembers, Status: "pending"}
		first := proto.PeerProposalPayload{ID: proto.NewEnvelopeID(), Origin: p.Id.ID(), Author: p.Id.ID(), Revision: 1, Deadline: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano), Items: []proto.ProposalItem{item}}
		link = "xlink_" + first.ID + "_" + item.ID
		flowtest.SendProposalControl(p, proto.KindPeerProposal, first)
		flowtest.FedEventually(t, "the proposal is here", func() bool { l, _ := db.GetFederationGroupLink(link); return l != nil })
		return first.ID, link
	}
	note := func(id string) string {
		t.Helper()
		var view struct {
			Items []struct {
				Note string `json:"channels_note"`
			} `json:"items"`
		}
		testharness.DecodeJSON(t, flowtest.FedHuman(t, f, http.MethodGet, "/v1/federation/proposals/"+id, nil), &view)
		require.Len(t, view.Items, 1)
		return view.Items[0].Note
	}
	id, link := propose()
	assert.Contains(t, note(id), "the owners of “counterslop” on bob, and the operator there, can also read all of the open chat channels of “web”, and there post, open and send files, react, and mark as done the threads that they began or are asked in.")
	assert.Contains(t, note(id), "tclaude agent groups link set web "+link+" --channels off")
	accept := func(id, link string) *db.FederationGroupLink {
		t.Helper()
		_, item, _ := strings.Cut(strings.TrimPrefix(link, "xlink_"), "_")
		rec := flowtest.FedHuman(t, f, http.MethodPost, "/v1/federation/proposals/"+id+"/decision", map[string]any{"decision": "accept", "revision": 1, "item_ids": []string{item}})
		require.Less(t, rec.Code, 300, rec.Body.String())
		l, err := db.GetFederationGroupLink(link)
		require.NoError(t, err)
		return l
	}
	l := accept(id, link)
	assert.True(t, l.ChannelsTold)
	assert.False(t, l.ChannelsOff)
	// Without messages it opens nothing, and the proposal says nothing of channels. So accepting it
	// isn't knowing of them.
	id, link = propose()
	rec := flowtest.FedHuman(t, f, http.MethodPatch, "/v1/groups/web/links/"+link, map[string]any{"messaging": false})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, note(id))
	assert.False(t, accept(id, link).ChannelsTold)

	id, link = propose()
	rec = flowtest.FedHuman(t, f, http.MethodPatch, "/v1/groups/web/links/"+link, map[string]any{"channels": false})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, note(id))
	row, err := db.GetFederationProposal(id)
	require.NoError(t, err)
	l, err = db.GetFederationGroupLink(link)
	require.NoError(t, err)
	same := *l
	same.ChannelsOff = false
	counter := *row
	counter.Revision++
	ok, err := db.SaveFederationProposal(counter, row.Revision, nil, same)
	require.NoError(t, err)
	require.True(t, ok)
	l, err = db.GetFederationGroupLink(link)
	require.NoError(t, err)
	assert.True(t, l.ChannelsOff && l.ChannelsTold, "a counter that leaves the link as it is")
	same.Mode = db.LinkModeMembersToMembers
	counter.Revision++
	_, err = db.SaveFederationProposal(counter, counter.Revision-1, nil, same)
	require.NoError(t, err)
	l, err = db.GetFederationGroupLink(link)
	require.NoError(t, err)
	assert.True(t, l.ChannelsOff && l.ChannelsTold, "one that lets everybody in")
	rec = flowtest.FedHuman(t, f, http.MethodPatch, "/v1/groups/web/links/"+link, map[string]any{"channels": true})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	same.Mode = db.LinkModeOwnersToMembers
	counter.Revision++
	_, err = db.SaveFederationProposal(counter, counter.Revision-1, nil, same)
	require.NoError(t, err)
	l, err = db.GetFederationGroupLink(link)
	require.NoError(t, err)
	assert.False(t, l.ChannelsTold, "open, and another link than they read of")

	id, link = propose()
	rec = flowtest.FedHuman(t, f, http.MethodPatch, "/v1/groups/web/links/"+link, map[string]any{"channels": false})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, accept(id, link).ChannelsOff, "set to messages only before it was accepted")
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE federation_group_links SET remote_state = 'active' WHERE local_state = 'active' AND messaging_off = 0`)
	require.NoError(t, err)
	tellOfLinks(t)
	assert.Empty(t, messagesAbout(t, linksOpen), "they decided on each")

	flowtest.SetFedTrustLevel(t, fh, "unrestricted")
	_, link = propose()
	flowtest.FedEventually(t, "it is accepted", func() bool { l, _ := db.GetFederationGroupLink(link); return l != nil && l.LocalState == "active" })
	_, err = d.Exec(`UPDATE federation_group_links SET remote_state = 'active' WHERE id = ?`, link)
	require.NoError(t, err)
	l, err = db.GetFederationGroupLink(link)
	require.NoError(t, err)
	assert.False(t, l.ChannelsTold)
	// Accepting can still go on, and a link that changes meanwhile is told of the next time.
	flowtest.FedEventually(t, "they are told of it", func() bool { tellOfLinks(t); return len(messagesAbout(t, linksOpen)) > 0 })
	require.Len(t, messagesAbout(t, linksOpen), 1)
	assert.Contains(t, messagesAbout(t, linksOpen)[0], link, "of that one alone")
	assert.True(t, linkOpens(t, link))

	flowtest.SetChatMachines(t, false, false)
	id, _ = propose()
	assert.Empty(t, note(id), "the chat is off")
	ask()
	assert.Empty(t, asked.Note)
}
