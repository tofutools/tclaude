package chat_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// newSpawnThereFlow has Bob's machine fully trusted, and linked to the group web here.
func newSpawnThereFlow(t *testing.T) *chatNoticeFlow {
	t.Helper()
	h := newChatNoticeFlow(t, true)
	flowtest.SetFedTrustLevel(t, h.fh, db.FederationTrustUnrestricted)
	return h
}

// start has Bob start an agent here, as the dialog on his machine does.
func (h *chatNoticeFlow) start(body map[string]any) (out flowtest.StartAnswer) {
	h.t.Helper()
	body["auto_focus"] = false
	rec := testharness.Serve(h.operator, testharness.JSONRequest(h.t, http.MethodPost, "/api/groups/web/spawn?as=local", body))
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	out.Code, out.Raw = rec.Code, rec.Body.String()
	return out
}

func (h *chatNoticeFlow) started(body map[string]any) flowtest.StartAnswer {
	h.t.Helper()
	out := h.start(body)
	require.Equal(h.t, http.StatusOK, out.Code, out.Raw)
	return out
}

func (h *chatNoticeFlow) postsIn(c *db.ChatChannel) []*db.ChatPost {
	h.t.Helper()
	posts, err := db.ListChatPosts(c.ID, db.ChatPostPage{Limit: 50})
	require.NoError(h.t, err)
	return posts
}

func (h *chatNoticeFlow) unlink() {
	h.t.Helper()
	d, err := db.Open()
	require.NoError(h.t, err)
	_, err = d.Exec(`UPDATE federation_group_links SET local_state = 'revoked' WHERE direction = 'in'`)
	require.NoError(h.t, err)
}

// Scenario: Bob starts agents here. Each task is a thread by him: in the group's channel for
// tasks, in one that he chose, or in a thread that is there.
func TestSpawnChatThere_TheTaskIsAThreadByWhoeverAsked(t *testing.T) {
	h := newSpawnThereFlow(t)
	bob := "peer:" + h.fh.Peer.Id.ID()
	out := h.started(map[string]any{"name": "worker", "initial_message": "Paint the shed\nin green"})
	require.NotNil(t, out.Chat, out.Raw)
	assert.Equal(t, "posted", out.Chat.State, out.Chat.Reason)
	assert.Equal(t, "ch:web/main", out.Chat.Channel)
	assert.Empty(t, out.Chat.URL, "an address of this machine is of no use there")
	posts := h.postsIn(h.main)
	require.Len(t, posts, 1)
	assert.Equal(t, out.Chat.Thread, posts[0].ID)
	assert.Equal(t, bob, posts[0].Author, "not the operator here")
	assert.Equal(t, "Paint the shed\nin green", posts[0].Body)
	h.fh.F.AssertSpawnInitialPrompt(out.ConvID, "tclaude agent chat thread "+posts[0].ID, 10*time.Second)
	prompt, _ := h.fh.F.World.SpawnInitialPrompt(out.ConvID)
	assert.NotContains(t, prompt, "in green")
	assert.Contains(t, prompt, "operator@bob")
	assert.Contains(t, prompt, "--propose", "Bob can confirm from there")

	h.old = true
	h.catalog(true)
	out = h.started(map[string]any{"name": "second", "initial_message": "Mow the lawn", "chat_channel": "plans"})
	assert.Equal(t, "ch:web/plans", out.Chat.Channel)
	h.fh.F.AssertSpawnInitialPrompt(out.ConvID, "tclaude agent chat done "+out.Chat.Thread+" \"the result\"", 10*time.Second) // an older tclaude can't
	root := h.post(h.plans, "", "Who waters the plants?")
	out = h.started(map[string]any{"name": "third", "chat_thread": root.ID})
	assert.Equal(t, "posted", out.Chat.State, out.Chat.Reason)
	assert.Equal(t, root.ID, out.Chat.Thread)
	h.fh.F.AssertSpawnInitialPrompt(out.ConvID, "--propose", 10*time.Second) // the operator here began it, and can confirm

	out = h.started(map[string]any{"name": "fourth", "initial_message": "quietly", "chat_channel": "none"})
	assert.Nil(t, out.Chat)
	h.fh.F.AssertSpawnInitialPrompt(out.ConvID, "quietly", 10*time.Second)
	assert.Len(t, h.postsIn(h.main), 1)
}

