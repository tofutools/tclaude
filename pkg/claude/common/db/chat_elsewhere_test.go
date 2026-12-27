package db

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/federation/proto"
)

func TestChatElsewhere_ReadsOnlyWhatItMakes(t *testing.T) {
	id, err := proto.NewIdentity()
	require.NoError(t, err)
	for _, e := range []ChatElsewhere{{Machine: id.ID()}, {Machine: id.ID(), Agent: "agt_ann"}} {
		got, ok := ParseChatElsewhere(e.String())
		assert.True(t, ok)
		assert.Equal(t, e, got)
	}
	for _, s := range []string{"", ChatOperator, ChatEveryone, "agt_ann", id.ID(), "peer:", "peer:laptop", "peer:" + id.ID() + "/", "peer:" + id.ID() + "/agent:",
		"peer:" + id.ID() + "/agent:operator", "peer:" + id.ID() + "/agent:agt_a/agent:agt_b", "peer:" + id.ID() + "/agent:agt_a b", " peer:" + id.ID()} {
		_, ok := ParseChatElsewhere(s)
		assert.False(t, ok, "%q", s)
	}
}

// From another machine one writes, reacts and says what becomes of a thread, in an open channel
// of a group. The store refuses the rest, whatever a route let through.
func TestChatElsewhere_WhatTheStoreTakes(t *testing.T) {
	setupTestDB(t)
	group, open := chatGroup(t, "alpha")
	id, err := proto.NewIdentity()
	require.NoError(t, err)
	const ann = "agt_ann"
	private, err := CreateChatChannel(NewChatChannel{GroupID: group, Name: "secret", Private: true, CreatedBy: ann})
	require.NoError(t, err)
	hidden := post(t, private.ID, "", ann, "hidden")
	own := post(t, open.ID, "", ann, "x")
	d, err := Open()
	require.NoError(t, err)
	for i, who := range []string{ChatElsewhere{Machine: id.ID()}.String(), ChatElsewhere{Machine: id.ID(), Agent: ann}.String()} {
		root := post(t, open.ID, "", who, "a question")
		assert.Equal(t, who, root.Author)
		post(t, open.ID, root.ID, ann, "an answer")
		_, err = SetChatReaction(root.ID, who, "ann", "👀", true)
		require.NoError(t, err)
		require.NoError(t, RenameChatThread(root.ID, who, "A name"))
		done, err := SetChatThreadDone(root.ID, who, true)
		require.NoError(t, err)
		assert.Equal(t, who, done.UpdatedBy)
		_, err = SetChatThreadDone(root.ID, who, false)
		require.NoError(t, err)

		// Asked and named, in an open channel alone.
		_, _, err = AddChatPost(NewChatPost{ChannelID: open.ID, ReplyTo: root.ID, Author: ann, Body: "x", WaitsFor: who, Mentions: []string{who}})
		require.NoError(t, err)
		_, err = EditChatPost(own.ID, "y", []string{who}, nil)
		require.NoError(t, err)

		refused := map[string]func() error{
			"a private channel": func() error {
				_, _, err := AddChatPost(NewChatPost{ChannelID: private.ID, Author: who, Body: "x"})
				return err
			},
			"a reaction there": func() error { _, err := SetChatReaction(hidden.ID, who, "ann", "👀", true); return err },
			"done there":       func() error { _, err := SetChatThreadDone(hidden.ID, who, true); return err },
			"a name there":     func() error { return RenameChatThread(hidden.ID, who, "x") },
			"named there": func() error {
				_, _, err := AddChatPost(NewChatPost{ChannelID: private.ID, Author: ann, Body: "x", Mentions: []string{who}})
				return err
			},
			"named there by an edit": func() error { _, err := EditChatPost(hidden.ID, "y", []string{who}, nil); return err },
			"told there": func() error {
				_, _, err := AddChatPost(NewChatPost{ChannelID: private.ID, Author: ann, Body: "x", Notices: []ChatNotice{{Participant: who, Why: ChatWakeNamed}}})
				return err
			},
			"named late": func() error { _, err := NameInChatPost(own.ID, "ann", ChatWake{AgentID: who, Conv: "c"}); return err },
			"asked there": func() error {
				_, _, err := AddChatPost(NewChatPost{ChannelID: private.ID, Author: ann, Body: "x", WaitsFor: who})
				return err
			},
			"to confirm": func() error {
				_, _, err := AddChatPost(NewChatPost{ChannelID: private.ID, ReplyTo: hidden.ID, Author: ann, Body: "x", Propose: true, ProposeTo: who})
				return err
			},
			"waked": func() error {
				_, _, err := AddChatPost(NewChatPost{ChannelID: open.ID, Author: ann, Body: "x", Wakes: []ChatWake{{AgentID: who, Conv: "c"}}})
				return err
			},
			"started here": func() error {
				_, _, err := AddChatPost(NewChatPost{ChannelID: open.ID, Author: ann, Body: "x", Start: &ChatStart{Agent: who}})
				return err
			},
			"a member":       func() error { _, err := SetChatMember(private.ID, who, ann, true, false); return err },
			"makes a member": func() error { _, err := SetChatMember(private.ID, "agt_bob", who, true, false); return err },
			"an admin":       func() error { _, err := SetChatAdmin(private.ID, who, ann, true); return err },
			"invited": func() error {
				return AddChatInvitation(ChatInvitation{ChannelID: private.ID, Participant: who, InvitedBy: ann})
			},
			"makes a channel": func() error {
				_, err := CreateChatChannel(NewChatChannel{GroupID: group, Name: "x", CreatedBy: who})
				return err
			},
			"direct, from":       func() error { _, err := ChatDirectChannel(who, ann, true); return err },
			"direct, to":         func() error { _, err := ChatDirectChannel(ann, who, true); return err },
			"has read":           func() error { return SetChatRead(who, ChatReading{ChannelID: open.ID, Seq: 1}) },
			"follows":            func() error { return SetChatFollow(who, open.ID, root.ID, true) },
			"links a task":       func() error { _, err := SetChatThreadTask(root.ID, "tk_00000000", who, true); return err },
			"says of themselves": func() error { _, err := ChangeAbout(who, nil, func(a *About) { a.Name = "x" }); return err },
		}
		var invalid *ChatInvalidError
		for what, do := range refused {
			assert.ErrorAs(t, do(), &invalid, "%s: %s", who, what)
		}

		topic, err := CreateChatChannel(NewChatChannel{GroupID: group, Name: fmt.Sprintf("topic-%d", i), CreatedBy: ann})
		require.NoError(t, err)
		there := post(t, topic.ID, "", who, "x")
		_, err = EditChatPost(there.ID, "y", nil, nil)
		require.NoError(t, err)
		_, err = d.Exec(`UPDATE chat_channels SET private = 1 WHERE id = ?`, topic.ID)
		require.NoError(t, err)
		_, err = EditChatPost(there.ID, "z", nil, nil)
		assert.ErrorAs(t, err, &invalid, "%s: an edit after the channel became private", who)
	}
	for _, who := range []string{"peer:laptop", "peer:" + id.ID() + "/agent:x"} {
		_, _, err := AddChatPost(NewChatPost{ChannelID: open.ID, Author: who, Body: "x"})
		assert.Error(t, err, who)
	}
}