// Scenario: Bob's machine is fully trusted, but cannot post where the thread would go. The agent
// starts and gets its task, and the answer is the same for each such place.
func TestSpawnChatThere_TrustIsNoRightToPost(t *testing.T) {
	h := newSpawnThereFlow(t)
	private, err := db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "secrets", Private: true, CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	hidden := h.post(private, "", "hush")
	h.fh.F.HaveGroup("other")
	other, err := db.GetAgentGroupByName("other")
	require.NoError(t, err)
	elsewhere, err := db.ChatMainChannel(other.ID)
	require.NoError(t, err)
	free, err := db.CreateChatChannel(db.NewChatChannel{Ungrouped: true, Name: "release", CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	reasons := map[string]bool{}
	direct := func(why string, body map[string]any) {
		t.Helper()
		out := h.started(body)
		require.NotNil(t, out.Chat, why)
		assert.Equal(t, "direct", out.Chat.State, why)
		assert.Empty(t, out.Chat.Thread, why)
		reasons[out.Chat.Reason] = true
		if text, _ := body["initial_message"].(string); text != "" {
			h.fh.F.AssertSpawnInitialPrompt(out.ConvID, text, 10*time.Second)
		}
	}
	direct("private", map[string]any{"name": "a", "initial_message": "task a", "chat_channel": private.ID})
	direct("not there", map[string]any{"name": "b", "initial_message": "task b", "chat_channel": "nothing"})
	direct("another group's", map[string]any{"name": "c", "initial_message": "task c", "chat_channel": elsewhere.ID})
	direct("in no group", map[string]any{"name": "h", "initial_message": "task h", "chat_channel": free.ID})
	direct("a private thread", map[string]any{"name": "d", "initial_message": "task d", "chat_thread": hidden.ID})
	direct("the operator's messages", map[string]any{"name": "e", "initial_message": "task e", "chat_channel": "dm:operator"})
	untold := h.start(map[string]any{"name": "idle", "chat_thread": hidden.ID})
	assert.Equal(t, http.StatusBadRequest, untold.Code, "it would have no task")
	h.unlink()
	direct("no link", map[string]any{"name": "f", "initial_message": "task f"})
	direct("no link, named", map[string]any{"name": "g", "initial_message": "task g", "chat_channel": h.plans.ID})
	require.Len(t, reasons, 1, "nobody learns which: %v", reasons)
	for reason := range reasons {
		assert.Contains(t, untold.Raw, reason)
	}
	for _, c := range []*db.ChatChannel{h.main, h.plans, elsewhere, free} {
		assert.Empty(t, h.postsIn(c))
	}
	assert.Len(t, h.postsIn(private), 1)
}

// Scenario: the machine has posted as often as it may in a minute. The agent starts, and the
// answer says that it is the limit, not a missing right.
func TestSpawnChatThere_ALimitIsNoMissingRight(t *testing.T) {
	h := newSpawnThereFlow(t)
	for range 20 {
		h.send(h.operator, map[string]any{"channel": "nothing", "body": "x"})
	}
	out := h.started(map[string]any{"name": "worker", "initial_message": "Paint the shed"})
	require.NotNil(t, out.Chat)
	assert.Equal(t, "direct", out.Chat.State)
	assert.Contains(t, out.Chat.Reason, "as often as it may")
	h.fh.F.AssertSpawnInitialPrompt(out.ConvID, "Paint the shed", 10*time.Second)
	assert.Empty(t, h.postsIn(h.main))
}

// Scenario: the start fails. The thread says so, and Bob's machine is told, while the link is there.
func TestSpawnChatThere_AFailedStart(t *testing.T) {
	h := newSpawnThereFlow(t)
	h.fh.F.AsHuman().Spawn("web", "warm-up")
	rec := flowtest.RecordSpawnArgs(t)
	rec.Fail = errors.New("cannot run /home/me/secret")
	out := h.start(map[string]any{"name": "worker", "initial_message": "Paint the shed"})
	require.GreaterOrEqual(t, out.Code, 400)
	var refusal agentwire.SpawnRefusal
	require.NoError(t, json.Unmarshal([]byte(out.Raw), &refusal))
	require.NotNil(t, refusal.Chat)
	got := h.got(1)
	assert.Equal(t, refusal.Chat.Thread, got[0].Thread)
	assert.Empty(t, got[0].To, "for the operator there")
	read := h.get(h.operator, "/v1/groups/"+h.id+"/chat/thread?post="+refusal.Chat.Thread)
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())
	assert.Contains(t, read.Body.String(), "worker couldn't be started")
	assert.NotContains(t, read.Body.String(), "secret")
}

// Scenario: the channel is made private while the agent starts. The thread still says that the
// start failed, and names nobody from outside.
func TestSpawnChatThere_AFailedStartInAClosedChannel(t *testing.T) {
	h := newSpawnThereFlow(t)
	p, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, Author: "peer:" + h.fh.Peer.Id.ID(), Body: "Paint the shed",
		Start: &db.ChatStart{Agent: db.NewAgentID(), Name: "worker"}})
	require.NoError(t, err)
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE chat_channels SET private = 1 WHERE id = ?`, h.plans.ID)
	require.NoError(t, err)
	agentd.RunPendingSpawnSweepForTest()
	starts, err := db.ChatStartsOf([]*db.ChatPost{p})
	require.NoError(t, err)
	assert.Equal(t, "failed", starts[p.ID].State)
	h.got(0)
}

// Scenario: the start waits in the queue. There is no thread until its turn comes, and then the
// right to post is asked, not the one from before.
func TestSpawnChatThere_AQueuedStart(t *testing.T) {
	for name, linked := range map[string]bool{"linked": true, "the link went": false} {
		t.Run(name, func(t *testing.T) {
			h := newSpawnThereFlow(t)
			flowtest.SetCapacity(t, config.CapacityConfig{MaxLiveAgents: 1, WhenFull: config.CapacityWhenFullQueue})
			first := h.fh.F.AsHuman().Spawn("web", "first")
			require.Equal(t, http.StatusAccepted, h.start(map[string]any{"name": "waiter", "initial_message": "Paint the shed", "chat_channel": "plans"}).Code)
			assert.Empty(t, h.postsIn(h.plans))
			if !linked {
				h.unlink()
			}
			h.fh.F.MarkOffline(first.TmuxSession)
			agentd.RunSpawnQueueForTest()
			e := flowtest.QueueOutcome(t)
			require.Equal(t, db.SpawnQueueLaunched, e.State, e.Reason)
			posts := h.postsIn(h.plans)
			if !linked {
				assert.Empty(t, posts)
				return
			}
			require.Len(t, posts, 1)
			assert.Equal(t, "peer:"+h.fh.Peer.Id.ID(), posts[0].Author)
		})
	}
}

// While the operator here was not told of the link, nothing is posted by it, also in a place that is
// named: the agent gets its task directly, with the reason of a place that they cannot post in.
// With the chat off a place that is named is refused.
func TestSpawnChatThere_NobodyWasToldOfTheLink(t *testing.T) {
	h := newSpawnThereFlow(t)
	flowtest.SetChatMachines(t, true, false)
	for name, body := range map[string]map[string]any{
		"worker": {"name": "worker", "initial_message": "Paint the shed"},
		"second": {"name": "second", "initial_message": "Mow the lawn", "chat_channel": "plans"},
	} {
		out := h.started(body)
		require.NotNil(t, out.Chat, name)
		assert.Equal(t, "direct", out.Chat.State, name)
		assert.Contains(t, out.Chat.Reason, "your machine cannot start a thread in the place", name)
		h.fh.F.AssertSpawnInitialPrompt(out.ConvID, body["initial_message"].(string), 10*time.Second)
	}
	flowtest.SetChatMachines(t, false, true)
	assert.Nil(t, h.started(map[string]any{"name": "third", "initial_message": "Paint the shed"}).Chat)
	out := h.start(map[string]any{"name": "fourth", "initial_message": "x", "chat_channel": "plans"})
	assert.Equal(t, http.StatusBadRequest, out.Code)
	assert.Contains(t, out.Raw, "chat_local")
	assert.Empty(t, h.postsIn(h.main))
	assert.Empty(t, h.postsIn(h.plans))
}

// Scenario: Bob opens the form for an agent here. It offers the channels that a link lets him post
// in, and no other; one of his agents learns nothing by it.
func TestSpawnChatThere_TheFormHasTheChannels(t *testing.T) {
	h := newSpawnThereFlow(t)
	_, err := db.CreateChatChannel(db.NewChatChannel{GroupID: h.group.ID, Name: "secrets", Private: true, CreatedBy: db.ChatOperator})
	require.NoError(t, err)
	type places struct {
		Default string
		Places  []struct{ ID string }
	}
	offered := func() (*places, string) {
		t.Helper()
		rec := testharness.Serve(h.operator, testharness.JSONRequest(t, http.MethodGet, "/api/spawn-options/web", nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct{ Chat *places }
		testharness.DecodeJSON(t, rec, &out)
		return out.Chat, rec.Body.String()
	}
	ids := func(p *places) (out []string) {
		for _, c := range p.Places {
			out = append(out, c.ID)
		}
		return out
	}
	got, raw := offered()
	require.NotNil(t, got, raw)
	assert.Equal(t, h.main.ID, got.Default)
	assert.Contains(t, ids(got), h.main.ID)
	assert.Contains(t, ids(got), h.plans.ID)
	assert.NotContains(t, raw, "secrets")

	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE agent_groups SET chat_start_channel = 'none' WHERE id = ?`, h.group.ID)
	require.NoError(t, err)
	got, raw = offered()
	require.NotNil(t, got, raw)
	assert.Equal(t, "none", got.Default)

	h.unlink()
	got, raw = offered()
	assert.Nil(t, got, raw)
}