// A machine that changes its identity keeps what it wrote here, and nobody else's.
func TestChatElsewhere_KeepsItsPostsUnderANewIdentity(t *testing.T) {
	setupTestDB(t)
	_, c := chatGroup(t, "alpha")
	var ids []string
	for range 3 {
		id, err := proto.NewIdentity()
		require.NoError(t, err)
		ids = append(ids, id.ID())
		if len(ids) < 3 {
			require.NoError(t, TrustFederationPeer(FederationPeer{InstanceID: id.ID(), PubKey: id.Pub}))
			continue
		}
		var before []*ChatPost
		for _, machine := range ids[:2] {
			for _, agent := range []string{"", "agt_ann"} {
				who := ChatElsewhere{Machine: machine, Agent: agent}.String()
				p, _, err := AddChatPost(NewChatPost{ChannelID: c.ID, Author: who, Body: "x", WaitsFor: "agt_bob",
					Start: &ChatStart{Agent: "agt_new"}})
				require.NoError(t, err)
				_, err = SetChatReaction(p.ID, who, "ann", "👀", true)
				require.NoError(t, err)
				_, err = EndChatQuestion(p.ID, who, "", true)
				require.NoError(t, err)
				before = append(before, p)
			}
		}
		own := post(t, c.ID, "", "agt_ann", "peer:"+ids[0])
		called := ChatElsewhere{Machine: ids[0], Agent: "agt_ann"}.String()
		asks, _, err := AddChatPost(NewChatPost{ChannelID: c.ID, Author: "agt_bob", Body: "x", WaitsFor: called, Mentions: []string{called},
			Notices: []ChatNotice{{Participant: called, Why: ChatWakeAsked}}})
		require.NoError(t, err)
		require.NoError(t, RebindFederationIdentity(ids[0], id.ID(), id.Pub, time.Now()))
		called = ChatElsewhere{Machine: id.ID(), Agent: "agt_ann"}.String()
		asks, err = GetChatPost(asks.ID)
		require.NoError(t, err)
		assert.Equal(t, called, asks.Asks)
		waits, err := ChatThreadsOf([]*ChatPost{asks})
		require.NoError(t, err)
		assert.Equal(t, called, waits[asks.ID].WaitsFor)
		mentions, err := ChatMentionsOf([]*ChatPost{asks})
		require.NoError(t, err)
		assert.Equal(t, called, mentions[asks.ID][0].Participant)
		open, err := OpenChatNotices(0, 10)
		require.NoError(t, err)
		require.Len(t, open, 1)
		assert.Equal(t, called, open[0].Participant)
		assert.False(t, open[0].Settled)
		for _, was := range before {
			want := strings.Replace(was.Author, ids[0], id.ID(), 1)
			p, err := GetChatPost(was.ID)
			require.NoError(t, err)
			assert.Equal(t, want, p.Author)
			starts, err := ChatStartsOf([]*ChatPost{p})
			require.NoError(t, err)
			assert.Equal(t, want, starts[p.ID].By)
			require.NotNil(t, p.Ended)
			assert.Equal(t, want, p.Ended.By)
			threads, err := ChatThreadsOf([]*ChatPost{p})
			require.NoError(t, err)
			assert.Equal(t, want, threads[p.ID].UpdatedBy)
			reactions, err := ChatReactionsOf([]*ChatPost{p})
			require.NoError(t, err)
			require.Len(t, reactions[p.ID], 1)
			assert.Equal(t, want, reactions[p.ID][0].Who[0].Participant)
		}
		p, err := GetChatPost(own.ID)
		require.NoError(t, err)
		assert.Equal(t, "agt_ann", p.Author)
		assert.Equal(t, "peer:"+ids[0], p.Body)
	}
}
